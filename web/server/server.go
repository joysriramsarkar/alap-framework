package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/joysriramsarkar/alap-framework/web/middleware"
	"github.com/joysriramsarkar/alap-framework/web/router"
	"github.com/joysriramsarkar/alap-framework/web/sse"
	"github.com/joysriramsarkar/alap-framework/web/websocket"
)

const defaultMaxBodySize int64 = 32 << 20 // 32 MiB

// Server is an Alap HTTP server. Use New rather than a zero value.
type Server struct {
	Name   string
	Router *router.Router

	// MaxBodySize limits request bodies. Zero selects 32 MiB; negative disables
	// the limit (not recommended).
	MaxBodySize int64

	// Compression enables gzip for compressible in-memory responses when the
	// client advertises gzip. Files, streams, SSE and encoded responses are left
	// untouched.
	Compression bool

	httpServer *http.Server
	mu         sync.Mutex
}

func New(name string) *Server {
	r := router.New()
	r.Use(middleware.Recovery())
	r.Use(middleware.RequestID())
	r.Use(middleware.SecurityHeaders())
	return &Server{Name: name, Router: r}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if req == nil {
		s.writeError(w, http.MethodGet, http.StatusBadRequest, "nil request")
		return
	}
	if req.URL == nil {
		req.URL = &url.URL{Path: req.RequestURI}
	}
	if req.Header == nil {
		req.Header = make(http.Header)
	}

	ctx := router.NewContext(req.Method, req.URL.Path)
	ctx.Request = req
	ctx.ResponseWriter = w
	ctx.RemoteAddr = req.RemoteAddr
	ctx.Host = req.Host
	ctx.ContentType = req.Header.Get("Content-Type")
	ctx.TraceID = req.Header.Get("X-Request-ID")
	ctx.Scheme = requestScheme(req)

	rawBody, bodyErr := readRequestBody(w, req, s.bodyLimit())
	ctx.RawBody = rawBody
	if bodyErr != nil {
		s.writeHandlerError(w, req, ctx, bodyErr)
		return
	}

	for key, values := range req.Header {
		if len(values) > 0 {
			ctx.Headers[key] = values[0]
		}
	}
	for key, values := range req.URL.Query() {
		ctx.QueryValues[key] = append([]string(nil), values...)
		if len(values) > 0 {
			ctx.Query[key] = values[0]
		}
	}
	for _, cookie := range req.Cookies() {
		ctx.Cookies[cookie.Name] = cookie.Value
	}

	if req.Body != nil {
		_ = req.Body.Close()
		req.Body = io.NopCloser(bytes.NewReader(rawBody))
		req.ContentLength = int64(len(rawBody))
	}
	parseRequestBody(ctx, req, rawBody, s.bodyLimit())

	r := s.Router
	if r == nil {
		r = router.New()
		s.Router = r
	}
	result, err := r.Dispatch(ctx)
	if err != nil {
		s.writeHandlerError(w, req, ctx, err)
		return
	}
	s.writeResult(w, req, ctx, result, statusCode(ctx.StatusCode))
}

func (s *Server) bodyLimit() int64 {
	if s == nil || s.MaxBodySize == 0 {
		return defaultMaxBodySize
	}
	return s.MaxBodySize
}

func readRequestBody(w http.ResponseWriter, req *http.Request, limit int64) ([]byte, error) {
	if req.Body == nil {
		return nil, nil
	}
	var reader io.Reader = req.Body
	if limit >= 0 {
		reader = http.MaxBytesReader(w, req.Body, limit)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			return nil, router.NewHTTPError(http.StatusRequestEntityTooLarge, "request body too large")
		}
		return nil, router.BadRequest("could not read request body: " + err.Error())
	}
	return body, nil
}

