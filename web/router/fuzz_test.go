package router

import (
	"net/http"
	"testing"
)

func fuzzRouter() *Router {
	r := New()
	r.GET("/", func(*Context) (interface{}, error) { return "root", nil })
	r.GET("/users/me", func(*Context) (interface{}, error) { return "me", nil })
	r.GET("/users/{id:int}", func(ctx *Context) (interface{}, error) { return ctx.Param("id"), nil })
	r.POST("/users/{id:int}/posts/{post}", func(ctx *Context) (interface{}, error) {
		return ctx.Param("id") + ":" + ctx.Param("post"), nil
	})
	r.GET("/files/*path", func(ctx *Context) (interface{}, error) { return ctx.Param("path"), nil })
	r.OPTIONS("/explicit", func(*Context) (interface{}, error) { return "options", nil })
	return r
}

func FuzzMatchNeverPanics(f *testing.F) {
	seeds := []struct {
		method string
		path   string
	}{
		{"GET", "/"},
		{"GET", "/users/me"},
		{"GET", "/users/42"},
		{"GET", "/users/not-an-int"},
		{"POST", "/users/42/posts/hello"},
		{"GET", "/files/a/b/c"},
		{"GET", "/a//b///c/"},
		{"GET", "/%2e%2e/%2f/."},
		{"HEAD", "/users/me"},
		{"OPTIONS", "/explicit"},
		{"", ""},
	}
	for _, seed := range seeds {
		f.Add(seed.method, seed.path)
	}

	r := fuzzRouter()
	f.Fuzz(func(t *testing.T, method, path string) {
		_, _, _ = r.Match(method, path)
		_ = r.PathExists(path)
		_ = r.AllowedMethods(path)
	})
}

func FuzzDispatchNeverPanics(f *testing.F) {
	f.Add("GET", "/users/42")
	f.Add("POST", "/users/42/posts/x")
	f.Add("HEAD", "/users/me")
	f.Add("PUT", "/users/me")
	f.Add("GET", "//files//a/../b")
	f.Add("OPTIONS", "/")

	r := fuzzRouter()
	f.Fuzz(func(t *testing.T, method, path string) {
		ctx := NewContext(method, path)
		_, _ = r.Dispatch(ctx)
		if ctx.StatusCode < http.StatusContinue || ctx.StatusCode > 599 {
			t.Fatalf("dispatch left invalid status %d", ctx.StatusCode)
		}
	})
}
