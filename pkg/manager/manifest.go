package manager

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// AddDependency validates name and constraint, then inserts or updates the
// dependency in the manifest's top-level dependencies block. It never rewrites
// unrelated manifest sections and writes the manifest atomically.
func (m *Manager) AddDependency(name, constraint string) error {
	if err := ValidatePackageName(name); err != nil {
		return err
	}
	constraint = strings.TrimSpace(constraint)
	if constraint == "" {
		constraint = "^0.1.0"
	}
	if strings.ContainsAny(constraint, "\r\n\x00") {
		return fmt.Errorf("invalid constraint %q: line breaks and NUL are not allowed", constraint)
	}
	if _, err := ParseConstraint(constraint); err != nil {
		return err
	}
	return m.editManifest(name, constraint, false)
}

// RemoveDependency validates name and removes its entry from the manifest's
// top-level dependencies block. It fails if the dependency is not present.
func (m *Manager) RemoveDependency(name string) error {
	if err := ValidatePackageName(name); err != nil {
		return err
	}
	return m.editManifest(name, "", true)
}

func (m *Manager) editManifest(name, constraint string, remove bool) error {
	manifestPath := m.ManifestPath()
	content, err := os.ReadFile(manifestPath)
	if err != nil {
		if !os.IsNotExist(err) || remove {
			return err
		}
		content = []byte("name: my-app\nversion: 0.1.0\ndependencies:\n")
	}

	lines := strings.Split(string(content), "\n")
	header, blockEnd, depIndent, err := locateDependencyBlock(lines)
	if err != nil {
		return fmt.Errorf("parse manifest %s: %w", manifestPath, err)
	}
	if header >= 0 {
		normalized, normalizeErr := normalizeDependencyHeader(lines[header])
		if normalizeErr != nil {
			return fmt.Errorf("parse manifest %s: %w", manifestPath, normalizeErr)
		}
		lines[header] = normalized
	}

	var updated []string
	if header < 0 {
		if remove {
			return fmt.Errorf("dependency %q not found in %s", name, manifestPath)
		}
		updated = append(updated, lines...)
		if len(updated) > 0 && strings.TrimSpace(updated[len(updated)-1]) != "" {
			updated = append(updated, "")
		}
		updated = append(updated, "dependencies:", formatDependencyLine("  ", name, constraint))
	} else {
		matches := make([]bool, len(lines))
		found := false
		for i := header + 1; i < blockEnd; i++ {
			line := lines[i]
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || isManifestComment(trimmed) {
				continue
			}
			if leadingSpaces(line) != depIndent {
				continue
			}
			key, _, ok := splitManifestField(trimmed)
			if !ok {
				continue
			}
			entryName := parseManifestScalar(key)
			if entryName != name {
				continue
			}
			matches[i] = true
			found = true
		}

		if remove && !found {
			return fmt.Errorf("dependency %q not found in %s", name, manifestPath)
		}

		insertAt := -1
		if !remove {
			for i := header + 1; i < blockEnd; i++ {
				if matches[i] {
					insertAt = i
					break
				}
			}
			if insertAt < 0 {
				insertAt = header + 1
			}
		}

		updated = make([]string, 0, len(lines)+1)
		for i, line := range lines {
			if !remove && i == insertAt {
				updated = append(updated, formatDependencyLine(strings.Repeat(" ", depIndent), name, constraint))
			}
			if matches[i] {
				continue
			}
			updated = append(updated, line)
		}
		if !remove && insertAt == len(lines) {
			updated = append(updated, formatDependencyLine(strings.Repeat(" ", depIndent), name, constraint))
		}
	}

	newContent := strings.Join(updated, "\n")
	deps := parseDependencies(newContent)
	if remove {
		if _, exists := deps[name]; exists {
			return fmt.Errorf("internal error: dependency %q is still present after removal", name)
		}
	} else if got, exists := deps[name]; !exists || got != constraint {
		return fmt.Errorf("internal error: manifest update did not record %s@%s", name, constraint)
	}

	if err := writeFileAtomic(manifestPath, []byte(newContent), 0o644); err != nil {
		return fmt.Errorf("write manifest %s: %w", manifestPath, err)
	}
	return nil
}