func parseRequestBody(ctx *router.Context, req *http.Request, body []byte, maxMemory int64) {
	if len(body) == 0 {
		return
	}
	mediaType, params, _ := mime.ParseMediaType(ctx.ContentType)
	switch mediaType {
	case "application/x-www-form-urlencoded":
		values, err := url.ParseQuery(string(body))
		if err != nil {
			ctx.Body = string(body)
			return
		}
		copyFormValues(ctx.Form, values)
		ctx.Body = firstFormValues(values)
	case "multipart/form-data":
		if params["boundary"] == "" {
			ctx.Body = string(body)
			return
		}
		if maxMemory < 0 {
			maxMemory = defaultMaxBodySize
		}
		if err := req.ParseMultipartForm(maxMemory); err != nil {
			ctx.Body = string(body)
			return
		}
		if req.MultipartForm == nil {
			ctx.Body = string(body)
			return
		}
		copyFormValues(ctx.Form, req.MultipartForm.Value)
		ctx.Files = make(map[string][]*multipart.FileHeader)
		for key, values := range req.MultipartForm.File {
			ctx.Files[key] = values
		}
		ctx.Body = firstFormValues(req.MultipartForm.Value)
	default:
		var jsonData interface{}
		if err := json.Unmarshal(body, &jsonData); err == nil {
			ctx.Body = jsonData
		} else {
			ctx.Body = string(body)
		}
	}
}

func copyFormValues(dst map[string][]string, src map[string][]string) {
	for key, values := range src {
		dst[key] = append([]string(nil), values...)
	}
}
func firstFormValues(values map[string][]string) map[string]interface{} {
	result := make(map[string]interface{}, len(values))
	for key, items := range values {
		if len(items) > 0 {
			result[key] = items[0]
		}
	}
	return result
}
func requestScheme(req *http.Request) string {
	if req.TLS != nil {
		return "https"
	}
	if forwarded := req.Header.Get("X-Forwarded-Proto"); forwarded != "" {
		return strings.TrimSpace(strings.Split(forwarded, ",")[0])
	}
	return "http"
}
func statusCode(code int) int {
	if code == 0 {
		return http.StatusOK
	}
	return code
}

func (s *Server) writeResult(w http.ResponseWriter, req *http.Request, ctx *router.Context, result interface{}, status int) {
	for key, value := range ctx.ResponseHeaders {
		w.Header().Set(key, value)
	}
	addCookies(w.Header(), ctx.ResponseCookies)
	if req.Method == http.MethodHead {
		req = req.Clone(req.Context())
	}

	if response, ok := result.(router.Response); ok {
		s.writeResponse(w, req, &response, status)
		return
	}
	if response, ok := result.(*router.Response); ok && response != nil {
		if response.Hijacked {
			return
		}
		s.writeResponse(w, req, response, status)
		return
	}
	if responseBody, ok := result.(router.ResponseBody); ok {
		s.writeResponseBody(w, req, responseBody, status)
		return
	}

	if result == nil {
		if status == http.StatusOK {
			status = http.StatusNoContent
		}
		w.WriteHeader(status)
		return
	}

	body, err := json.Marshal(result)
	if err != nil {
		s.writeSerializationError(w, req, err)
		return
	}
	w.Header().Set("Content-Type", router.ContentTypeJSON)
	if value := ctx.ResponseHeaders["Content-Type"]; value != "" {
		w.Header().Set("Content-Type", value)
	}
	if status == http.StatusNoContent || status == http.StatusNotModified {
		body = nil
	}
	s.writeBytes(w, req, body, status)
	return
}

func (s *Server) writeResponse(w http.ResponseWriter, req *http.Request, response *router.Response, inheritedStatus int) {
	for key, value := range response.Headers {
		w.Header().Set(key, value)
	}
	addCookies(w.Header(), response.Cookies)

	status := response.Status
	if status == 0 {
		status = inheritedStatus
	}
	status = statusCode(status)
	contentType := response.ContentType
	if contentType == "" {
		contentType = w.Header().Get("Content-Type")
	}
	if contentType == "" {
		contentType = router.ContentTypeText
	}
	if status == http.StatusNoContent || status == http.StatusNotModified {
		contentType = ""
	}
	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	} else {
		w.Header().Del("Content-Type")
	}
	if response.ContentDisposition != "" {
		w.Header().Set("Content-Disposition", response.ContentDisposition)
	}
	if response.Filename != "" && w.Header().Get("Content-Disposition") == "" {
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": response.Filename}))
	}

	if response.FilePath != "" {
		s.writeFile(w, req, response.FilePath, status)
		return
	}
	if response.Stream != nil {
		if response.ContentType == "" {
			w.Header().Set("Content-Type", "application/octet-stream")
		}
		w.WriteHeader(status)
		if req.Method != http.MethodHead {
			_, _ = io.Copy(w, response.Stream)
			if closer, ok := response.Stream.(io.Closer); ok {
				_ = closer.Close()
			}
		}
		return
	}

	var body []byte
	if response.HasValue {
		encoded, err := json.Marshal(response.Value)
		if err != nil {
			s.writeSerializationError(w, req, err)
			return
		}
		body = encoded
		if response.ContentType == "" && w.Header().Get("Content-Type") != router.ContentTypeJSON {
			w.Header().Set("Content-Type", router.ContentTypeJSON)
		}
	} else {
		body = response.Body
	}

	if status == http.StatusNoContent || status == http.StatusNotModified {
		body = nil
	}
	s.writeBytes(w, req, body, status)
}

