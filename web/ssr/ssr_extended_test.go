package ssr

import (
	"strings"
	"testing"
)

func TestHydrationStateCannotBreakOutOfScriptAndRenderPageEReportsJSONErrors(t *testing.T) {
	renderer := New("<unsafe>")
	renderer.Lang = "bn"
	output, err := renderer.RenderPageE(RenderText("<hello>"), map[string]interface{}{"payload": `</script><script>alert(1)</script>`, "html": "<b>&</b>", "line": "\u2028"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(output, `</script><script>alert(1)</script>`) {
		t.Fatalf("script injection in %s", output)
	}
	if !strings.Contains(output, `<title>&lt;unsafe&gt;</title>`) {
		t.Fatalf("title not escaped: %s", output)
	}
	if !strings.Contains(output, `<html lang="bn">`) {
		t.Fatal("lang")
	}
	if !strings.Contains(output, RenderText("<hello>")) {
		t.Fatal("RenderText")
	}
	if _, err := renderer.RenderPageE("", map[string]interface{}{"bad": func() {}}); err == nil {
		t.Fatal("unsupported hydration value did not fail")
	}
}
