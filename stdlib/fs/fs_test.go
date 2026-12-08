package fs

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "deep", "file.txt")

	if err := WriteTextFile(path, "hello world"); err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	got, err := ReadTextFile(path)
	if err != nil {
		t.Fatalf("ReadTextFile: %v", err)
	}
	if got != "hello world" {
		t.Errorf("ReadTextFile = %q, want %q", got, "hello world")
	}
}

func TestWriteCreatesParentDirectories(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a", "b", "c", "file.txt")

	if err := WriteTextFile(path, "x"); err != nil {
		t.Fatalf("WriteTextFile: %v", err)
	}
	if !Exists(filepath.Join(dir, "a", "b", "c")) {
		t.Errorf("parent directories were not created")
	}
}

func TestWriteOverwrites(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")

	if err := WriteTextFile(path, "first"); err != nil {
		t.Fatalf("first write: %v", err)
	}
	if err := WriteTextFile(path, "second"); err != nil {
		t.Fatalf("second write: %v", err)
	}
	got, err := ReadTextFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != "second" {
		t.Errorf("content = %q, want %q", got, "second")
	}
}

func TestAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")

	if err := AppendTextFile(path, "a"); err != nil {
		t.Fatalf("append to missing file: %v", err)
	}
	if err := AppendTextFile(path, "b"); err != nil {
		t.Fatalf("second append: %v", err)
	}
	got, err := ReadTextFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != "ab" {
		t.Errorf("content = %q, want %q", got, "ab")
	}
}

func TestAppendMissingParentFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "file.txt")
	err := AppendTextFile(path, "x")
	if err == nil {
		t.Fatalf("AppendTextFile to missing parent succeeded, want error")
	}
	if !strings.Contains(err.Error(), "fs.appendTextFile") {
		t.Errorf("error = %v, want fs.appendTextFile context", err)
	}
}

func TestUnicodeAndEmptyContentRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cases := []string{"", "héllo — 世界 🚀", strings.Repeat("line\n", 1000)}
	for i, content := range cases {
		path := filepath.Join(dir, "file"+string(rune('a'+i))+".txt")
		if err := WriteTextFile(path, content); err != nil {
			t.Fatalf("write case %d: %v", i, err)
		}
		got, err := ReadTextFile(path)
		if err != nil {
			t.Fatalf("read case %d: %v", i, err)
		}
		if got != content {
			t.Errorf("case %d round trip mismatch", i)
		}
	}
}

func TestReadTextFileMissing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.txt")
	_, err := ReadTextFile(path)
	if err == nil {
		t.Fatalf("ReadTextFile on missing file succeeded, want error")
	}
	if !strings.Contains(err.Error(), "fs.readTextFile") {
		t.Errorf("error = %v, want fs.readTextFile context", err)
	}
}

func TestWriteTextFileErrorWhenParentIsFile(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("x"), 0644); err != nil {
		t.Fatalf("setup: %v", err)
	}
	err := WriteTextFile(filepath.Join(blocker, "child.txt"), "y")
	if err == nil {
		t.Fatalf("WriteTextFile under a file succeeded, want error")
	}
	if !strings.Contains(err.Error(), "fs.writeTextFile") {
		t.Errorf("error = %v, want fs.writeTextFile context", err)
	}
}

func TestExists(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := WriteTextFile(file, "x"); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if !Exists(file) {
		t.Errorf("Exists(%q) = false, want true", file)
	}
	if !Exists(dir) {
		t.Errorf("Exists(%q) = false for directory, want true", dir)
	}
	if Exists(filepath.Join(dir, "missing")) {
		t.Errorf("Exists reported missing path as present")
	}
}

func TestRemove(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := WriteTextFile(file, "x"); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := Remove(file); err != nil {
		t.Fatalf("Remove file: %v", err)
	}
	if Exists(file) {
		t.Errorf("file still exists after Remove")
	}

	if err := Remove(file); err == nil {
		t.Errorf("Remove on missing file succeeded, want error")
	}
}

func TestRemoveNonEmptyDirectoryFails(t *testing.T) {
	dir := t.TempDir()
	if err := WriteTextFile(filepath.Join(dir, "file.txt"), "x"); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if err := Remove(dir); err == nil {
		t.Errorf("Remove on non-empty directory succeeded, want error")
	}
}

func TestRemoveAll(t *testing.T) {
	dir := t.TempDir()
	tree := filepath.Join(dir, "tree")
	if err := WriteTextFile(filepath.Join(tree, "a", "b.txt"), "x"); err != nil {
		t.Fatalf("setup: %v", err)
	}

	if err := RemoveAll(tree); err != nil {
		t.Fatalf("RemoveAll: %v", err)
	}
	if Exists(tree) {
		t.Errorf("tree still exists after RemoveAll")
	}
}

func TestMkdir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x", "y", "z")
	if err := Mkdir(path); err != nil {
		t.Fatalf("Mkdir: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if !info.IsDir() {
		t.Errorf("Mkdir did not create a directory")
	}
	if err := Mkdir(path); err != nil {
		t.Errorf("Mkdir on existing directory: %v", err)
	}
}

func TestReadDir(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"b.txt", "a.txt", "c.txt"} {
		if err := WriteTextFile(filepath.Join(dir, name), name); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}
	if err := Mkdir(filepath.Join(dir, "sub")); err != nil {
		t.Fatalf("setup dir: %v", err)
	}

	names, err := ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	want := []string{"a.txt", "b.txt", "c.txt", "sub"}
	sort.Strings(names)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("ReadDir = %v, want %v", names, want)
	}
}

func TestReadDirMissing(t *testing.T) {
	_, err := ReadDir(filepath.Join(t.TempDir(), "missing"))
	if err == nil {
		t.Fatalf("ReadDir on missing directory succeeded, want error")
	}
	if !strings.Contains(err.Error(), "fs.readDir") {
		t.Errorf("error = %v, want fs.readDir context", err)
	}
}

func TestReadDirOnFileFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file.txt")
	if err := WriteTextFile(path, "x"); err != nil {
		t.Fatalf("setup: %v", err)
	}
	if _, err := ReadDir(path); err == nil {
		t.Errorf("ReadDir on a file succeeded, want error")
	}
}
