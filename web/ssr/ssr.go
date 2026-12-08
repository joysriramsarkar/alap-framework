package ssr

import (
	"encoding/json"
	"fmt"
	"html"
	"strings"
)

type Component interface{ RenderHTML() string }

type SSRRenderer struct {
	Title string
	Theme string
	Lang  string
	Head  string
	CSS   string
}

func New(title string) *SSRRenderer { return &SSRRenderer{Title: title, Theme: "dark", Lang: "en"} }

// RenderPage renders a complete document. content is trusted HTML produced by a
// component; use Escape or RenderText for untrusted text. Hydration state is
// embedded as inert JSON and cannot terminate its script element with </script>.
func (s *SSRRenderer) RenderPage(content string, state map[string]interface{}) string {
	rendered, _ := s.RenderPageE(content, state)
	return rendered
}

func (s *SSRRenderer) RenderPageE(content string, state map[string]interface{}) (string, error) {
	lang := s.Lang
	if lang == "" {
		lang = "en"
	}
	title := s.Title
	theme := s.Theme
	if theme == "" {
		theme = "dark"
	}
	var output strings.Builder
	output.WriteString("<!DOCTYPE html>\n<html lang=\"")
	output.WriteString(html.EscapeString(lang))
	output.WriteString("\">\n<head>\n")
	output.WriteString("  <meta charset=\"UTF-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n")
	output.WriteString("  <title>")
	output.WriteString(html.EscapeString(title))
	output.WriteString("</title>\n")
	if s.Head != "" {
		output.WriteString(s.Head)
		output.WriteByte('\n')
	}
	output.WriteString("  <style>\n")
	output.WriteString("    body { font-family: system-ui, sans-serif; background: #0a0a0f; color: #f8fafc; margin: 0; padding: 24px; }\n")
	output.WriteString("    .container { max-width: 900px; margin: 0 auto; }\n")
	if s.CSS != "" {
		output.WriteString(s.CSS)
		output.WriteByte('\n')
	}
	output.WriteString("  </style>\n</head>\n<body class=\"theme-")
	output.WriteString(html.EscapeString(theme))
	output.WriteString("\">\n")
	output.WriteString("  <div id=\"alap-root\" class=\"container\">\n")
	output.WriteString(content)
	output.WriteString("\n  </div>\n")
	if state != nil {
		stateJSON, err := json.Marshal(state)
		if err != nil {
			return "", fmt.Errorf("marshal SSR state: %w", err)
		}
		safeStateJSON := escapeScriptJSON(string(stateJSON))
		output.WriteString("\n  <script id=\"__NILANG_STATE__\" type=\"application/json\">")
		output.WriteString(safeStateJSON)
		output.WriteString("</script>\n")
		output.WriteString("  <script>window.__NILANG_INITIAL_STATE__ = JSON.parse(document.getElementById('__NILANG_STATE__').textContent);</script>\n")
	}
	output.WriteString("</body>\n</html>")
	return output.String(), nil
}

func escapeScriptJSON(value string) string {
	replacer := strings.NewReplacer("&", `\u0026`, "<", `\u003c`, ">", `\u003e`, "\u2028", `\u2028`, "\u2029", `\u2029`)
	// json.Marshal already escapes HTML; retain explicit protection for callers
	// evolving this helper and for JavaScript line separators.
	return replacer.Replace(value)
}

func Escape(value string) string     { return html.EscapeString(value) }
func RenderText(value string) string { return html.EscapeString(value) }
func RenderComponent(component Component) string {
	if component == nil {
		return ""
	}
	return component.RenderHTML()
}
