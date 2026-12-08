package router

import (
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type HandlerFunc func(ctx *Context) (interface{}, error)
type Middleware func(next HandlerFunc) HandlerFunc

type Context struct {
	Method      string
	Path        string
	Params      map[string]string
	Query       map[string]string
	Headers     map[string]string
	Cookies     map[string]string
	Body        interface{}
	Store       map[string]interface{}
	StatusCode  int
	IsAborted   bool
	AbortReason string
	TraceID     string
	UserID      string

	// Request details populated by web/server. They remain optional for router-
	// only use and for NilLang-compatible in-memory dispatch.
	RawBody        []byte
	ContentType    string
	QueryValues    map[string][]string
	Form           map[string][]string
	Files          map[string][]*multipart.FileHeader
	RemoteAddr     string
	Host           string
	Scheme         string
	Request        *http.Request
	ResponseWriter http.ResponseWriter

	ResponseHeaders map[string]string
	ResponseCookies []*http.Cookie
}

func NewContext(method, path string) *Context {
	return &Context{
		Method:          strings.ToUpper(method),
		Path:            path,
		Params:          make(map[string]string),
		Query:           make(map[string]string),
		Headers:         make(map[string]string),
		Cookies:         make(map[string]string),
		Store:           make(map[string]interface{}),
		StatusCode:      200,
		QueryValues:     make(map[string][]string),
		Form:            make(map[string][]string),
		Files:           make(map[string][]*multipart.FileHeader),
		ResponseHeaders: make(map[string]string),
		ResponseCookies: make([]*http.Cookie, 0),
	}
}

func (c *Context) Param(key string) string {
	return c.Params[key]
}

func (c *Context) ParamInt(key string) (int, error) {
	val, ok := c.Params[key]
	if !ok {
		return 0, fmt.Errorf("param %s not found", key)
	}
	return strconv.Atoi(val)
}

// Header returns an incoming header. HTTP header names are case-insensitive.
func (c *Context) Header(key string) string {
	if value, ok := c.Headers[key]; ok {
		return value
	}
	canonical := http.CanonicalHeaderKey(key)
	if value, ok := c.Headers[canonical]; ok {
		return value
	}
	for name, value := range c.Headers {
		if strings.EqualFold(name, key) {
			return value
		}
	}
	return ""
}

func (c *Context) QueryAll(key string) []string {
	if values, ok := c.QueryValues[key]; ok {
		return append([]string(nil), values...)
	}
	if value, ok := c.Query[key]; ok {
		return []string{value}
	}
	return nil
}

func (c *Context) QueryInt(key string, fallback ...int) int {
	value, err := strconv.Atoi(c.Query[key])
	if err != nil {
		if len(fallback) > 0 {
			return fallback[0]
		}
		return 0
	}
	return value
}

func (c *Context) QueryBool(key string, fallback ...bool) bool {
	value, err := strconv.ParseBool(c.Query[key])
	if err != nil {
		if len(fallback) > 0 {
			return fallback[0]
		}
		return false
	}
	return value
}

func (c *Context) FormValue(key string) string {
	if values := c.Form[key]; len(values) > 0 {
		return values[0]
	}
	return ""
}

func (c *Context) FormValues(key string) []string { return append([]string(nil), c.Form[key]...) }

func (c *Context) Cookie(name string) (string, bool) { value, ok := c.Cookies[name]; return value, ok }
func (c *Context) CookieOrDefault(name, fallback string) string {
	if value, ok := c.Cookies[name]; ok {
		return value
	}
	return fallback
}

func (c *Context) SetHeader(key, value string) {
	if c.ResponseHeaders == nil {
		c.ResponseHeaders = make(map[string]string)
	}
	c.ResponseHeaders[key] = value
}

func (c *Context) AddVary(fields ...string) {
	if c.ResponseHeaders == nil {
		c.ResponseHeaders = make(map[string]string)
	}
	existing := c.ResponseHeaders["Vary"]
	seen := make(map[string]bool)
	var values []string
	for _, value := range strings.Split(existing, ",") {
		value = strings.TrimSpace(value)
		if value != "" {
			values = append(values, value)
			seen[strings.ToLower(value)] = true
		}
	}
	for _, field := range fields {
		if field != "" && !seen[strings.ToLower(field)] {
			values = append(values, field)
			seen[strings.ToLower(field)] = true
		}
	}
	c.ResponseHeaders["Vary"] = strings.Join(values, ", ")
}

func (c *Context) SetCookie(cookie *http.Cookie) {
	if cookie != nil {
		c.ResponseCookies = append(c.ResponseCookies, cookie)
	}
}
func (c *Context) SetSimpleCookie(name, value string) {
	c.SetCookie(&http.Cookie{Name: name, Value: value, Path: "/"})
}
func (c *Context) ClearCookie(name string, paths ...string) {
	path := "/"
	if len(paths) > 0 {
		path = paths[0]
	}
	c.SetCookie(&http.Cookie{Name: name, Value: "", Path: path, MaxAge: -1})
}
func (c *Context) SetStatus(status int) { c.StatusCode = status }
func (c *Context) Abort(status int, reason string) {
	c.IsAborted = true
	c.StatusCode = status
	c.AbortReason = reason
}
func (c *Context) AbortWithStatus(status int, reason string) { c.Abort(status, reason) }

func (c *Context) BindJSON(target interface{}) error {
	if len(c.RawBody) == 0 {
		return fmt.Errorf("empty request body")
	}
	if err := json.Unmarshal(c.RawBody, target); err != nil {
		return BadRequest("invalid JSON body: " + err.Error())
	}
	return nil
}

func (c *Context) BindForm(target interface{}) error {
	// Form binding uses JSON-style keys for scalar fields when encoding/json can
	// accept them; richer binding belongs in the canonical NilLang forms layer.
	values := make(map[string]interface{}, len(c.Form))
	for key, items := range c.Form {
		if len(items) == 1 {
			values[key] = items[0]
		} else {
			list := make([]string, len(items))
			copy(list, items)
			values[key] = list
		}
	}
	b, err := json.Marshal(values)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, target); err != nil {
		return BadRequest("invalid form body: " + err.Error())
	}
	return nil
}

