// Command nilpmd serves a self-hostable NilPM-compatible registry slice.
//
// It serves discovery at /.well-known/nilpm.json, a canonical index at
// /index.json (optionally signed), artifacts under /artifacts/, and an optional
// authenticated publish endpoint at /api/v1/publish. It never executes package
// code. By default it binds to loopback; expose it more widely only with TLS
// and a publish token.
package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"runtime"
	"strings"
	"time"

	nilpmserver "github.com/joysriramsarkar/alap-framework/pkg/nilpm/server"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "nilpmd:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("nilpmd", flag.ContinueOnError)
	flags.SetOutput(os.Stderr)

	addr := flags.String("addr", "127.0.0.1:8080", "listen address")
	root := flags.String("root", "", "registry root directory (required)")
	baseURL := flags.String("base-url", "", "public origin used in discovery and index URLs (http://host[:port])")
	signKeyID := flags.String("sign-key-id", "", "Ed25519 key ID used for detached index signatures")
	signKeyFile := flags.String("sign-key-file", "", "file containing a base64 raw Ed25519 private key")
	token := flags.String("token", "", "bearer token required by the publish endpoint (never logged)")
	tlsCert := flags.String("tls-cert", "", "TLS certificate file")
	tlsKey := flags.String("tls-key", "", "TLS private key file")

	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	if strings.TrimSpace(*root) == "" {
		return fmt.Errorf("-root is required")
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		return fmt.Errorf("-tls-cert and -tls-key must be set together")
	}

	var signingKey ed25519.PrivateKey
	if strings.TrimSpace(*signKeyFile) != "" {
		key, err := loadSigningKey(*signKeyFile)
		if err != nil {
			return err
		}
		signingKey = key
	}
	if signingKey != nil && strings.TrimSpace(*signKeyID) == "" {
		return fmt.Errorf("-sign-key-id is required with -sign-key-file")
	}
	if signingKey == nil && strings.TrimSpace(*signKeyID) != "" {
		return fmt.Errorf("-sign-key-id requires -sign-key-file")
	}

	registry, err := nilpmserver.NewServer(nilpmserver.Config{
		Root:       *root,
		BaseURL:    *baseURL,
		Token:      *token,
		SignKeyID:  *signKeyID,
		SigningKey: signingKey,
	})
	if err != nil {
		return err
	}

	printWarnings(*addr, *baseURL, *token, *tlsCert, registry.Signed())
	scheme := "http"
	if *tlsCert != "" {
		scheme = "https"
	}
	fmt.Fprintf(os.Stderr, "nilpmd: serving %s on %s://%s\n", registry.Repository().Root(), scheme, *addr)

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           registry.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	if *tlsCert != "" {
		return httpServer.ListenAndServeTLS(*tlsCert, *tlsKey)
	}
	return httpServer.ListenAndServe()
}

func loadSigningKey(path string) (ed25519.PrivateKey, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("signing key %s is not a regular file", path)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		fmt.Fprintf(os.Stderr, "warning: signing key %s is accessible by group or others (mode %04o)\n",
			path, info.Mode().Perm())
	}
	if info.Size() > 4096 {
		return nil, fmt.Errorf("signing key %s is unexpectedly large", path)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("signing key: %w", err)
	}
	encoded := strings.TrimSpace(string(data))
	if encoded == "" {
		return nil, fmt.Errorf("signing key %s is empty", path)
	}

	var keyBytes []byte
	for _, encoding := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding} {
		if decoded, decodeErr := encoding.DecodeString(encoded); decodeErr == nil {
			keyBytes = decoded
			break
		}
	}
	if keyBytes == nil {
		return nil, fmt.Errorf("signing key %s is not valid base64", path)
	}
	if len(keyBytes) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("signing key %s has %d bytes, want %d", path, len(keyBytes), ed25519.PrivateKeySize)
	}
	return ed25519.PrivateKey(keyBytes), nil
}

func printWarnings(addr, baseURL, token, tlsCert string, signed bool) {
	if !signed {
		fmt.Fprintln(os.Stderr, "warning: index is UNSIGNED; clients cannot verify index authenticity. Use -sign-key-file and -sign-key-id.")
	}
	if strings.TrimSpace(baseURL) == "" {
		fmt.Fprintln(os.Stderr, "warning: -base-url is empty; discovery and index URLs are derived from request Host headers (unsigned local development only).")
	}
	if token == "" {
		fmt.Fprintln(os.Stderr, "warning: publish endpoint is UNAUTHENTICATED; anyone who can reach the server can publish. Use -token.")
	}
	if tlsCert == "" && !isLoopbackAddr(addr) {
		fmt.Fprintln(os.Stderr, "warning: serving plain HTTP on a non-loopback address; use -tls-cert/-tls-key or a trusted reverse proxy.")
	}
}

func isLoopbackAddr(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}
	host = strings.Trim(host, "[]")
	if strings.EqualFold(host, "localhost") {
		return true
	}
	if host == "" {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
