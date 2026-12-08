package server

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/web/router"
	"github.com/joysriramsarkar/alap-framework/web/sse"
)

func TestExplicitResponsesStatusHeadersCookiesAndContentType(t *testing.T) {
	srv := New("test")
	srv.Router.GET("/created", func(ctx *router.Context) (interface{}, error) {
		return router.HTMLStatus(http.StatusCreated, "<h1>ok</h1>").SetHeader("X-Test", "yes").AddCookie(&http.Cookie{Name: "session", Value: "abc", HttpOnly: true}), nil
	})
	srv.Router.GET("/json", func(ctx *router.Context) (interface{}, error) {
		return router.JSONStatus(http.StatusAccepted, map[string]bool{"ok": true}), nil
	})
	srv.Router.POST("/status", func(ctx *router.Context) (interface{}, error) {
		ctx.SetStatus(http.StatusCreated)
		return map[string]bool{"created": true}, nil
	})

	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/created", nil))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("status=%d", recorder.Code)
	}
	if recorder.Header().Get("Content-Type") != router.ContentTypeHTML {
		t.Fatalf("content-type=%q", recorder.Header().Get("Content-Type"))
	}
	if recorder.Header().Get("X-Test") != "yes" {
		t.Fatal("missing response header")
	}
	if cookies := recorder.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != "session" || !cookies[0].HttpOnly {
		t.Fatalf("cookies=%+v", cookies)
	}
	recorder = httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/json", nil))
	if recorder.Code != http.StatusAccepted || recorder.Header().Get("Content-Type") != router.ContentTypeJSON || !strings.Contains(recorder.Body.String(), `"ok":true`) {
		t.Fatalf("json status=%d type=%q body=%q", recorder.Code, recorder.Header().Get("Content-Type"), recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/status", nil))
	if recorder.Code != http.StatusCreated {
		t.Fatalf("ctx status=%d", recorder.Code)
	}
}

func TestRouterMethodsPatchHeadOptionsAndErrors(t *testing.T) {
	r := router.New()
	called := false
	r.PATCH("/users/{id:int}", func(ctx *router.Context) (interface{}, error) { called = true; return ctx.Param("id"), nil })
	r.HEAD("/health", func(ctx *router.Context) (interface{}, error) { return "ignored", nil })
	r.GET("/get-only", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	if _, err := r.Dispatch(router.NewContext(http.MethodPatch, "/users/42")); err != nil || !called {
		t.Fatalf("patch called=%v err=%v", called, err)
	}
	if _, err := r.Dispatch(router.NewContext(http.MethodPatch, "/users/no")); err == nil {
		t.Fatal("invalid int accepted")
	}

	srv := New("test")
	srv.Router = r
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodHead, "/health", nil))
	if recorder.Body.Len() != 0 {
		t.Fatalf("HEAD body=%q", recorder.Body.String())
	}
	recorder = httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/get-only", nil))
	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	if recorder.Header().Get("Allow") == "" {
		t.Fatal("missing Allow")
	}
	recorder = httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/missing", nil))
	if recorder.Code != http.StatusNotFound {
		t.Fatalf("404 status=%d", recorder.Code)
	}
}

func TestHTTPErrorStatuses(t *testing.T) {
	cases := []struct {
		err    error
		status int
	}{{router.BadRequest("bad"), 400}, {router.Unauthorized("no"), 401}, {router.Forbidden("no"), 403}, {router.NotFound("no"), 404}, {router.Conflict("no"), 409}, {router.UnprocessableEntity("no"), 422}, {router.TooManyRequests("no"), 429}, {router.InternalServerError("no"), 500}, {router.NewHTTPError(503, "no"), 503}, {errors.New("404 legacy"), 404}, {errors.New("404 Not Found: GET /x"), 404}}
	for _, testCase := range cases {
		if got := router.StatusFromError(testCase.err, 500); got != testCase.status {
			t.Errorf("%v status=%d want=%d", testCase.err, got, testCase.status)
		}
	}
}

func TestQueryFormCookiesAndBodyParsing(t *testing.T) {
	srv := New("test")
	srv.Router.POST("/form", func(ctx *router.Context) (interface{}, error) {
		return map[string]interface{}{"name": ctx.FormValue("name"), "tags": ctx.FormValues("tag"), "query": ctx.QueryAll("q"), "cookie": ctx.CookieOrDefault("theme", "light"), "queryInt": ctx.QueryInt("n", 3)}, nil
	})
	form := url.Values{}
	form.Set("name", "NilLang")
	form.Add("tag", "go")
	form.Add("tag", "alap")
	req := httptest.NewRequest(http.MethodPost, "/form?q=a&q=b&n=4", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", router.ContentTypeForm)
	req.AddCookie(&http.Cookie{Name: "theme", Value: "dark"})
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, req)
	if recorder.Code != 200 {
		t.Fatal(recorder.Body.String())
	}
	body := recorder.Body.String()
	for _, want := range []string{`"name":"NilLang"`, `"tags":["go","alap"]`, `"query":["a","b"]`, `"cookie":"dark"`, `"queryInt":4`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s in %s", want, body)
		}
	}
}

