package soak

import (
	"fmt"
	"testing"

	"github.com/joysriramsarkar/alap-framework/web/router"
)

func staticHandler(value string) router.HandlerFunc {
	return func(*router.Context) (interface{}, error) { return value, nil }
}

func paramHandler(ctx *router.Context) (interface{}, error) { return ctx.Param("id"), nil }

// markerMiddleware writes to the per-request store without extra allocations
// beyond the store assignment, keeping the benchmark focused on routing.
func markerMiddleware(next router.HandlerFunc) router.HandlerFunc {
	return func(ctx *router.Context) (interface{}, error) {
		ctx.Store["soak"] = true
		return next(ctx)
	}
}

func headerMiddleware(next router.HandlerFunc) router.HandlerFunc {
	return func(ctx *router.Context) (interface{}, error) {
		ctx.SetHeader("X-Soak", "1")
		return next(ctx)
	}
}

func staticRouter() *router.Router {
	r := router.New()
	r.GET("/", staticHandler("root"))
	r.GET("/api/health", staticHandler("ok"))
	return r
}

func paramRouter() *router.Router {
	r := router.New()
	r.GET("/api/users/{id:int}", paramHandler)
	return r
}

func wildcardRouter() *router.Router {
	r := router.New()
	r.GET("/static/*filepath", func(ctx *router.Context) (interface{}, error) {
		return ctx.Param("filepath"), nil
	})
	return r
}

// hundredRouteRouter registers 100 sibling parameterised routes. Lookup has to
// scan the static child list for the matching service prefix, which is exactly
// the cost a large flat route table pays.
func hundredRouteRouter() *router.Router {
	r := router.New()
	for i := 0; i < 100; i++ {
		pattern := fmt.Sprintf("/api/v1/service%03d/{id:int}", i)
		r.GET(pattern, paramHandler)
	}
	return r
}

func BenchmarkRouterMatchStatic(b *testing.B) {
	r := staticRouter()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok := r.Match("GET", "/api/health"); !ok {
			b.Fatal("static route did not match")
		}
	}
}

func BenchmarkRouterMatchParam(b *testing.B) {
	r := paramRouter()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, params, ok := r.Match("GET", "/api/users/42")
		if !ok {
			b.Fatal("param route did not match")
		}
		if params["id"] != "42" {
			b.Fatalf("id param = %q, want 42", params["id"])
		}
	}
}

func BenchmarkRouterMatchWildcard(b *testing.B) {
	r := wildcardRouter()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, params, ok := r.Match("GET", "/static/css/app/theme.css")
		if !ok {
			b.Fatal("wildcard route did not match")
		}
		if params["filepath"] != "css/app/theme.css" {
			b.Fatalf("filepath param = %q", params["filepath"])
		}
	}
}

func BenchmarkRouterMatch100Routes(b *testing.B) {
	r := hundredRouteRouter()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, ok := r.Match("GET", "/api/v1/service050/42"); !ok {
			b.Fatal("100-route table did not match")
		}
	}
}

func BenchmarkRouterDispatchWithMiddleware(b *testing.B) {
	r := router.New()
	r.Use(markerMiddleware)
	r.GET("/api/users/{id:int}", paramHandler, headerMiddleware, markerMiddleware)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := router.NewContext("GET", "/api/users/42")
		if _, err := r.Dispatch(ctx); err != nil {
			b.Fatalf("dispatch error = %v", err)
		}
		if got := ctx.Param("id"); got != "42" {
			b.Fatalf("id param = %q, want 42", got)
		}
	}
}

func BenchmarkRouterDispatch100Routes(b *testing.B) {
	r := hundredRouteRouter()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ctx := router.NewContext("GET", "/api/v1/service050/42")
		if _, err := r.Dispatch(ctx); err != nil {
			b.Fatalf("dispatch error = %v", err)
		}
	}
}