func (c *Context) Bind(target interface{}) error {
	if strings.Contains(strings.ToLower(c.ContentType), "json") {
		return c.BindJSON(target)
	}
	return c.BindForm(target)
}

func (c *Context) Clone() *Context {
	if c == nil {
		return nil
	}
	copy := *c
	return &copy
}

func (c *Context) RawQuery() string {
	if c.Request == nil || c.Request.URL == nil {
		return ""
	}
	return c.Request.URL.RawQuery
}
func (c *Context) QueryEscape(value string) string { return url.QueryEscape(value) }
func (c *Context) PathEscape(value string) string  { return url.PathEscape(value) }

type RouteInfo struct {
	Method  string
	Pattern string
}

type Route struct {
	Method      string
	Pattern     string
	Handler     HandlerFunc
	Middlewares []Middleware
}

type radixNode struct {
	part        string
	children    []*radixNode
	isParam     bool
	paramName   string
	constraint  string
	isWildcard  bool
	handlers    map[string]HandlerFunc
	middlewares map[string][]Middleware
	pattern     string
}

func newRadixNode(part string) *radixNode {
	return &radixNode{
		part:        part,
		children:    make([]*radixNode, 0),
		handlers:    make(map[string]HandlerFunc),
		middlewares: make(map[string][]Middleware),
	}
}

var uuidRegex = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type Router struct {
	root        *radixNode
	routes      []RouteInfo
	middlewares []Middleware
	mu          sync.RWMutex
}

func New() *Router {
	return &Router{
		root:        newRadixNode("/"),
		routes:      make([]RouteInfo, 0),
		middlewares: make([]Middleware, 0),
	}
}

func (r *Router) Use(mw Middleware) *Router {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.middlewares = append(r.middlewares, mw)
	return r
}

func (r *Router) Group(prefix string, mw ...Middleware) *RouteGroup {
	return &RouteGroup{
		router:      r,
		prefix:      strings.TrimRight(prefix, "/"),
		middlewares: mw,
	}
}