func (s *Server) writeResponseBody(w http.ResponseWriter, req *http.Request, responseBody router.ResponseBody, status int) {
	contentType := responseBody.ContentType()
	if contentType == "" {
		contentType = router.ContentTypeText
	}
	w.Header().Set("Content-Type", contentType)
	body, err := responseBody.Bytes()
	if err != nil {
		s.writeSerializationError(w, req, err)
		return
	}
	s.writeBytes(w, req, body, status)
}

func (s *Server) writeBytes(w http.ResponseWriter, req *http.Request, body []byte, status int) {
	bodyForLength := body
	if w.Header().Get("Content-Encoding") == "" && !strings.Contains(strings.ToLower(w.Header().Get("Cache-Control")), "no-transform") && s.shouldCompress(req, body, w.Header().Get("Content-Type")) {
		var buffer bytes.Buffer
		writer, _ := gzip.NewWriterLevel(&buffer, gzip.DefaultCompression)
		_, _ = writer.Write(body)
		_ = writer.Close()
		bodyForLength = buffer.Bytes()
		w.Header().Set("Content-Encoding", "gzip")
		addVaryHeader(w.Header(), "Accept-Encoding")
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(bodyForLength)))
	w.WriteHeader(status)
	if req.Method != http.MethodHead && len(bodyForLength) > 0 {
		_, _ = w.Write(bodyForLength)
	}
}

func (s *Server) shouldCompress(req *http.Request, body []byte, contentType string) bool {
	if s == nil || !s.Compression || len(body) == 0 || req.Method == http.MethodHead {
		return false
	}
	if len(body) < 512 {
		return false
	}
	if !acceptsEncoding(req.Header.Get("Accept-Encoding"), "gzip") {
		return false
	}
	if strings.Contains(strings.ToLower(req.Header.Get("Cache-Control")), "no-transform") {
		return false
	}
	mediaType, _, _ := mime.ParseMediaType(contentType)
	mediaType = strings.ToLower(mediaType)
	if mediaType == "text/event-stream" {
		return false
	}
	if strings.HasPrefix(mediaType, "text/") {
		return true
	}
	switch mediaType {
	case "application/json", "application/javascript", "application/xml", "application/xhtml+xml", "image/svg+xml", "application/vnd.api+json":
		return true
	}
	return false
}

func acceptsEncoding(header, encoding string) bool {
	for _, item := range strings.Split(header, ",") {
		parts := strings.Split(item, ";")
		if !strings.EqualFold(strings.TrimSpace(parts[0]), encoding) && strings.TrimSpace(parts[0]) != "*" {
			continue
		}
		for _, parameter := range parts[1:] {
			keyValue := strings.SplitN(parameter, "=", 2)
			if len(keyValue) == 2 && strings.TrimSpace(keyValue[0]) == "q" {
				if q, err := strconv.ParseFloat(strings.TrimSpace(keyValue[1]), 64); err == nil && q == 0 {
					return false
				}
			}
		}
		return true
	}
	return false
}
func addVaryHeader(header http.Header, value string) {
	for _, existing := range strings.Split(header.Get("Vary"), ",") {
		if strings.EqualFold(strings.TrimSpace(existing), value) || strings.TrimSpace(existing) == "*" {
			return
		}
	}
	if header.Get("Vary") == "" {
		header.Set("Vary", value)
	} else {
		header.Set("Vary", header.Get("Vary")+", "+value)
	}
}

func (s *Server) writeFile(w http.ResponseWriter, req *http.Request, path string, status int) {
	if status == http.StatusOK {
		if w.Header().Get("Content-Type") == "" {
			w.Header().Set("Content-Type", contentTypeForFile(path))
		}
		if req.Method == http.MethodHead {
			serveFileHead(w, req, path)
			return
		}
		http.ServeFile(w, req, path)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		s.writeError(w, req.Method, http.StatusNotFound, "file not found")
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		s.writeError(w, req.Method, http.StatusInternalServerError, "file stat failed")
		return
	}
	if w.Header().Get("Content-Type") == "" {
		w.Header().Set("Content-Type", contentTypeForFile(path))
	}
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(status)
	if req.Method != http.MethodHead {
		_, _ = io.Copy(w, file)
	}
}

