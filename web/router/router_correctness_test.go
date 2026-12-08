package router

import (
	"errors"
	"net/http"
	"testing"
)

func mustRoute(t *testing.T, router *Router, method, path string) interface{} {
	t.Helper()
	result, err := router.Dispatch(NewContext(method, path))
	if err != nil {
		t.Fatalf("%s %s: unexpected error: %v", method, path, err)
	}
	return result
}

func TestPathNormalizationAndTrailingSlashes(t *testing.T) {
	r := New()
	r.GET("/a//b/", func(*Context) (interface{}, error) { return "ab", nil })
	r.GET("/", func(*Context) (interface{}, error) { return "root", nil })
	r.GET("//c//", func(*Context) (interface{}, error) { return "c", nil })

	matches := []struct {
		path string
		want string
	}{
		{"/a/b", "ab"},
		{"/a/b/", "ab"},
		{"/a//b", "ab"},
		{"//a///b//", "ab"},
		{"/c", "c"},
		{"//c/", "c"},
		{"/", "root"},
		{"", "root"},
		{"///", "root"},
	}
	for _, test := range matches {
		if got := mustRoute(t, r, http.MethodGet, test.path); got != test.want {
			t.Errorf("GET %q = %v, want %v", test.path, got, test.want)
		}
	}

	if _, err := r.Dispatch(NewContext(http.MethodGet, "/a/b/c")); err == nil {
		t.Fatal("expected /a/b/c not to match /a/b")
	}
}

func TestPercentEncodedAndDotSegmentsRemainLiteral(t *testing.T) {
	r := New()
	r.GET("/files/secret", func(*Context) (interface{}, error) { return "static", nil })
	r.GET("/files/{name}", func(ctx *Context) (interface{}, error) { return ctx.Param("name"), nil })
	r.GET("/tree/*path", func(ctx *Context) (interface{}, error) { return ctx.Param("path"), nil })

	// Match receives a path; it must not percent-decode or resolve dot segments.
	cases := []struct {
		path string
		want string
	}{
		{"/files/%2e%2e", "%2e%2e"},
		{"/files/%2f", "%2f"},
		{"/tree/../etc/passwd", "../etc/passwd"},
		{"/tree/%2e%2e/%2f", "%2e%2e/%2f"},
	}
	for _, test := range cases {
		if got := mustRoute(t, r, http.MethodGet, test.path); got != test.want {
			t.Errorf("GET %q = %v, want %v", test.path, got, test.want)
		}
	}

	// A literal dot segment is just another single-segment parameter value.
	if got := mustRoute(t, r, http.MethodGet, "/files/."); got != "." {
		t.Fatalf("literal dot = %v, want .", got)
	}
	if got := mustRoute(t, r, http.MethodGet, "/files/secret"); got != "static" {
		t.Fatalf("static route lost priority: %v", got)
	}
}

func TestStaticSegmentOutranksParamRegardlessOfRegistrationOrder(t *testing.T) {
	r := New()
	r.GET("/users/{id}", func(ctx *Context) (interface{}, error) { return "param:" + ctx.Param("id"), nil })
	r.GET("/users/me", func(*Context) (interface{}, error) { return "static", nil })

	if got := mustRoute(t, r, http.MethodGet, "/users/me"); got != "static" {
		t.Fatalf("/users/me = %v, want static", got)
	}
	if got := mustRoute(t, r, http.MethodGet, "/users/42"); got != "param:42" {
		t.Fatalf("/users/42 = %v, want param:42", got)
	}
}

func TestHEADFallsBackToGETAndOPTIONSIsAutomatic(t *testing.T) {
	r := New()
	r.GET("/resource", func(ctx *Context) (interface{}, error) { return "get:" + ctx.Method, nil })

	if got := mustRoute(t, r, http.MethodHead, "/resource"); got != "get:HEAD" {
		t.Fatalf("HEAD = %v, want get:HEAD", got)
	}

	result, err := r.Dispatch(NewContext(http.MethodOptions, "/resource"))
	if err != nil {
		t.Fatalf("OPTIONS: %v", err)
	}
	status, ok := result.(map[string]string)
	if !ok || status["status"] != "ok" {
		t.Fatalf("OPTIONS result = %#v", result)
	}

	// An explicitly registered OPTIONS handler must override discovery.
	r.OPTIONS("/resource", func(*Context) (interface{}, error) { return "explicit", nil })
	if got := mustRoute(t, r, http.MethodOptions, "/resource"); got != "explicit" {
		t.Fatalf("explicit OPTIONS = %v", got)
	}

	// HEAD must not fall back to GET when an explicit HEAD route exists.
	r.HEAD("/resource", func(*Context) (interface{}, error) { return "explicit-head", nil })
	if got := mustRoute(t, r, http.MethodHead, "/resource"); got != "explicit-head" {
		t.Fatalf("explicit HEAD = %v", got)
	}
}

