package server

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/joysriramsarkar/alap-framework/pkg/manager"
)

const (
	// DiscoveryRoute is the NilPM discovery endpoint.
	DiscoveryRoute = manager.DiscoveryPath

	// IndexRoute serves the canonical registry index.
	IndexRoute = "/index.json"

	// SignatureRoute serves the detached index signature, or 404 when the
	// registry is unsigned.
	SignatureRoute = "/index.json.sig"

	// TrustRootRoute serves an operator-provided trust-root document from
	// <Root>/trust-root.json. It is optional and never generated automatically.
	TrustRootRoute = "/trust-root.json"

	// PublishRoute accepts authenticated artifact publishes.
	PublishRoute = "/api/v1/publish"

	// SignedHeader reports whether the served index is signed.
	SignedHeader = "X-NilPM-Signed"
)

// Server serves one self-hosted NilPM registry slice. It never executes
// package code and never fetches trust roots on behalf of clients.
type Server struct {
	repo  *Repository
	token string
}

// NewServer validates cfg and returns an HTTP registry server.
func NewServer(cfg Config) (*Server, error) {
	token := cfg.Token
	if strings.ContainsAny(token, "\r\n\x00") {
		return nil, fmt.Errorf("%w: Token contains control characters", ErrInvalidConfig)
	}
	repo, err := NewRepository(cfg)
	if err != nil {
		return nil, err
	}
	return &Server{repo: repo, token: token}, nil
}

// Handler returns the HTTP handler for the registry.
func (s *Server) Handler() http.Handler {
	return s
}

// Repository exposes the underlying repository for local maintenance tasks.
func (s *Server) Repository() *Repository {
	if s == nil {
		return nil
	}
	return s.repo
}

// Signed reports whether the registry signs its index.
func (s *Server) Signed() bool {
	return s != nil && s.repo != nil && s.repo.Signed()
}

// SetBaseURL replaces the advertised origin. Tests use it after binding an
// ephemeral httptest port; deployments should set Config.BaseURL instead.
func (s *Server) SetBaseURL(raw string) error {
	if s == nil || s.repo == nil {
		return fmt.Errorf("%w: nil server", ErrInvalidConfig)
	}
	return s.repo.SetBaseURL(raw)
}

// ServeHTTP implements http.Handler with strict per-route method checks. It
// deliberately does not use http.ServeMux path cleaning: artifact names are
// validated directly so encoded traversal attempts fail closed.
func (s *Server) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if s == nil || s.repo == nil {
		writeJSONError(w, http.StatusInternalServerError, "server is not initialized")
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")

	if req == nil || req.URL == nil {
		writeJSONError(w, http.StatusBadRequest, "invalid request")
		return
	}
	path := req.URL.Path
	if strings.ContainsAny(path, "\\\x00") {
		writeJSONError(w, http.StatusBadRequest, "unsafe request path")
		return
	}

	switch path {
	case DiscoveryRoute:
		s.handleDiscovery(w, req)
	case IndexRoute:
		s.handleIndex(w, req)
	case SignatureRoute:
		s.handleSignature(w, req)
	case TrustRootRoute:
		s.handleTrustRoot(w, req)
	case PublishRoute:
		s.handlePublish(w, req)
	default:
		if strings.HasPrefix(path, ArtifactPrefix) {
			s.handleArtifact(w, req)
			return
		}
		writeJSONError(w, http.StatusNotFound, "not found")
	}
}

func (s *Server) handleDiscovery(w http.ResponseWriter, req *http.Request) {
	if !allowMethods(w, req, http.MethodGet, http.MethodHead) {
		return
	}
	base, err := s.requestBaseURL(req)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "registry base URL is unavailable")
		return
	}
	document := manager.Discovery{
		FormatVersion: 1,
		Index:         base + IndexRoute,
	}
	if err := document.Validate(); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "registry discovery is invalid")
		return
	}
	data, err := json.Marshal(document)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not encode discovery")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	setSignedHeader(w, s.Signed())
	writeBody(w, req, http.StatusOK, "application/json", data)
}

func (s *Server) handleIndex(w http.ResponseWriter, req *http.Request) {
	if !allowMethods(w, req, http.MethodGet, http.MethodHead) {
		return
	}
	base, err := s.requestBaseURL(req)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "registry base URL is unavailable")
		return
	}
	_, data, err := s.repo.BuildIndexForBase(base)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not build registry index")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	setSignedHeader(w, s.Signed())
	writeBody(w, req, http.StatusOK, "application/json", data)
}

