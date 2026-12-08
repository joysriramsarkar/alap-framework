package middleware

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/joysriramsarkar/alap-framework/web/router"
)

func TestCORSActualOriginPreflightCredentialsWildcardAndRejection(t *testing.T) {
	r := router.New()
	r.Use(CORS(CORSConfig{AllowOrigins: []string{"https://*.example.com"}, AllowMethods: []string{"GET", "POST"}, AllowHeaders: []string{"Content-Type", "Authorization"}, ExposeHeaders: []string{"X-Request-ID"}, AllowCredentials: true, MaxAge: 600}))
	r.GET("/api", func(ctx *router.Context) (interface{}, error) { return "ok", nil })
	ctx := router.NewContext("OPTIONS", "/api")
	ctx.Headers["Origin"] = "https://api.example.com"
	ctx.Headers["Access-Control-Request-Method"] = "POST"
	ctx.Headers["Access-Control-Request-Headers"] = "Content-Type"
	if _, err := r.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	if ctx.ResponseHeaders["Access-Control-Allow-Origin"] != "https://api.example.com" || ctx.ResponseHeaders["Access-Control-Allow-Credentials"] != "true" || ctx.ResponseHeaders["Access-Control-Max-Age"] != "600" {
		t.Fatalf("headers=%+v", ctx.ResponseHeaders)
	}
	if !strings.Contains(ctx.ResponseHeaders["Vary"], "Origin") || !strings.Contains(ctx.ResponseHeaders["Vary"], "Access-Control-Request-Method") {
		t.Fatalf("vary=%q", ctx.ResponseHeaders["Vary"])
	}
	rejected := router.NewContext("OPTIONS", "/api")
	rejected.Headers["Origin"] = "https://evil.example"
	rejected.Headers["Access-Control-Request-Method"] = "GET"
	if _, err := r.Dispatch(rejected); router.StatusFromError(err, 0) != 403 {
		t.Fatalf("origin rejection=%v", err)
	}
}

func TestCORSPreflightRejectsMethodHeaderAndOrigin(t *testing.T) {
	r := router.New()
	r.Use(CORS(CORSConfig{AllowOrigins: []string{"https://example.com"}, AllowMethods: []string{"GET"}, AllowHeaders: []string{"Content-Type"}}))
	r.GET("/", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	for _, headers := range []map[string]string{{"Origin": "https://example.com", "Access-Control-Request-Method": "POST"}, {"Origin": "https://example.com", "Access-Control-Request-Method": "GET", "Access-Control-Request-Headers": "X-Secret"}, {"Origin": "https://evil.example", "Access-Control-Request-Method": "GET"}} {
		ctx := router.NewContext("OPTIONS", "/")
		ctx.Headers = headers
		if _, err := r.Dispatch(ctx); router.StatusFromError(err, 0) != 403 {
			t.Fatalf("headers=%v err=%v", headers, err)
		}
	}
}

func TestCORSWildcardCannotBeCombinedWithCredentialsIncorrectly(t *testing.T) {
	r := router.New()
	r.Use(CORS(CORSConfig{AllowOrigins: []string{"*"}, AllowCredentials: true}))
	r.GET("/", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	ctx := router.NewContext("GET", "/")
	ctx.Headers["Origin"] = "https://example.com"
	_, _ = r.Dispatch(ctx)
	if ctx.ResponseHeaders["Access-Control-Allow-Origin"] == "*" {
		t.Fatal("wildcard origin emitted with credentials")
	}
	if ctx.ResponseHeaders["Access-Control-Allow-Origin"] != "https://example.com" {
		t.Fatalf("origin=%q", ctx.ResponseHeaders["Access-Control-Allow-Origin"])
	}
}

func TestBasicAndBearerAuth(t *testing.T) {
	r := router.New()
	r.Use(BasicAuth("nil", "lang"))
	r.GET("/", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	ctx := router.NewContext("GET", "/")
	ctx.Headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte("nil:lang"))
	if _, err := r.Dispatch(ctx); err != nil {
		t.Fatal(err)
	}
	bad := router.NewContext("GET", "/")
	bad.Headers["Authorization"] = "Basic " + base64.StdEncoding.EncodeToString([]byte("nil:wrong"))
	if _, err := r.Dispatch(bad); err == nil {
		t.Fatal("wrong password accepted")
	}
	bearer := router.New()
	bearer.Use(BearerAuth(func(token string) bool { return token == "secret" }))
	bearer.GET("/", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	good := router.NewContext("GET", "/")
	good.Headers["Authorization"] = "Bearer secret"
	if _, err := bearer.Dispatch(good); err != nil {
		t.Fatal(err)
	}
}

func TestCSRFDoubleSubmit(t *testing.T) {
	r := router.New()
	r.Use(CSRF("", ""))
	r.GET("/form", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	r.POST("/form", func(ctx *router.Context) (interface{}, error) { return nil, nil })
	safe := router.NewContext("GET", "/form")
	if _, err := r.Dispatch(safe); err != nil {
		t.Fatal(err)
	}
	if len(safe.ResponseCookies) != 1 {
		t.Fatal("token cookie not issued")
	}
	cookie := safe.ResponseCookies[0]
	unsafe := router.NewContext("POST", "/form")
	unsafe.Cookies[cookie.Name] = cookie.Value
	unsafe.Headers["X-CSRF-Token"] = cookie.Value
	if _, err := r.Dispatch(unsafe); err != nil {
		t.Fatal(err)
	}
	bad := router.NewContext("POST", "/form")
	bad.Cookies[cookie.Name] = cookie.Value
	if _, err := r.Dispatch(bad); err == nil {
		t.Fatal("missing CSRF token accepted")
	}
}