func (r *Router) AddRoute(method, pattern string, handler HandlerFunc, middlewares ...Middleware) {
	r.mu.Lock()
	defer r.mu.Unlock()

	method = strings.ToUpper(method)
	cleanPattern := normalizePath(pattern)
	parts := split(cleanPattern)

	combined := make([]Middleware, 0, len(r.middlewares)+len(middlewares))
	combined = append(combined, r.middlewares...)
	combined = append(combined, middlewares...)

	curr := r.root
	for _, part := range parts {
		var child *radixNode
		isWildcard := strings.HasPrefix(part, "*")
		isParam := false
		paramName := ""
		constraint := ""

		if !isWildcard {
			if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
				isParam = true
				raw := part[1 : len(part)-1]
				if idx := strings.Index(raw, ":"); idx != -1 {
					paramName = raw[:idx]
					constraint = raw[idx+1:]
				} else {
					paramName = raw
				}
			} else if strings.HasPrefix(part, ":") {
				isParam = true
				paramName = part[1:]
			}
		} else {
			paramName = strings.TrimPrefix(part, "*")
		}

		for _, c := range curr.children {
			if c.isWildcard == isWildcard && c.isParam == isParam && (!isParam || c.paramName == paramName) && c.part == part {
				child = c
				break
			}
		}

		if child == nil {
			child = newRadixNode(part)
			child.isParam = isParam
			child.paramName = paramName
			child.constraint = constraint
			child.isWildcard = isWildcard
			curr.children = append(curr.children, child)
		}
		curr = child
	}

	curr.handlers[method] = handler
	curr.middlewares[method] = combined
	curr.pattern = cleanPattern

	r.routes = append(r.routes, RouteInfo{Method: method, Pattern: cleanPattern})
}

func (r *Router) GET(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("GET", pattern, handler, mw...)
}

func (r *Router) POST(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("POST", pattern, handler, mw...)
}

func (r *Router) PUT(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("PUT", pattern, handler, mw...)
}

func (r *Router) PATCH(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("PATCH", pattern, handler, mw...)
}

func (r *Router) DELETE(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("DELETE", pattern, handler, mw...)
}

func (r *Router) OPTIONS(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("OPTIONS", pattern, handler, mw...)
}

func (r *Router) HEAD(pattern string, handler HandlerFunc, mw ...Middleware) {
	r.AddRoute("HEAD", pattern, handler, mw...)
}

// Any registers a handler for GET POST PUT PATCH DELETE OPTIONS HEAD and
// NilLang-compatible wildcard dispatch. The explicit "*" method also matches
// every method.
func (r *Router) Any(pattern string, handler HandlerFunc, mw ...Middleware) {
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "HEAD"} {
		r.AddRoute(method, pattern, handler, mw...)
	}
}

func (r *Router) Match(method, path string) (*Route, map[string]string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	method = strings.ToUpper(method)
	parts := split(path)
	params := make(map[string]string)

	node := matchRoute(r.root, parts, 0, params, method)
	if node == nil {
		return nil, nil, false
	}

	if method == "OPTIONS" {
		if key, ok := handlerKey(node, method); ok && key != "" {
			return routeFor(node, method, key, params), params, true
		}
		// Automatic OPTIONS preflight/discovery on an existing path. Use only
		// router-level middleware; route-specific auth must not accidentally
		// protect preflight, and Go map iteration must not choose a random chain.
		middlewares := append([]Middleware(nil), r.middlewares...)
		return &Route{
			Method:      method,
			Pattern:     node.pattern,
			Handler:     func(c *Context) (interface{}, error) { return map[string]string{"status": "ok"}, nil },
			Middlewares: middlewares,
		}, params, true
	}

	key, _ := handlerKey(node, method)
	return routeFor(node, method, key, params), params, true
}

func routeFor(node *radixNode, method, key string, params map[string]string) *Route {
	return &Route{Method: method, Pattern: node.pattern, Handler: node.handlers[key], Middlewares: node.middlewares[key]}
}

func handlerKey(node *radixNode, method string) (string, bool) {
	if _, ok := node.handlers[method]; ok {
		return method, true
	}
	if _, ok := node.handlers["*"]; ok {
		return "*", true
	}
	if method == "HEAD" {
		if _, ok := node.handlers["GET"]; ok {
			return "GET", true
		}
	}
	if method == "OPTIONS" {
		if len(node.handlers) > 0 {
			return "", true
		}
	}
	return "", false
}