func (s *Server) handleSignature(w http.ResponseWriter, req *http.Request) {
	if !allowMethods(w, req, http.MethodGet, http.MethodHead) {
		return
	}
	if !s.Signed() {
		writeJSONError(w, http.StatusNotFound, "registry index is unsigned")
		return
	}
	base, err := s.requestBaseURL(req)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "registry base URL is unavailable")
		return
	}
	signature, _, err := s.repo.SignatureForBase(base)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not sign registry index")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	setSignedHeader(w, true)
	writeBody(w, req, http.StatusOK, "text/plain; charset=utf-8", []byte(signature))
}

func (s *Server) handleTrustRoot(w http.ResponseWriter, req *http.Request) {
	if !allowMethods(w, req, http.MethodGet, http.MethodHead) {
		return
	}
	path := filepath.Join(s.repo.Root(), "trust-root.json")
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeJSONError(w, http.StatusNotFound, "trust root is not published")
		return
	case err != nil:
		writeJSONError(w, http.StatusInternalServerError, "could not read trust root")
		return
	case !info.Mode().IsRegular():
		writeJSONError(w, http.StatusNotFound, "trust root is not published")
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not read trust root")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-NilPM-Trust-Root", "true")
	writeBody(w, req, http.StatusOK, "application/json", data)
}

func (s *Server) handleArtifact(w http.ResponseWriter, req *http.Request) {
	if !allowMethods(w, req, http.MethodGet, http.MethodHead) {
		return
	}
	name, version, ok := parseArtifactPath(req.URL.Path)
	if !ok {
		writeJSONError(w, http.StatusNotFound, "artifact not found")
		return
	}
	path, err := s.repo.ArtifactPath(name, version)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid artifact name or version")
		return
	}

	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		writeJSONError(w, http.StatusNotFound, "artifact not found")
		return
	case err != nil:
		writeJSONError(w, http.StatusInternalServerError, "could not read artifact")
		return
	case !info.Mode().IsRegular():
		writeJSONError(w, http.StatusNotFound, "artifact not found")
		return
	}

	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, http.StatusNotFound, "artifact not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "could not read artifact")
		return
	}
	defer file.Close()

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Length", strconv.FormatInt(info.Size(), 10))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if req.Method == http.MethodHead {
		return
	}
	if _, err := io.Copy(w, file); err != nil {
		// Headers are already committed; the connection is the only signal.
		return
	}
}

type publishRequest struct {
	Name           string `json:"name"`
	Version        string `json:"version"`
	ArtifactBase64 string `json:"artifact_base64"`
}

type publishResponse struct {
	Status    string `json:"status"`
	Name      string `json:"name"`
	Version   string `json:"version"`
	Integrity string `json:"integrity"`
	Signed    bool   `json:"signed"`
}

func (s *Server) handlePublish(w http.ResponseWriter, req *http.Request) {
	if !allowMethods(w, req, http.MethodPost) {
		return
	}
	if !s.authorize(w, req) {
		return
	}
	if contentType := strings.TrimSpace(req.Header.Get("Content-Type")); contentType != "" {
		mediaType, _, err := mime.ParseMediaType(contentType)
		if err != nil || mediaType != "application/json" {
			writeJSONError(w, http.StatusUnsupportedMediaType, "publish requires application/json")
			return
		}
	}

	limit := s.publishBodyLimit()
	if req.Body == nil {
		writeJSONError(w, http.StatusBadRequest, "publish body is required")
		return
	}
	if req.ContentLength > limit {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "publish request body is too large")
		return
	}
	body := http.MaxBytesReader(w, req.Body, limit)
	decoder := json.NewDecoder(body)
	decoder.DisallowUnknownFields()

	var request publishRequest
	if err := decoder.Decode(&request); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "publish request body is too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "invalid publish JSON")
		return
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		writeJSONError(w, http.StatusBadRequest, "trailing data after publish JSON")
		return
	}

	request.Name = strings.TrimSpace(request.Name)
	request.Version = strings.TrimSpace(request.Version)
	if err := manager.ValidatePackageName(request.Name); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid package name")
		return
	}
	if err := manager.ValidatePackageVersion(request.Version); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid package version")
		return
	}
	if strings.TrimSpace(request.ArtifactBase64) == "" {
		writeJSONError(w, http.StatusBadRequest, "artifact_base64 is required")
		return
	}
	artifact, err := decodeArtifactBase64(request.ArtifactBase64)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "artifact_base64 is not valid base64")
		return
	}
	if int64(len(artifact)) > s.repo.MaxArtifactBytes() {
		writeJSONError(w, http.StatusRequestEntityTooLarge, "artifact exceeds the configured size limit")
		return
	}

	if err := s.repo.PutArtifact(request.Name, request.Version, artifact); err != nil {
		if errors.Is(err, ErrArtifactTooLarge) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "artifact exceeds the configured size limit")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "could not store artifact")
		return
	}

	// Rebuild immediately so a configured static index stays in sync. A
	// request-derived base URL cannot be persisted: the index is still rebuilt
	// for the response and remains available dynamically.
	base, err := s.requestBaseURL(req)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "registry base URL is unavailable")
		return
	}
	if _, _, err := s.repo.BuildIndexForBase(base); err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not rebuild registry index")
		return
	}
	if s.repo.BaseURL() != "" {
		if _, err := s.repo.WriteIndex(); err != nil {
			writeJSONError(w, http.StatusInternalServerError, "could not persist registry index")
			return
		}
	}

	data, err := json.Marshal(publishResponse{
		Status:    "ok",
		Name:      request.Name,
		Version:   request.Version,
		Integrity: manager.SHA256Integrity(artifact).String(),
		Signed:    s.Signed(),
	})
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "could not encode response")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeBody(w, req, http.StatusOK, "application/json", data)
}

