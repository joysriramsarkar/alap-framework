package onuron

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type NilaxFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}
type nilaxManifest struct {
	Format string      `json:"format"`
	Files  []NilaxFile `json:"files"`
}

// PackageNilax creates a gzip-compressed tar .nilax bundle. An Ed25519
// signature covers the canonical MANIFEST bytes. MANIFEST contains SHA-256 for
// every bundled regular file; SIGNATURE is not self-signed. Source symlinks are
// rejected so packaging cannot escape sourceDir.
func PackageNilax(sourceDir, outputPath string, privateKey ed25519.PrivateKey) error {
	if len(privateKey) != ed25519.PrivateKeySize {
		return fmt.Errorf("nilax: invalid Ed25519 private key")
	}
	sourceRoot, err := filepath.Abs(sourceDir)
	if err != nil {
		return err
	}
	outputAbsolute, _ := filepath.Abs(outputPath)
	files, err := collectNilaxFiles(sourceRoot, outputAbsolute)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("nilax: no source files")
	}
	payloads := make(map[string][]byte)
	manifest := nilaxManifest{Format: "nilax-1", Files: files}
	for _, file := range files {
		data, err := os.ReadFile(filepath.Join(sourceRoot, filepath.FromSlash(file.Path)))
		if err != nil {
			return err
		}
		payloads[file.Path] = data
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return err
	}
	payloads["MANIFEST"] = append(manifestBytes, '\n')
	payloads["SIGNATURE"] = []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payloads["MANIFEST"])) + "\n")
	return writeNilaxArchive(outputPath, payloads)
}

func collectNilaxFiles(root, outputAbsolute string) ([]NilaxFile, error) {
	var files []NilaxFile
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		absolute, _ := filepath.Abs(path)
		if outputAbsolute != "" && absolute == outputAbsolute {
			return nil
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("nilax: symlink rejected: %s", path)
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("nilax: non-regular file rejected: %s", path)
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if relative == "MANIFEST" || relative == "SIGNATURE" {
			return fmt.Errorf("nilax: reserved file %s", relative)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(data)
		files = append(files, NilaxFile{Path: relative, SHA256: hex.EncodeToString(digest[:]), Size: info.Size()})
		return nil
	})
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files, err
}

func writeNilaxArchive(outputPath string, payloads map[string][]byte) error {
	if err := os.MkdirAll(filepath.Dir(outputPath), 0o755); err != nil {
		return err
	}
	output, err := os.Create(outputPath)
	if err != nil {
		return err
	}
	defer output.Close()
	gzipWriter := gzip.NewWriter(output)
	tarWriter := tar.NewWriter(gzipWriter)
	names := make([]string, 0, len(payloads))
	for name := range payloads {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		data := payloads[name]
		if err := tarWriter.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(data)), Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := tarWriter.Write(data); err != nil {
			return err
		}
	}
	if err := tarWriter.Close(); err != nil {
		return err
	}
	if err := gzipWriter.Close(); err != nil {
		return err
	}
	return output.Close()
}

// PackageGeneratedProject generates and packages a complete Onuron project.
func (a *Adapter) PackageGeneratedProject(outputDir, outputPath string, privateKey ed25519.PrivateKey, bytecode []byte) error {
	if err := a.GenerateProject(outputDir, bytecode); err != nil {
		return err
	}
	return PackageNilax(filepath.Join(outputDir, "onuron"), outputPath, privateKey)
}

func VerifyNilax(packagePath string, publicKey ed25519.PublicKey) error {
	if len(publicKey) != ed25519.PublicKeySize {
		return fmt.Errorf("nilax: invalid Ed25519 public key")
	}
	payloads, err := readNilaxArchive(packagePath)
	if err != nil {
		return err
	}
	manifestBytes := payloads["MANIFEST"]
	signatureEncoded := strings.TrimSpace(string(payloads["SIGNATURE"]))
	signature, err := base64.StdEncoding.DecodeString(signatureEncoded)
	if err != nil {
		return fmt.Errorf("nilax: invalid signature encoding: %w", err)
	}
	if !ed25519.Verify(publicKey, manifestBytes, signature) {
		return fmt.Errorf("nilax: signature verification failed")
	}
	var manifest nilaxManifest
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		return err
	}
	if manifest.Format != "nilax-1" {
		return fmt.Errorf("nilax: unsupported format %q", manifest.Format)
	}
	listed := make(map[string]NilaxFile)
	for _, file := range manifest.Files {
		listed[file.Path] = file
		data, ok := payloads[file.Path]
		if !ok {
			return fmt.Errorf("nilax: missing %s", file.Path)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != file.SHA256 {
			return fmt.Errorf("nilax: hash mismatch %s", file.Path)
		}
		if int64(len(data)) != file.Size {
			return fmt.Errorf("nilax: size mismatch %s", file.Path)
		}
	}
	for name := range payloads {
		if name == "MANIFEST" || name == "SIGNATURE" {
			continue
		}
		if _, ok := listed[name]; !ok {
			return fmt.Errorf("nilax: unlisted file %s", name)
		}
	}
	return nil
}

func readNilaxArchive(packagePath string) (map[string][]byte, error) {
	input, err := os.Open(packagePath)
	if err != nil {
		return nil, err
	}
	defer input.Close()
	gzipReader, err := gzip.NewReader(input)
	if err != nil {
		return nil, err
	}
	defer gzipReader.Close()
	tarReader := tar.NewReader(gzipReader)
	payloads := make(map[string][]byte)
	for {
		header, err := tarReader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if header.Typeflag != tar.TypeReg {
			return nil, fmt.Errorf("nilax: non-regular archive member %s", header.Name)
		}
		name := strings.TrimPrefix(filepath.ToSlash(header.Name), "./")
		if name == "" || strings.HasPrefix(name, "../") || filepath.IsAbs(name) {
			return nil, fmt.Errorf("nilax: unsafe member %s", header.Name)
		}
		if _, exists := payloads[name]; exists {
			return nil, fmt.Errorf("nilax: duplicate member %s", name)
		}
		data, err := io.ReadAll(tarReader)
		if err != nil {
			return nil, err
		}
		payloads[name] = data
	}
	return payloads, nil
}