// matchRoute tries branches in a fixed, deterministic priority order: static
// segments, parameter segments (in registration order), then wildcard segments.
//
// Parameters are written into params as candidate branches are explored. A
// failed branch must fully undo its writes: simply deleting a name can erase a
// same-named parameter captured by an ancestor, which would make a later
// successful sibling observe incomplete params. Save/restore avoids that leak.
func matchRoute(node *radixNode, parts []string, index int, params map[string]string, method string) *radixNode {
	if index == len(parts) {
		if _, ok := handlerKey(node, method); ok {
			return node
		}
		return nil
	}

	part := parts[index]

	for _, child := range node.children {
		if !child.isParam && !child.isWildcard && child.part == part {
			if res := matchRoute(child, parts, index+1, params, method); res != nil {
				return res
			}
		}
	}

	for _, child := range node.children {
		if child.isParam && matchesConstraint(part, child.constraint) {
			previous, hadPrevious := params[child.paramName]
			params[child.paramName] = part
			if res := matchRoute(child, parts, index+1, params, method); res != nil {
				return res
			}
			if hadPrevious {
				params[child.paramName] = previous
			} else {
				delete(params, child.paramName)
			}
		}
	}

	for _, child := range node.children {
		if child.isWildcard {
			name := child.paramName
			if name == "" {
				name = "filepath"
			}
			previous, hadPrevious := params[name]
			params[name] = strings.Join(parts[index:], "/")
			if _, ok := handlerKey(child, method); ok {
				return child
			}
			if hadPrevious {
				params[name] = previous
			} else {
				delete(params, name)
			}
		}
	}

	return nil
}

// PathExists reports whether any method is registered for a matching path. It
// is used to distinguish 405 Method Not Allowed from 404 Not Found.
func (r *Router) PathExists(path string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	parts := split("/" + strings.Trim(path, "/"))
	return matchAnyMethod(r.root, parts, 0)
}

func matchAnyMethod(node *radixNode, parts []string, index int) bool {
	return matchAnyMethodNode(node, parts, index) != nil
}

func matchAnyMethodNode(node *radixNode, parts []string, index int) *radixNode {
	if index == len(parts) {
		if len(node.handlers) > 0 {
			return node
		}
		return nil
	}
	if index > len(parts) {
		return nil
	}
	part := parts[index]
	for _, child := range node.children {
		if !child.isParam && !child.isWildcard && child.part == part {
			if res := matchAnyMethodNode(child, parts, index+1); res != nil {
				return res
			}
		}
	}
	for _, child := range node.children {
		if child.isParam && matchesConstraint(part, child.constraint) {
			if res := matchAnyMethodNode(child, parts, index+1); res != nil {
				return res
			}
		}
	}
	for _, child := range node.children {
		if child.isWildcard && len(child.handlers) > 0 {
			return child
		}
	}
	return nil
}

// AllowedMethods returns sorted registered methods for a matching path.
func (r *Router) AllowedMethods(path string) []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	parts := split("/" + strings.Trim(path, "/"))
	node := matchAnyMethodNode(r.root, parts, 0)
	if node == nil {
		return nil
	}
	seen := make(map[string]bool)
	var methods []string
	for method := range node.handlers {
		if method == "*" {
			return []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH", "POST", "PUT"}
		}
		methods = append(methods, method)
		seen[method] = true
	}
	if seen["GET"] && !seen["HEAD"] {
		methods = append(methods, "HEAD")
	}
	if len(methods) > 0 && !seen["OPTIONS"] {
		methods = append(methods, "OPTIONS")
	}
	sort.Strings(methods)
	return methods
}

func matchesConstraint(val, constraint string) bool {
	if constraint == "" {
		return true
	}
	switch constraint {
	case "int":
		_, err := strconv.Atoi(val)
		return err == nil
	case "uuid":
		return uuidRegex.MatchString(val)
	default:
		return true
	}
}