func (s *Server) authorize(w http.ResponseWriter, req *http.Request) bool {
	if s.token == "" {
		return true
	}
	if !bearerTokenMatches(req.Header.Get("Authorization"), s.token) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="nilpmd"`)
		writeJSONError(w, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func bearerTokenMatches(header, token string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	presented := strings.TrimSpace(header[len(prefix):])
	// Hash both values first so the comparison itself is constant-time even
	// when lengths differ.
	presentedHash := sha256.Sum256([]byte(presented))
	tokenHash := sha256.Sum256([]byte(token))
	return subtle.ConstantTimeCompare(presentedHash[:], tokenHash[:]) == 1
}

func (s *Server) requestBaseURL(req *http.Request) (string, error) {
	if base := s.repo.BaseURL(); base != "" {
		return base, nil
	}
	if req == nil || strings.TrimSpace(req.Host) == "" {
		return "", fmt.Errorf("%w: request has no host", ErrBaseURLRequired)
	}
	scheme := "http"
	if req.TLS != nil {
		scheme = "https"
	}
	base := scheme + "://" + req.Host
	normalized, err := normalizeBaseURL(base)
	if err != nil {
		return "", err
	}
	if normalized == "" {
		return "", ErrBaseURLRequired
	}
	return normalized, nil
}

func (s *Server) publishBodyLimit() int64 {
	maxArtifact := s.repo.MaxArtifactBytes()
	// Base64 expands by 4/3; reserve an extra 64 KiB for JSON overhead.
	limit := maxArtifact/3*4 + maxArtifact + 64<<10
	if limit < 64<<10 {
		limit = 64 << 10
	}
	return limit
}

func decodeArtifactBase64(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	encodings := [...]*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
	}
	var lastErr error
	for _, encoding := range encodings {
		decoded, err := encoding.DecodeString(value)
		if err == nil {
			return decoded, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

// parseArtifactPath extracts name and version from
// /artifacts/<name>/<version>.tar.gz. Scoped names contain one slash, so the
// version is always the final segment.
func parseArtifactPath(path string) (name, version string, ok bool) {
	rest := strings.TrimPrefix(path, ArtifactPrefix)
	if rest == path || rest == "" {
		return "", "", false
	}
	if strings.ContainsAny(rest, "\\\x00") {
		return "", "", false
	}
	const suffix = ".tar.gz"
	if !strings.HasSuffix(rest, suffix) {
		return "", "", false
	}
	stem := strings.TrimSuffix(rest, suffix)
	sep := strings.LastIndexByte(stem, '/')
	if sep <= 0 || sep == len(stem)-1 {
		return "", "", false
	}
	return stem[:sep], stem[sep+1:], true
}

func allowMethods(w http.ResponseWriter, req *http.Request, methods ...string) bool {
	for _, method := range methods {
		if req.Method == method {
			return true
		}
	}
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
	return false
}

func setSignedHeader(w http.ResponseWriter, signed bool) {
	if signed {
		w.Header().Set(SignedHeader, "true")
		return
	}
	w.Header().Set(SignedHeader, "false")
}

func writeBody(w http.ResponseWriter, req *http.Request, status int, contentType string, data []byte) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.WriteHeader(status)
	if req != nil && req.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	data, err := json.Marshal(struct {
		Error string `json:"error"`
	}{Error: message})
	if err != nil {
		http.Error(w, message, status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(data)
}
