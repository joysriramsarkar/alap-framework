package router

import (
	"errors"
	"strings"
	"testing"
)

func TestValidateAcceptsDeterministicOverlaps(t *testing.T) {
	r := New()
	r.GET("/users/me", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/users/{id}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/files/static", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/files/*path", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/numbers/{id:int}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/uuids/{id:uuid}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/{id}/a", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/{name}/b", func(*Context) (interface{}, error) { return nil, nil })
	r.POST("/users/{id}", func(*Context) (interface{}, error) { return nil, nil })

	if err := r.Validate(); err != nil {
		t.Fatalf("unexpected conflicts: %v", err)
	}
	if conflicts := r.Conflicts(); len(conflicts) != 0 {
		t.Fatalf("conflicts = %v", conflicts)
	}
}

func TestValidateReportsDuplicateRoute(t *testing.T) {
	r := New()
	r.GET("/dup", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("//dup/", func(*Context) (interface{}, error) { return nil, nil })

	err := r.Validate()
	if err == nil {
		t.Fatal("expected duplicate conflict")
	}
	var conflictErr *RouteConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("error type = %T", err)
	}
	if len(conflictErr.Conflicts) != 1 || conflictErr.Conflicts[0].Kind != ConflictDuplicate {
		t.Fatalf("conflicts = %#v", conflictErr.Conflicts)
	}
	if !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("error text = %q", err.Error())
	}
}

func TestValidateReportsAmbiguousParamKinds(t *testing.T) {
	cases := []struct {
		name     string
		register func(*Router)
		want     ConflictKind
	}{
		{
			name: "parameter names",
			register: func(r *Router) {
				r.GET("/{id}", func(*Context) (interface{}, error) { return nil, nil })
				r.GET("/{name}", func(*Context) (interface{}, error) { return nil, nil })
			},
			want: ConflictParamParam,
		},
		{
			name: "unconstrained overlaps constrained",
			register: func(r *Router) {
				r.GET("/{id:int}", func(*Context) (interface{}, error) { return nil, nil })
				r.GET("/{name}", func(*Context) (interface{}, error) { return nil, nil })
			},
			want: ConflictParamParam,
		},
		{
			name: "parameter and wildcard",
			register: func(r *Router) {
				r.GET("/x/{id}", func(*Context) (interface{}, error) { return nil, nil })
				r.GET("/x/*rest", func(*Context) (interface{}, error) { return nil, nil })
			},
			want: ConflictParamWildcard,
		},
		{
			name: "two wildcards",
			register: func(r *Router) {
				r.GET("/a/*left", func(*Context) (interface{}, error) { return nil, nil })
				r.GET("/a/*right", func(*Context) (interface{}, error) { return nil, nil })
			},
			want: ConflictWildcardWildcard,
		},
		{
			name: "unreachable suffix after wildcard",
			register: func(r *Router) {
				r.GET("/a/*rest/b", func(*Context) (interface{}, error) { return nil, nil })
			},
			want: ConflictUnreachable,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			r := New()
			test.register(r)
			conflicts := r.Conflicts()
			if len(conflicts) == 0 {
				t.Fatal("expected conflicts")
			}
			if conflicts[0].Kind != test.want {
				t.Fatalf("kind = %q, want %q (%v)", conflicts[0].Kind, test.want, conflicts)
			}
		})
	}
}

func TestEarlierParamAmbiguitySurvivesDeterministicTail(t *testing.T) {
	r := New()
	r.GET("/{id}/a/*rest", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/{name}/a/b", func(*Context) (interface{}, error) { return nil, nil })

	conflicts := r.Conflicts()
	if len(conflicts) == 0 {
		t.Fatal("expected param-name ambiguity")
	}
	if conflicts[0].Kind != ConflictParamParam {
		t.Fatalf("kind = %q, want %q (%v)", conflicts[0].Kind, ConflictParamParam, conflicts)
	}
}

func TestDisjointConstraintsAreNotConflicts(t *testing.T) {
	r := New()
	r.GET("/{id:int}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/{name:uuid}", func(*Context) (interface{}, error) { return nil, nil })

	if err := r.Validate(); err != nil {
		t.Fatalf("int and uuid constraints are disjoint: %v", err)
	}
}

func TestDifferentMethodsAreNotConflicts(t *testing.T) {
	r := New()
	r.GET("/{id}", func(*Context) (interface{}, error) { return nil, nil })
	r.POST("/{name}", func(*Context) (interface{}, error) { return nil, nil })
	r.HEAD("/{other}", func(*Context) (interface{}, error) { return nil, nil })

	if err := r.Validate(); err != nil {
		t.Fatalf("method-specific routes should not conflict: %v", err)
	}
}

func TestConflictsAreDeterministic(t *testing.T) {
	r := New()
	r.GET("/b/{id}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/a/{name}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/a/{id}", func(*Context) (interface{}, error) { return nil, nil })
	r.GET("/a/*rest", func(*Context) (interface{}, error) { return nil, nil })

	first := r.Conflicts()
	if len(first) < 2 {
		t.Fatalf("expected conflicts, got %v", first)
	}
	for i := 0; i < 20; i++ {
		next := r.Conflicts()
		if len(next) != len(first) {
			t.Fatalf("conflict count changed: %v vs %v", first, next)
		}
		for index := range first {
			if first[index] != next[index] {
				t.Fatalf("conflicts not deterministic: %v vs %v", first, next)
			}
		}
	}
}

func TestRouteConflictStringIsReadable(t *testing.T) {
	conflict := RouteConflict{
		Method:       "GET",
		Pattern:      "/{id}",
		OtherPattern: "/{name}",
		Kind:         ConflictParamParam,
		Detail:       "same segment",
	}
	text := conflict.String()
	if !strings.Contains(text, "GET /{id}") || !strings.Contains(text, "param-param") {
		t.Fatalf("unreadable conflict: %q", text)
	}
}