func TestMultipartUpload(t *testing.T) {
	srv := New("test")
	srv.Router.POST("/upload", func(ctx *router.Context) (interface{}, error) {
		files := ctx.Files["file"]
		if len(files) != 1 {
			return nil, router.BadRequest("missing file")
		}
		file, err := files[0].Open()
		if err != nil {
			return nil, err
		}
		defer file.Close()
		content, err := io.ReadAll(file)
		if err != nil {
			return nil, err
		}
		return map[string]interface{}{"filename": files[0].Filename, "content": string(content), "field": ctx.FormValue("name")}, nil
	})
	var buffer bytes.Buffer
	writer := multipart.NewWriter(&buffer)
	_ = writer.WriteField("name", "demo")
	part, _ := writer.CreateFormFile("file", "hello.txt")
	_, _ = part.Write([]byte("hello NilLang"))
	_ = writer.Close()
	req := httptest.NewRequest(http.MethodPost, "/upload", &buffer)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, req)
	if recorder.Code != 200 || !strings.Contains(recorder.Body.String(), `"content":"hello NilLang"`) {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestMaxBodySize(t *testing.T) {
	srv := New("test")
	srv.MaxBodySize = 4
	srv.Router.POST("/", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader("12345"))
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, req)
	if recorder.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
	}
}

func TestCookiesAndContextHeaders(t *testing.T) {
	srv := New("test")
	srv.Router.GET("/", func(ctx *router.Context) (interface{}, error) {
		ctx.SetSimpleCookie("name", "value")
		ctx.SetHeader("X-Custom", "ok")
		return "ok", nil
	})
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/", nil))
	if recorder.Header().Get("X-Custom") != "ok" {
		t.Fatal("missing X-Custom")
	}
	if len(recorder.Result().Cookies()) != 1 {
		t.Fatal("missing cookie")
	}
	if recorder.Header().Get("Referrer-Policy") != "strict-origin-when-cross-origin" {
		t.Fatalf("security headers=%v", recorder.Header())
	}
}

func TestGzipCompression(t *testing.T) {
	srv := New("test")
	srv.Compression = true
	payload := strings.Repeat("NilLang Alap ", 100)
	srv.Router.GET("/", func(ctx *router.Context) (interface{}, error) { return router.Text(payload), nil })
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, req)
	if recorder.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("not compressed: %v", recorder.Header())
	}
	reader, err := gzip.NewReader(recorder.Body)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := io.ReadAll(reader)
	if err != nil {
		t.Fatal(err)
	}
	if string(decoded) != payload {
		t.Fatalf("decoded length=%d", len(decoded))
	}
	if !strings.Contains(recorder.Header().Get("Vary"), "Accept-Encoding") {
		t.Fatal("missing Vary")
	}
}

func TestStaticServesFilesAndRejectsTraversalAndSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	public := filepath.Join(root, "public")
	_ = os.Mkdir(public, 0o755)
	_ = os.WriteFile(filepath.Join(public, "hello.txt"), []byte("hello"), 0o644)
	outside := filepath.Join(root, "secret.txt")
	_ = os.WriteFile(outside, []byte("secret"), 0o644)
	symlinkCreated := os.Symlink(outside, filepath.Join(public, "escape.txt")) == nil
	srv := New("test")
	srv.Static("/assets", public)
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/assets/hello.txt", nil))
	if recorder.Code != 200 || recorder.Body.String() != "hello" {
		t.Fatalf("status=%d body=%q", recorder.Code, recorder.Body.String())
	}
	for _, path := range []string{"/assets/../secret.txt", "/assets/%2e%2e/secret.txt"} {
		recorder = httptest.NewRecorder()
		srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
		if recorder.Code == 200 && strings.Contains(recorder.Body.String(), "secret") {
			t.Fatalf("traversal %s served secret", path)
		}
	}
	if symlinkCreated {
		recorder = httptest.NewRecorder()
		srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/assets/escape.txt", nil))
		if recorder.Code == 200 {
			t.Fatal("symlink escape served")
		}
	}
}

func TestSSERoute(t *testing.T) {
	srv := New("test")
	srv.SSE("/events", func(ctx context.Context, emit func(event sse.Event) error) error {
		return emit(sse.Event{Name: "ready", Data: map[string]bool{"ok": true}})
	})
	recorder := httptest.NewRecorder()
	srv.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/events", nil))
	body := recorder.Body.String()
	if recorder.Code != http.StatusOK || recorder.Header().Get("Content-Type") != "text/event-stream; charset=utf-8" || !strings.Contains(body, "event: ready") || !strings.Contains(body, `"ok":true`) {
		t.Fatalf("status=%d type=%q body=%q", recorder.Code, recorder.Header().Get("Content-Type"), body)
	}
}
