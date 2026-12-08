package router

import (
	"fmt"
	"sort"
	"strings"
)

// ConflictKind classifies a route conflict found by Router.Conflicts/Validate.
type ConflictKind string

const (
	// ConflictDuplicate means the same method and normalized pattern were added
	// more than once. The last registration silently wins at match time.
	ConflictDuplicate ConflictKind = "duplicate"
	// ConflictParamParam means two parameter branches at the same position can
	// match the same segment (for example /{id} and /{name}). Registration order
	// decides which branch wins, so the loser is ambiguous.
	ConflictParamParam ConflictKind = "param-param"
	// ConflictParamWildcard means a parameter branch and a wildcard branch share
	// the same position. The parameter branch wins for one-segment remainders,
	// but both routes can match the same request.
	ConflictParamWildcard ConflictKind = "param-wildcard"
	// ConflictWildcardWildcard means two wildcard branches at the same position
	// match the same remainder.
	ConflictWildcardWildcard ConflictKind = "wildcard-wildcard"
	// ConflictUnreachable means a route has segments after a wildcard. The
	// matcher stops at the wildcard node, so those trailing segments can never be
	// matched.
	ConflictUnreachable ConflictKind = "unreachable"
)

// RouteConflict describes one ambiguous or unreachable route registration.
//
// Static segments deliberately outrank parameter and wildcard segments. A pair
// such as /users/me and /users/{id} is deterministic (the static route wins) and
// is therefore not reported as ambiguous. Overlaps between equally ranked
// dynamic branches are reported.
type RouteConflict struct {
	Method       string
	Pattern      string
	OtherPattern string
	Kind         ConflictKind
	Detail       string
}

func (c RouteConflict) String() string {
	method := c.Method
	if method == "" {
		method = "*"
	}
	if c.OtherPattern != "" && c.OtherPattern != c.Pattern {
		return fmt.Sprintf("%s %s conflicts with %s (%s): %s", method, c.Pattern, c.OtherPattern, c.Kind, c.Detail)
	}
	return fmt.Sprintf("%s %s (%s): %s", method, c.Pattern, c.Kind, c.Detail)
}

func (c RouteConflict) Error() string { return c.String() }

// RouteConflictError aggregates all conflicts returned by Router.Validate.
type RouteConflictError struct {
	Conflicts []RouteConflict
}

func (e *RouteConflictError) Error() string {
	if e == nil || len(e.Conflicts) == 0 {
		return ""
	}
	parts := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		parts = append(parts, conflict.String())
	}
	return "route conflicts: " + strings.Join(parts, "; ")
}

// Conflicts reports ambiguous, duplicate, or unreachable route registrations
// without panicking. An empty result means matching is unambiguous.
func (r *Router) Conflicts() []RouteConflict {
	r.mu.RLock()
	routes := make([]RouteInfo, len(r.routes))
	copy(routes, r.routes)
	r.mu.RUnlock()

	segments := make(map[string][]routeSegment, len(routes))
	parsed := func(pattern string) []routeSegment {
		if cached, ok := segments[pattern]; ok {
			return cached
		}
		result := parseRoutePattern(pattern)
		segments[pattern] = result
		return result
	}

	seen := make(map[string]struct{}, len(routes))
	conflicts := make([]RouteConflict, 0)
	appendConflict := func(conflict RouteConflict) {
		conflicts = append(conflicts, conflict)
	}

	for _, route := range routes {
		key := route.Method + "\x00" + route.Pattern
		if _, exists := seen[key]; exists {
			appendConflict(RouteConflict{
				Method:       route.Method,
				Pattern:      route.Pattern,
				OtherPattern: route.Pattern,
				Kind:         ConflictDuplicate,
				Detail:       "route registered more than once; the last handler wins",
			})
			continue
		}
		seen[key] = struct{}{}

		parts := parsed(route.Pattern)
		for index, part := range parts {
			if part.kind == segmentWildcard && index != len(parts)-1 {
				appendConflict(RouteConflict{
					Method:       route.Method,
					Pattern:      route.Pattern,
					OtherPattern: route.Pattern,
					Kind:         ConflictUnreachable,
					Detail:       fmt.Sprintf("wildcard %q must be the final segment", part.name),
				})
				break
			}
		}
	}

	for i := 0; i < len(routes); i++ {
		left := routes[i]
		leftSegments := parsed(left.Pattern)
		for j := i + 1; j < len(routes); j++ {
			right := routes[j]
			if left.Method != right.Method || left.Pattern == right.Pattern {
				continue
			}
			kind, detail, ambiguous := compareRoutePatterns(leftSegments, parsed(right.Pattern))
			if !ambiguous {
				continue
			}
			appendConflict(RouteConflict{
				Method:       left.Method,
				Pattern:      left.Pattern,
				OtherPattern: right.Pattern,
				Kind:         kind,
				Detail:       detail,
			})
		}
	}

	sort.Slice(conflicts, func(i, j int) bool {
		a, b := conflicts[i], conflicts[j]
		if a.Method != b.Method {
			return a.Method < b.Method
		}
		if a.Pattern != b.Pattern {
			return a.Pattern < b.Pattern
		}
		if a.OtherPattern != b.OtherPattern {
			return a.OtherPattern < b.OtherPattern
		}
		return a.Kind < b.Kind
	})
	return conflicts
}

