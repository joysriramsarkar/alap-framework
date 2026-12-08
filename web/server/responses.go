package server

import "encoding/json"

// Canonical NilLang-compatible ResponseBody implementations. Explicit
// router.Response is preferred when status, headers or cookies are required.
type HTMLResponse struct{ HTML string }

func (h HTMLResponse) ContentType() string    { return "text/html; charset=utf-8" }
func (h HTMLResponse) Bytes() ([]byte, error) { return []byte(h.HTML), nil }

type JSONResponse struct{ Data interface{} }

func (j JSONResponse) ContentType() string    { return "application/json; charset=utf-8" }
func (j JSONResponse) Bytes() ([]byte, error) { return json.Marshal(j.Data) }

type TextResponse struct{ Text string }

func (t TextResponse) ContentType() string    { return "text/plain; charset=utf-8" }
func (t TextResponse) Bytes() ([]byte, error) { return []byte(t.Text), nil }

type CSSResponse struct{ CSS string }

func (c CSSResponse) ContentType() string    { return "text/css; charset=utf-8" }
func (c CSSResponse) Bytes() ([]byte, error) { return []byte(c.CSS), nil }

type JSResponse struct{ JS string }

func (j JSResponse) ContentType() string    { return "application/javascript; charset=utf-8" }
func (j JSResponse) Bytes() ([]byte, error) { return []byte(j.JS), nil }
