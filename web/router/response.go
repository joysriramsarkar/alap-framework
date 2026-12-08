package router

import (
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strings"
)

const (
	ContentTypeJSON      = "application/json; charset=utf-8"
	ContentTypeHTML      = "text/html; charset=utf-8"
	ContentTypeText      = "text/plain; charset=utf-8"
	ContentTypeCSS       = "text/css; charset=utf-8"
	ContentTypeJS        = "application/javascript; charset=utf-8"
	ContentTypeEvent     = "text/event-stream; charset=utf-8"
	ContentTypeForm      = "application/x-www-form-urlencoded"
	ContentTypeMultipart = "multipart/form-data"
)

// ResponseBody matches the canonical NilLang server response contract.
// Handlers can return implementations of this interface or a *Response.
type ResponseBody interface {
	ContentType() string
	Bytes() ([]byte, error)
}

// Response is an explicit HTTP response. Ordinary handler return values are
// rendered as JSON; Response permits raw content, status, headers, cookies,
// files, streams, and JSON without relying on context-only conventions.
type Response struct {
	Status      int
	Headers     map[string]string
	Cookies     []*http.Cookie
	ContentType string

	Body   []byte
	Value  interface{}
	Stream io.Reader

	// HasValue distinguishes a JSON null response from an ordinary raw response.
	HasValue bool

	FilePath           string
	Filename           string
	ContentDisposition string
	Hijacked           bool
}

func newResponse(status int, contentType string) *Response {
	if status == 0 {
		status = http.StatusOK
	}
	return &Response{Status: status, ContentType: contentType, Headers: make(map[string]string)}
}

// NewResponse creates a raw response with an explicit status, body and type.
func NewResponse(status int, body []byte, contentType string) *Response {
	r := newResponse(status, contentType)
	r.Body = body
	return r
}

// Text returns a plain-text response.
func Text(text string) *Response { return TextStatus(http.StatusOK, text) }

func TextStatus(status int, text string) *Response {
	r := newResponse(status, ContentTypeText)
	r.Body = []byte(text)
	return r
}

// HTML returns an HTML response. Content inserted into HTML remains the caller's
// responsibility; use SSR renderers or escape untrusted fragments.
func HTML(html string) *Response { return HTMLStatus(http.StatusOK, html) }

func HTMLStatus(status int, html string) *Response {
	r := newResponse(status, ContentTypeHTML)
	r.Body = []byte(html)
	return r
}

// JSON returns an application/json response. Serialization errors are returned
// by the server rather than silently replaced with a successful empty response.
func JSON(value interface{}) *Response { return JSONStatus(http.StatusOK, value) }

func JSONStatus(status int, value interface{}) *Response {
	r := newResponse(status, ContentTypeJSON)
	r.Value = value
	r.HasValue = true
	return r
}

// NoContent returns a 204 response with no body.
func NoContent() *Response {
	r := newResponse(http.StatusNoContent, "")
	return r
}

// Bytes returns a raw byte response.
func Bytes(status int, body []byte, contentType string) *Response {
	return NewResponse(status, body, contentType)
}

// Stream returns a response streamed from reader.
func Stream(reader io.Reader, contentType string) *Response {
	r := newResponse(http.StatusOK, contentType)
	r.Stream = reader
	return r
}

// Redirect returns an HTTP redirect. An optional status can override 303.
func Redirect(url string, status ...int) *Response {
	code := http.StatusSeeOther
	if len(status) > 0 {
		code = status[0]
	}
	r := newResponse(code, ContentTypeText)
	r.Body = []byte(http.StatusText(code))
	r.SetHeader("Location", url)
	return r
}

// File returns a streamed file response. Root restrictions are the caller's
// responsibility; server.Static applies them for router-served static files.
func File(path string) *Response {
	r := newResponse(http.StatusOK, contentTypeForFile(path))
	r.FilePath = path
	return r
}

// Download returns a file response with Content-Disposition attachment.
func Download(path, filename string) *Response {
	r := File(path)
	if filename == "" {
		filename = filepath.Base(path)
	}
	r.Filename = filename
	r.ContentDisposition = mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	r.SetHeader("Content-Disposition", r.ContentDisposition)
	return r
}

// Attachment returns an in-memory attachment response.
func Attachment(body []byte, filename, contentType string) *Response {
	if contentType == "" {
		contentType = contentTypeForFile(filename)
	}
	r := NewResponse(http.StatusOK, body, contentType)
	r.Filename = filename
	r.ContentDisposition = mime.FormatMediaType("attachment", map[string]string{"filename": filename})
	r.SetHeader("Content-Disposition", r.ContentDisposition)
	return r
}

// Hijacked marks a response whose connection has already been taken over
// (for example, by websocket.Upgrade).
func Hijacked() *Response { return &Response{Hijacked: true} }

func (r *Response) SetHeader(key, value string) *Response {
	if r.Headers == nil {
		r.Headers = make(map[string]string)
	}
	r.Headers[key] = value
	return r
}

func (r *Response) SetStatus(status int) *Response { r.Status = status; return r }
func (r *Response) SetContentType(contentType string) *Response {
	r.ContentType = contentType
	return r
}
func (r *Response) AddCookie(cookie *http.Cookie) *Response {
	if cookie != nil {
		r.Cookies = append(r.Cookies, cookie)
	}
	return r
}

func contentTypeForFile(path string) string {
	if typ := mime.TypeByExtension(strings.ToLower(filepath.Ext(path))); typ != "" {
		return typ
	}
	return "application/octet-stream"
}