func TestMethodNotAllowedAndAllowOrdering(t *testing.T) {
	r := New()
	r.GET("/resource", func(*Context) (interface{}, error) { return "ok", nil })
	r.POST("/resource", func(*Context) (interface{}, error) { return "ok", nil })
	r.DELETE("/resource", func(*Context) (interface{}, error) { return "ok", nil })

	_, err := r.Dispatch(NewContext(http.MethodPut, "/resource"))
	if err == nil {
		t.Fatal("expected 405")
	}
	if status := StatusFromError(err, http.StatusInternalServerError); status != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", status)
	}

	want := []string{"DELETE", "GET", "HEAD", "OPTIONS", "POST"}
	for i := 0; i < 20; i++ {
		got := r.AllowedMethods("/resource")
		if len(got) != len(want) {
			t.Fatalf("AllowedMethods = %v, want %v", got, want)
		}
		for index := range want {
			if got[index] != want[index] {
				t.Fatalf("AllowedMethods = %v, want sorted %v", got, want)
			}
		}
	}
	if methods := r.AllowedMethods("/missing"); methods != nil {
		t.Fatalf("AllowedMethods(missing) = %v, want nil", methods)
	}

	allowed := r.AllowedMethods("/resource/")
	if len(allowed) != len(want) || allowed[1] != "GET" {
		t.Fatalf("AllowedMethods with trailing slash = %v", allowed)
	}
}

func TestAnyAndWildcardMethods(t *testing.T) {
	r := New()
	r.Any("/any", func(ctx *Context) (interface{}, error) { return ctx.Method, nil })

	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"} {
		if got := mustRoute(t, r, method, "/any"); got != method {
			t.Errorf("%s = %v, want %v", method, got, method)
		}
	}
	methods := r.AllowedMethods("/any")
	want := []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"}
	if len(methods) != len(want) {
		t.Fatalf("methods = %v, want %v", methods, want)
	}
	for index := range want {
		if methods[index] != want[index] {
			t.Fatalf("methods = %v, want %v", methods, want)
		}
	}
}

func TestFailedParamBranchDoesNotLeakIntoSuccessfulSibling(t *testing.T) {
	r := New()
	r.GET("/{id}/x/{id}/deep", func(*Context) (interface{}, error) { return "deep", nil })
	r.GET("/{id}/x/{other}/ok", func(ctx *Context) (interface{}, error) {
		return ctx.Param("id") + ":" + ctx.Param("other"), nil
	})

	route, params, ok := r.Match(http.MethodGet, "/foo/x/bar/ok")
	if !ok || route == nil {
		t.Fatal("expected route match")
	}
	if params["id"] != "foo" {
		t.Fatalf("ancestor param leaked away: params=%v", params)
	}
	if params["other"] != "bar" {
		t.Fatalf("sibling param missing: params=%v", params)
	}
	if len(params) != 2 {
		t.Fatalf("unexpected stale params: %v", params)
	}
	if got := mustRoute(t, r, http.MethodGet, "/foo/x/bar/ok"); got != "foo:bar" {
		t.Fatalf("dispatch = %v, want foo:bar", got)
	}
}

func TestWildcardBranchParamsDoNotLeak(t *testing.T) {
	r := New()
	r.GET("/{id}/a/*rest", func(ctx *Context) (interface{}, error) {
		return ctx.Param("id") + ":" + ctx.Param("rest"), nil
	})
	// This parameter branch is tried first and fails at the final literal, so the
	// wildcard branch is selected. Its capture must not inherit the failed
	// branch's "tail" parameter, and the ancestor "id" must survive.
	r.GET("/{id}/a/{tail}/deep", func(*Context) (interface{}, error) { return "deep", nil })

	_, params, ok := r.Match(http.MethodGet, "/root/a/leaf")
	if !ok {
		t.Fatal("expected match")
	}
	if params["id"] != "root" || params["rest"] != "leaf" {
		t.Fatalf("params = %v, want id=root rest=leaf", params)
	}
	if _, leaked := params["tail"]; leaked {
		t.Fatalf("failed param branch leaked: %v", params)
	}
	if got := mustRoute(t, r, http.MethodGet, "/root/a/leaf"); got != "root:leaf" {
		t.Fatalf("dispatch = %v, want root:leaf", got)
	}
}

func TestMatchErrorsRemainHTTPErrors(t *testing.T) {
	r := New()
	r.GET("/only-get", func(*Context) (interface{}, error) { return nil, nil })

	_, err := r.Dispatch(NewContext(http.MethodPost, "/only-get"))
	if err == nil {
		t.Fatal("expected error")
	}
	var httpErr *HTTPError
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusMethodNotAllowed {
		t.Fatalf("error = %v (%T), want *HTTPError 405", err, err)
	}

	_, err = r.Dispatch(NewContext(http.MethodGet, "/nope"))
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.As(err, &httpErr) || httpErr.Status != http.StatusNotFound {
		t.Fatalf("error = %v (%T), want *HTTPError 404", err, err)
	}
}
