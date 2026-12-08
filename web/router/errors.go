package router

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// HTTPError attaches an HTTP status to a handler error. Legacy errors whose
// message starts with a numeric status (for example "404 Not Found") remain
// supported for compatibility.
type HTTPError struct {
	Status  int
	Message string
	Err     error
}

func (e *HTTPError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message == "" {
		return http.StatusText(e.Status)
	}
	return e.Message
}

func (e *HTTPError) Unwrap() error { return e.Err }

func NewHTTPError(status int, message string) *HTTPError {
	if message == "" {
		message = http.StatusText(status)
	}
	return &HTTPError{Status: status, Message: message}
}

func WrapHTTPError(status int, message string, err error) *HTTPError {
	return &HTTPError{Status: status, Message: message, Err: err}
}

func BadRequest(message string) *HTTPError   { return NewHTTPError(http.StatusBadRequest, message) }
func Unauthorized(message string) *HTTPError { return NewHTTPError(http.StatusUnauthorized, message) }
func Forbidden(message string) *HTTPError    { return NewHTTPError(http.StatusForbidden, message) }
func NotFound(message string) *HTTPError     { return NewHTTPError(http.StatusNotFound, message) }
func Conflict(message string) *HTTPError     { return NewHTTPError(http.StatusConflict, message) }
func UnprocessableEntity(message string) *HTTPError {
	return NewHTTPError(http.StatusUnprocessableEntity, message)
}
func TooManyRequests(message string) *HTTPError {
	return NewHTTPError(http.StatusTooManyRequests, message)
}
func InternalServerError(message string) *HTTPError {
	return NewHTTPError(http.StatusInternalServerError, message)
}

// StatusFromError returns a handler error's HTTP status. Unknown errors map to
// fallback, which is normally 500.
func StatusFromError(err error, fallback int) int {
	if err == nil {
		return http.StatusOK
	}
	if httpErr, ok := err.(*HTTPError); ok && validStatus(httpErr.Status) {
		return httpErr.Status
	}
	// HTTPError implements error with a pointer receiver; values are not error
	// implementations. Keep this branch free rather than weakening that contract.
	if status, _, ok := legacyStatusPrefix(err.Error()); ok {
		return status
	}
	return fallback
}

// ErrorMessage returns a client-safe message when an error carries an HTTP
// status, and otherwise returns err.Error().
func ErrorMessage(err error) string {
	if err == nil {
		return ""
	}
	if httpErr, ok := err.(*HTTPError); ok {
		return httpErr.Error()
	}
	// Only *HTTPError implements error; non-pointer values are not valid errors.
	if _, message, ok := legacyStatusPrefix(err.Error()); ok {
		return message
	}
	return err.Error()
}

func legacyStatusPrefix(text string) (status int, message string, ok bool) {
	if len(text) < 3 {
		return 0, "", false
	}
	end := strings.IndexByte(text, ' ')
	if end < 1 {
		end = len(text)
	}
	statusText := text[:end]
	n, err := strconv.Atoi(statusText)
	if err != nil || !validStatus(n) {
		return 0, "", false
	}
	message = strings.TrimSpace(strings.TrimPrefix(text[end:], " "))
	if message == "" {
		message = http.StatusText(n)
	}
	return n, message, true
}

func validStatus(status int) bool { return status >= 100 && status <= 599 }

func methodNotAllowedError(method, path string) error {
	return &HTTPError{Status: http.StatusMethodNotAllowed, Message: fmt.Sprintf("405 Method Not Allowed: %s %s", method, path)}
}

func notFoundError(method, path string) error {
	return &HTTPError{Status: http.StatusNotFound, Message: fmt.Sprintf("404 Not Found: %s %s", method, path)}
}