func serveFileHead(w http.ResponseWriter, req *http.Request, path string) {
	info, err := os.Stat(path)
	if err != nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if info.IsDir() {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.WriteHeader(http.StatusOK)
}

func contentTypeForFile(path string) string {
	if value := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); value != "" {
		return value
	}
	return "application/octet-stream"
}

func (s *Server) writeSerializationError(w http.ResponseWriter, req *http.Request, err error) {
	for key := range w.Header() {
		w.Header().Del(key)
	}
	w.Header().Set("Content-Type", router.ContentTypeJSON)
	w.WriteHeader(http.StatusInternalServerError)
	if req.Method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "serialization failed", "detail": err.Error()})
	}
}

func (s *Server) writeHandlerError(w http.ResponseWriter, req *http.Request, ctx *router.Context, err error) {
	for key, value := range ctx.ResponseHeaders {
		w.Header().Set(key, value)
	}
	addCookies(w.Header(), ctx.ResponseCookies)
	status := router.StatusFromError(err, http.StatusInternalServerError)
	message := router.ErrorMessage(err)
	w.Header().Set("Content-Type", router.ContentTypeJSON)
	if status == http.StatusMethodNotAllowed && s.Router != nil {
		if allowed := s.Router.AllowedMethods(ctx.Path); len(allowed) > 0 {
			w.Header().Set("Allow", strings.Join(allowed, ", "))
		}
	}
	w.WriteHeader(status)
	if req.Method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
	}
}

func (s *Server) writeError(w http.ResponseWriter, method string, status int, message string) {
	w.Header().Set("Content-Type", router.ContentTypeJSON)
	w.WriteHeader(status)
	if method != http.MethodHead {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
	}
}
func addCookies(header http.Header, cookies []*http.Cookie) {
	for _, cookie := range cookies {
		if cookie != nil {
			header.Add("Set-Cookie", cookie.String())
		}
	}
}

// Static serves files under root at URL prefix. Both lexical and symlink
// escapes are rejected; missing files return 404.
func (s *Server) Static(prefix, root string) {
	if s.Router == nil {
		s.Router = router.New()
	}
	prefix = "/" + strings.Trim(prefix, "/")
	if prefix == "/" {
		prefix = ""
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		absoluteRoot = filepath.Clean(root)
	}
	if resolved, err := filepath.EvalSymlinks(absoluteRoot); err == nil {
		absoluteRoot = resolved
	}

	pattern := prefix + "/*filepath"
	s.Router.GET(pattern, func(ctx *router.Context) (interface{}, error) {
		relative := strings.TrimPrefix(ctx.Param("filepath"), "/")
		cleaned := filepath.Clean(filepath.FromSlash(relative))
		if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(os.PathSeparator)) || filepath.IsAbs(cleaned) {
			return nil, router.Forbidden("invalid static path")
		}
		candidate := filepath.Join(absoluteRoot, cleaned)
		resolved, err := filepath.EvalSymlinks(candidate)
		if err != nil {
			return nil, router.NotFound("file not found")
		}
		rel, err := filepath.Rel(absoluteRoot, resolved)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
			return nil, router.Forbidden("invalid static path")
		}
		info, err := os.Stat(resolved)
		if err != nil || info.IsDir() {
			return nil, router.NotFound("file not found")
		}
		return router.File(resolved), nil
	})
}

// WebSocket registers a GET route upgraded to RFC 6455 WebSocket. The handler
// owns reads/writes and returns when the connection should close. Connections
// are closed after the handler returns unless it has handed responsibility to
// another goroutine; in that case register the route directly with Router.GET.
func (s *Server) WebSocket(pattern string, handler func(conn *websocket.Conn)) {
	s.WebSocketWithOptions(pattern, handler, websocket.Options{})
}