// locateDependencyBlock finds the top-level "dependencies:" line and the range
// of indented lines that belong to it.
func locateDependencyBlock(lines []string) (header, blockEnd, depIndent int, err error) {
	header = -1
	depIndent = 2
	for i, line := range lines {
		if strings.HasPrefix(line, "\t") {
			return 0, 0, 0, fmt.Errorf("line %d: tabs are not allowed for indentation", i+1)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isManifestComment(trimmed) {
			continue
		}
		if leadingSpaces(line) != 0 {
			continue
		}
		key, _, ok := splitManifestField(trimmed)
		if !ok || parseManifestScalar(key) != "dependencies" {
			continue
		}
		header = i
		break
	}
	if header < 0 {
		return -1, -1, depIndent, nil
	}

	blockEnd = len(lines)
	for i := header + 1; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(line, "\t") {
			return 0, 0, 0, fmt.Errorf("line %d: tabs are not allowed for indentation", i+1)
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || isManifestComment(trimmed) {
			continue
		}
		indent := leadingSpaces(line)
		if indent == 0 {
			blockEnd = i
			break
		}
		if depIndent == 2 && indent > 0 {
			depIndent = indent
		}
	}
	return header, blockEnd, depIndent, nil
}

func formatDependencyLine(indent, name, constraint string) string {
	return indent + formatManifestKey(name) + ": " + strconv.Quote(constraint)
}

func formatManifestKey(name string) string {
	if strings.HasPrefix(name, "@") || strings.Contains(name, "/") {
		return strconv.Quote(name)
	}
	return name
}

func splitManifestField(line string) (key, value string, ok bool) {
	idx := strings.IndexByte(line, ':')
	if idx < 0 {
		return "", "", false
	}
	key = strings.TrimSpace(line[:idx])
	if key == "" {
		return "", "", false
	}
	return key, line[idx+1:], true
}

func parseManifestScalar(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		if unquoted, err := strconv.Unquote(value); err == nil {
			return unquoted
		}
		return value[1 : len(value)-1]
	}
	if len(value) >= 2 && value[0] == '\'' && value[len(value)-1] == '\'' {
		return strings.ReplaceAll(value[1:len(value)-1], "''", "'")
	}
	return value
}

// normalizeDependencyHeader rewrites "dependencies: {}" to "dependencies:" so
// a newly inserted entry is valid YAML rather than a value plus an indented
// block. Inline comments are preserved.
func normalizeDependencyHeader(line string) (string, error) {
	_, value, ok := splitManifestField(strings.TrimSpace(line))
	if !ok {
		return line, fmt.Errorf("expected a dependencies key")
	}
	stripped := stripManifestInlineComment(value)
	switch stripped {
	case "":
		return line, nil
	case "{}":
		if idx := strings.Index(line, "{}"); idx >= 0 {
			return strings.TrimRight(line[:idx]+line[idx+2:], " \t"), nil
		}
		return strings.TrimRight(line, " \t"), nil
	default:
		return "", fmt.Errorf("unsupported inline dependencies value %q", stripped)
	}
}

func stripManifestInlineComment(value string) string {
	if idx := strings.IndexByte(value, '#'); idx >= 0 {
		value = value[:idx]
	}
	return strings.TrimSpace(value)
}

func leadingSpaces(line string) int {
	n := 0
	for n < len(line) && line[n] == ' ' {
		n++
	}
	return n
}

func isManifestComment(trimmed string) bool {
	return strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//")
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".alap-manifest-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	published := false
	defer func() {
		if !published {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	published = true
	return nil
}
