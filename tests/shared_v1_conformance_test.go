package tests

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	alapcanonical "github.com/joysriramsarkar/alap-framework/compiler/canonical"
)

// This byte-identical fixture is also tested by NilLang and OnuronOS Rust.
//
//go:embed testdata/shared-v1.json
var sharedV1JSON []byte

const sharedV1SHA256 = "d666fa8f42751fb933815bf0dd7e65ec2e570d0b6b9b9126194503a9d3d5252a"

type sharedV1Suite struct {
	Version int `json:"version"`
	Cases   []struct {
		Name       string `json:"name"`
		Expression string `json:"expression"`
		Expected   string `json:"expected"`
	} `json:"cases"`
}

func TestSharedV1CanonicalConformance(t *testing.T) {
	if got := fmt.Sprintf("%x", sha256.Sum256(sharedV1JSON)); got != sharedV1SHA256 {
		t.Fatalf("shared-v1 fixture drifted: sha256=%s want=%s", got, sharedV1SHA256)
	}
	var suite sharedV1Suite
	if err := json.Unmarshal(sharedV1JSON, &suite); err != nil {
		t.Fatal(err)
	}
	if suite.Version != 1 || len(suite.Cases) == 0 {
		t.Fatalf("invalid shared-v1 suite: version=%d cases=%d", suite.Version, len(suite.Cases))
	}
	for _, tc := range suite.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			out, err := alapcanonical.RunCapturingStdout(
				fmt.Sprintf("println(%s);", tc.Expression),
				alapcanonical.Options{Filename: "shared-v1.nil", Capabilities: []string{"stdout"}},
			)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.TrimRight(out, "\r\n"); got != tc.Expected {
				t.Fatalf("canonical Alap got %q, want %q", got, tc.Expected)
			}
		})
	}
}
