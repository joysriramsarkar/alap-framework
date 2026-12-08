package onuron

import (
	"bufio"
	"bytes"
	"fmt"
	"os"
	"strings"
)

// ParseManifestPermissions extracts the comma-separated permission list from
// the [NilAx] section of a generated Onuron .alapmanifest:
//
//	[NilAx]
//	Permissions = storage.read, notifications, sensors, network
//
// Parsing a manifest does not grant anything. The returned capabilities must
// still be approved by a trusted host call or a CapabilityProvider before they
// become usable (see ApplyManifestPermissions).
//
// The parser is tolerant of CRLF line endings, comments, repeated entries, and
// case differences in the section and key names. Invalid capability names are
// rejected so a malformed manifest cannot smuggle unexpected values through.
func ParseManifestPermissions(manifest []byte) ([]string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(manifest))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	inNilAx := false
	seen := make(map[string]bool)
	permissions := make([]string, 0)
	lineNumber := 0

	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		if strings.HasPrefix(line, "[") {
			end := strings.IndexByte(line, ']')
			if end < 0 {
				return nil, fmt.Errorf("onuron: malformed manifest section header at line %d", lineNumber)
			}
			section := strings.TrimSpace(line[1:end])
			inNilAx = strings.EqualFold(section, "NilAx")
			continue
		}

		if !inNilAx {
			continue
		}

		key, value, ok := splitManifestKeyValue(line)
		if !ok || !strings.EqualFold(key, "Permissions") {
			continue
		}

		value = strings.TrimSpace(stripManifestComment(value))
		if value == "" {
			continue
		}
		for _, raw := range strings.Split(value, ",") {
			name := strings.TrimSpace(strings.Trim(strings.TrimSpace(raw), `"'`))
			if name == "" {
				continue
			}
			if !validCapabilityName(name) {
				return nil, fmt.Errorf("onuron: invalid permission %q at line %d", name, lineNumber)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			permissions = append(permissions, name)
		}
	}

	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("onuron: reading manifest: %w", err)
	}
	return permissions, nil
}

// ParseManifestPermissionsFile reads path and extracts its [NilAx] permissions.
func ParseManifestPermissionsFile(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("onuron: reading manifest %q: %w", path, err)
	}
	return ParseManifestPermissions(data)
}

// ApplyManifestPermissions parses the [NilAx] permissions from manifest and
// asks the configured CapabilityProvider to approve each one. Parsing alone
// never grants a capability, and an absent provider fails closed: the call
// returns a *PermissionError and grants nothing.
func (a *Adapter) ApplyManifestPermissions(manifest []byte) error {
	permissions, err := ParseManifestPermissions(manifest)
	if err != nil {
		return err
	}
	return a.RequestCapabilities(permissions...)
}

// ApplyManifestPermissionsFile is the file-based variant of
// ApplyManifestPermissions.
func (a *Adapter) ApplyManifestPermissionsFile(path string) error {
	permissions, err := ParseManifestPermissionsFile(path)
	if err != nil {
		return err
	}
	return a.RequestCapabilities(permissions...)
}

func splitManifestKeyValue(line string) (key, value string, ok bool) {
	index := strings.IndexAny(line, "=:")
	if index < 0 {
		return "", "", false
	}
	return strings.TrimSpace(line[:index]), strings.TrimSpace(line[index+1:]), true
}

func stripManifestComment(value string) string {
	if index := strings.IndexAny(value, "#;"); index >= 0 {
		return value[:index]
	}
	return value
}

func validCapabilityName(name string) bool {
	if name == "" {
		return false
	}
	for index, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
			continue
		case index > 0 && (r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' || r == ':' || r == '/'):
			continue
		default:
			return false
		}
	}
	return true
}