func (r *Router) Dispatch(ctx *Context) (interface{}, error) {
	if ctx == nil {
		return nil, BadRequest("nil request context")
	}
	ctx.Method = strings.ToUpper(ctx.Method)
	if ctx.Params == nil {
		ctx.Params = make(map[string]string)
	}
	if ctx.Query == nil {
		ctx.Query = make(map[string]string)
	}
	if ctx.QueryValues == nil {
		ctx.QueryValues = make(map[string][]string)
	}
	if ctx.Headers == nil {
		ctx.Headers = make(map[string]string)
	}
	if ctx.Cookies == nil {
		ctx.Cookies = make(map[string]string)
	}
	if ctx.Store == nil {
		ctx.Store = make(map[string]interface{})
	}
	if ctx.ResponseHeaders == nil {
		ctx.ResponseHeaders = make(map[string]string)
	}
	if ctx.StatusCode == 0 {
		ctx.StatusCode = http.StatusOK
	}

	route, params, ok := r.Match(ctx.Method, ctx.Path)
	if !ok {
		if r.PathExists(ctx.Path) {
			return nil, methodNotAllowedError(ctx.Method, ctx.Path)
		}
		return nil, notFoundError(ctx.Method, ctx.Path)
	}

	ctx.Params = params

	h := route.Handler
	for i := len(route.Middlewares) - 1; i >= 0; i-- {
		if route.Middlewares[i] != nil {
			h = route.Middlewares[i](h)
		}
	}

	return h(ctx)
}

func (r *Router) Routes() []RouteInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	res := make([]RouteInfo, len(r.routes))
	copy(res, r.routes)
	return res
}

// normalizePath produces the canonical form used for both registration and
// matching:
//
//   - a leading slash is always present;
//   - a trailing slash is ignored;
//   - empty segments from duplicate slashes are collapsed.
//
// It intentionally does not percent-decode or resolve "." / ".." segments.
// net/http supplies a decoded URL.Path, and routing treats a literal ".." as an
// ordinary segment; path traversal policy belongs to the static-file layer,
// not to route matching.
func normalizePath(path string) string {
	trimmed := strings.Trim(path, "/")
	if trimmed == "" {
		return "/"
	}
	segments := strings.Split(trimmed, "/")
	normalized := make([]string, 0, len(segments))
	for _, segment := range segments {
		if segment != "" {
			normalized = append(normalized, segment)
		}
	}
	if len(normalized) == 0 {
		return "/"
	}
	return "/" + strings.Join(normalized, "/")
}

func split(path string) []string {
	normalized := normalizePath(path)
	if normalized == "/" {
		return []string{}
	}
	return strings.Split(normalized[1:], "/")
}

type RouteGroup struct {
	router      *Router
	prefix      string
	middlewares []Middleware
}

func (rg *RouteGroup) Group(prefix string, mw ...Middleware) *RouteGroup {
	combined := append([]Middleware{}, rg.middlewares...)
	combined = append(combined, mw...)
	return &RouteGroup{
		router:      rg.router,
		prefix:      rg.prefix + "/" + strings.Trim(prefix, "/"),
		middlewares: combined,
	}
}

func (rg *RouteGroup) GET(path string, h HandlerFunc, mw ...Middleware) {
	combined := append([]Middleware{}, rg.middlewares...)
	combined = append(combined, mw...)
	rg.router.AddRoute("GET", rg.prefix+"/"+strings.TrimPrefix(path, "/"), h, combined...)
}

func (rg *RouteGroup) POST(path string, h HandlerFunc, mw ...Middleware) {
	combined := append([]Middleware{}, rg.middlewares...)
	combined = append(combined, mw...)
	rg.router.AddRoute("POST", rg.prefix+"/"+strings.TrimPrefix(path, "/"), h, combined...)
}

func (rg *RouteGroup) PUT(path string, h HandlerFunc, mw ...Middleware) {
	rg.AddRoute("PUT", path, h, mw...)
}
func (rg *RouteGroup) PATCH(path string, h HandlerFunc, mw ...Middleware) {
	rg.AddRoute("PATCH", path, h, mw...)
}
func (rg *RouteGroup) DELETE(path string, h HandlerFunc, mw ...Middleware) {
	rg.AddRoute("DELETE", path, h, mw...)
}
func (rg *RouteGroup) OPTIONS(path string, h HandlerFunc, mw ...Middleware) {
	rg.AddRoute("OPTIONS", path, h, mw...)
}
func (rg *RouteGroup) HEAD(path string, h HandlerFunc, mw ...Middleware) {
	rg.AddRoute("HEAD", path, h, mw...)
}

func (rg *RouteGroup) AddRoute(method, path string, h HandlerFunc, mw ...Middleware) {
	combined := append([]Middleware{}, rg.middlewares...)
	combined = append(combined, mw...)
	rg.router.AddRoute(method, rg.prefix+"/"+strings.TrimPrefix(path, "/"), h, combined...)
}