func (s *Server) WebSocketWithOptions(pattern string, handler func(conn *websocket.Conn), options websocket.Options) {
	if s.Router == nil {
		s.Router = router.New()
	}
	s.Router.GET(pattern, func(ctx *router.Context) (interface{}, error) {
		if ctx.Request == nil || ctx.ResponseWriter == nil {
			return nil, router.InternalServerError("websocket requires a live HTTP request")
		}
		conn, err := websocket.Upgrade(ctx.ResponseWriter, ctx.Request, options)
		if err != nil {
			return nil, router.BadRequest(err.Error())
		}
		if handler == nil {
			_ = conn.Close()
			return router.Hijacked(), nil
		}
		handler(conn)
		_ = conn.Close()
		return router.Hijacked(), nil
	})
}

// SSE registers a Server-Sent Events route. produce runs for one request and
// receives an emitter that flushes each event. Request cancellation stops the
// stream; producers should also select on ctx.Done for long-running work.
func (s *Server) SSE(pattern string, produce func(ctx context.Context, emit func(sse.Event) error) error) {
	if s.Router == nil {
		s.Router = router.New()
	}
	s.Router.GET(pattern, func(ctx *router.Context) (interface{}, error) {
		if ctx.Request == nil || ctx.ResponseWriter == nil {
			return nil, router.InternalServerError("SSE requires a live HTTP request")
		}
		for key, value := range ctx.ResponseHeaders {
			ctx.ResponseWriter.Header().Set(key, value)
		}
		addCookies(ctx.ResponseWriter.Header(), ctx.ResponseCookies)
		sse.Producer(produce).ServeHTTP(ctx.ResponseWriter, ctx.Request)
		return router.Hijacked(), nil
	})
}

func (s *Server) Listen(addr string) error {
	httpServer := s.newHTTPServer(addr)
	s.setHTTPServer(httpServer)
	return httpServer.ListenAndServe()
}

func (s *Server) ListenTLS(addr, certFile, keyFile string) error {
	httpServer := s.newHTTPServer(addr)
	s.setHTTPServer(httpServer)
	return httpServer.ListenAndServeTLS(certFile, keyFile)
}

func (s *Server) ListenTLSWithConfig(addr string, tlsConfig *tls.Config, certFile, keyFile string) error {
	httpServer := s.newHTTPServer(addr)
	httpServer.TLSConfig = tlsConfig
	s.setHTTPServer(httpServer)
	if certFile == "" && keyFile == "" && tlsConfig != nil && len(tlsConfig.Certificates) > 0 {
		return httpServer.ListenAndServeTLS("", "")
	}
	return httpServer.ListenAndServeTLS(certFile, keyFile)
}

func (s *Server) newHTTPServer(addr string) *http.Server {
	return &http.Server{Addr: addr, Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 120 * time.Second, MaxHeaderBytes: 1 << 20}
}
func (s *Server) setHTTPServer(httpServer *http.Server) {
	s.mu.Lock()
	s.httpServer = httpServer
	s.mu.Unlock()
}
func (s *Server) ServeTLS(listener net.Listener, certFile, keyFile string) error {
	httpServer := s.newHTTPServer(listener.Addr().String())
	s.setHTTPServer(httpServer)
	return httpServer.ServeTLS(listener, certFile, keyFile)
}

func (s *Server) ServeTLSWithConfig(listener net.Listener, tlsConfig *tls.Config, certFile, keyFile string) error {
	httpServer := s.newHTTPServer(listener.Addr().String())
	httpServer.TLSConfig = tlsConfig
	s.setHTTPServer(httpServer)
	if certFile == "" && keyFile == "" && tlsConfig != nil && len(tlsConfig.Certificates) > 0 {
		return httpServer.ServeTLS(listener, "", "")
	}
	return httpServer.ServeTLS(listener, certFile, keyFile)
}

func (s *Server) Serve(listener net.Listener) error {
	httpServer := s.newHTTPServer(listener.Addr().String())
	s.setHTTPServer(httpServer)
	return httpServer.Serve(listener)
}
func (s *Server) Shutdown(ctx context.Context) error {
	s.mu.Lock()
	httpServer := s.httpServer
	s.mu.Unlock()
	if httpServer != nil {
		return httpServer.Shutdown(ctx)
	}
	return nil
}
func (s *Server) Close() error {
	s.mu.Lock()
	httpServer := s.httpServer
	s.mu.Unlock()
	if httpServer != nil {
		return httpServer.Close()
	}
	return nil
}
func (s *Server) HTTPServer() *http.Server { s.mu.Lock(); defer s.mu.Unlock(); return s.httpServer }