// Validate returns a *RouteConflictError if Conflicts reports anything, and nil
// otherwise. It is suitable for startup checks and tests.
func (r *Router) Validate() error {
	conflicts := r.Conflicts()
	if len(conflicts) == 0 {
		return nil
	}
	return &RouteConflictError{Conflicts: conflicts}
}

type routeSegmentKind uint8

const (
	segmentStatic routeSegmentKind = iota
	segmentParam
	segmentWildcard
)

type routeSegment struct {
	kind       routeSegmentKind
	literal    string
	name       string
	constraint string
}

func parseRoutePattern(pattern string) []routeSegment {
	parts := split(pattern)
	result := make([]routeSegment, 0, len(parts))
	for _, part := range parts {
		switch {
		case strings.HasPrefix(part, "*"):
			name := strings.TrimPrefix(part, "*")
			if name == "" {
				name = "filepath"
			}
			result = append(result, routeSegment{kind: segmentWildcard, name: name})
		case strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}"):
			raw := part[1 : len(part)-1]
			segment := routeSegment{kind: segmentParam, name: raw}
			if index := strings.Index(raw, ":"); index != -1 {
				segment.name = raw[:index]
				segment.constraint = raw[index+1:]
			}
			result = append(result, segment)
		case strings.HasPrefix(part, ":"):
			result = append(result, routeSegment{kind: segmentParam, name: part[1:]})
		default:
			result = append(result, routeSegment{kind: segmentStatic, literal: part})
		}
	}
	return result
}

// compareRoutePatterns reports whether two patterns can match the same request
// in an order-dependent way. Static-vs-dynamic overlaps are deterministic and
// are not conflicts; param-vs-param, param-vs-wildcard, and
// wildcard-vs-wildcard overlaps are.
func compareRoutePatterns(left, right []routeSegment) (ConflictKind, string, bool) {
	var (
		ambiguous ConflictKind
		detail    string
	)
	for i, j := 0, 0; ; {
		if i >= len(left) || j >= len(right) {
			if i >= len(left) && j >= len(right) && ambiguous != "" {
				return ambiguous, detail, true
			}
			return "", "", false
		}
		a, b := left[i], right[j]
		switch {
		case a.kind == segmentWildcard && b.kind == segmentWildcard:
			return ConflictWildcardWildcard,
				fmt.Sprintf("wildcards %q and %q match the same remainder", a.name, b.name), true
		case a.kind == segmentWildcard || b.kind == segmentWildcard:
			if (a.kind == segmentWildcard && b.kind == segmentParam) ||
				(b.kind == segmentWildcard && a.kind == segmentParam) {
				return ConflictParamWildcard,
					"parameter and wildcard branches can match the same request", true
			}
			// A static branch outranks a wildcard branch deterministically, so
			// there is no new ambiguity. If an earlier parameter branch was
			// already ambiguous, however, both routes still match the same
			// requests and that earlier order dependency remains.
			if ambiguous != "" {
				return ambiguous, detail, true
			}
			return "", "", false
		case a.kind == segmentStatic && b.kind == segmentStatic:
			if a.literal != b.literal {
				return "", "", false
			}
			i++
			j++
		case a.kind == segmentStatic:
			if !matchesConstraint(a.literal, b.constraint) {
				return "", "", false
			}
			i++
			j++
		case b.kind == segmentStatic:
			if !matchesConstraint(b.literal, a.constraint) {
				return "", "", false
			}
			i++
			j++
		default: // both parameters
			if !constraintsOverlap(a.constraint, b.constraint) {
				return "", "", false
			}
			if ambiguous == "" {
				ambiguous = ConflictParamParam
				detail = fmt.Sprintf("parameters %q and %q can capture the same segment", a.name, b.name)
			}
			i++
			j++
		}
	}
}

func constraintsOverlap(left, right string) bool {
	if left == "" || right == "" || left == right {
		return true
	}
	// int and uuid are disjoint. Unknown constraints match every value because
	// matchesConstraint treats them as unconstrained.
	if (left == "int" && right == "uuid") || (left == "uuid" && right == "int") {
		return false
	}
	return true
}
