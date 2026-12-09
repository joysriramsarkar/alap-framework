package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/joysriramsarkar/alap-framework/pkg/manager"
)

const pmUsage = `Usage: alap pm <command> [options]

Commands:
  install [--locked] [--cache-dir DIR] [--extract] [--install-dir DIR]
                            Lock the manifest, or with --locked download and
                            verify exactly alap.lock
  sync [--cache-dir DIR] [--extract] [--install-dir DIR]
                            Download, verify, and cache exactly alap.lock
  verify [--cache-dir DIR]  Verify the lockfile and cached artifact digests
                            without downloading anything
  resolve --index <url|file> | --discover <base-url>
          [--token TOKEN | --auth-header "Name: value"]
          [--trust-store FILE] [--signature SIG]
          [--write] [--max-steps N] [pkg@constraint ...]
                            Resolve dependencies from a registry index.
                            Discovery uses <base-url>/.well-known/nilpm.json;
                            there is no default public registry.
  list                      List packages in the lockfile
  add <name> [constraint]   Add or update a dependency in the manifest
  remove <name>             Remove a dependency from the manifest
  trust init --key-id ID --key-file FILE --out TRUST.JSON [--valid-days N]
  trust show --trust-root TRUST.JSON
  trust verify --trust-root TRUST.JSON [--signer ID ...] [--trust-store FILE]
  trust rotate --trust-root TRUST.JSON --old-key-id ID --old-key-file FILE
               --new-key-id ID --new-key-file FILE --out OUT.JSON [--overlap-days N]
  trust export-store --trust-root TRUST.JSON --out TRUST-STORE.JSON
                            Manage local, out-of-band trust roots. No trust
                            root is ever fetched from a registry.

Safety: package artifacts are only downloaded, hashed, cached, and optionally
extracted. NilPM never executes package code or lifecycle hooks.
`

// pmEnv lets the CLI helpers run against a project directory and explicit
// streams. Tests use it instead of os.Exit or process-wide globals.
type pmEnv struct {
	Dir        string
	Stdout     io.Writer
	Stderr     io.Writer
	HTTPClient *http.Client
	Now        func() time.Time
}

func (e pmEnv) out() io.Writer {
	if e.Stdout == nil {
		return io.Discard
	}
	return e.Stdout
}

func (e pmEnv) err() io.Writer {
	if e.Stderr == nil {
		return io.Discard
	}
	return e.Stderr
}

func (e pmEnv) now() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

// runPM is the testable entry point used by main. It must never call os.Exit.
func runPM(args []string) error {
	return runPMWithEnv(pmEnv{Dir: ".", Stdout: os.Stdout, Stderr: os.Stderr}, args)
}

// runPMIn runs the NilPM subcommand parser against dir. It returns usage errors
// for unknown commands/flags/arguments instead of falling back to install.
func runPMIn(dir string, args []string, stdout, stderr io.Writer) error {
	return runPMWithEnv(pmEnv{Dir: dir, Stdout: stdout, Stderr: stderr}, args)
}

func runPMWithEnv(env pmEnv, args []string) error {
	if len(args) == 0 {
		return usageErrorf("missing subcommand")
	}
	switch args[0] {
	case "install":
		return runInstall(env, args[1:])
	case "sync":
		return runSync(env, args[1:])
	case "verify":
		return runVerify(env, args[1:])
	case "resolve":
		return runResolve(env, args[1:])
	case "list":
		return runList(env, args[1:])
	case "add":
		return runAdd(env, args[1:])
	case "remove":
		return runRemove(env, args[1:])
	case "trust":
		return runTrust(env, args[1:])
	case "help", "-h", "--help":
		_, _ = io.WriteString(env.out(), pmUsage)
		return nil
	default:
		return usageErrorf("unknown subcommand %q", args[0])
	}
}

type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usageErrorf(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

func isUsageError(err error) bool {
	var target *usageError
	return errors.As(err, &target)
}

func newPMFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

func parsePMFlags(fs *flag.FlagSet, args []string, command string) error {
	if err := fs.Parse(args); err != nil {
		return usageErrorf("%s: %v", command, err)
	}
	if fs.NArg() != 0 {
		return usageErrorf("%s: unexpected argument %q", command, fs.Arg(0))
	}
	return nil
}

func rejectFlagLikePositionals(args []string) error {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			return usageErrorf("unknown flag %q", arg)
		}
	}
	return nil
}

func runInstall(env pmEnv, args []string) error {
	fs := newPMFlagSet("install")
	locked := fs.Bool("locked", false, "install exactly from alap.lock")
	cacheDir := fs.String("cache-dir", "", "artifact cache directory")
	extract := fs.Bool("extract", false, "extract verified artifacts into the install directory")
	installDir := fs.String("install-dir", "", "extracted package directory (implies --extract)")
	if err := parsePMFlags(fs, args, "install"); err != nil {
		return err
	}

	if *locked {
		return runLockedInstall(env, lockedOptions{
			cacheDir:   *cacheDir,
			extract:    *extract || strings.TrimSpace(*installDir) != "",
			installDir: *installDir,
		})
	}
	if *cacheDir != "" || *extract || *installDir != "" {
		return usageErrorf("install: --cache-dir, --extract, and --install-dir require --locked")
	}

	pm := manager.New(env.Dir)
	if err := pm.Install(); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(env.out(), "✓ Dependencies locked in alap.lock (integrity unresolved: no artifacts are downloaded or hashed yet)")
	return nil
}

func runSync(env pmEnv, args []string) error {
	fs := newPMFlagSet("sync")
	cacheDir := fs.String("cache-dir", "", "artifact cache directory")
	extract := fs.Bool("extract", false, "extract verified artifacts into the install directory")
	installDir := fs.String("install-dir", "", "extracted package directory (implies --extract)")
	if err := parsePMFlags(fs, args, "sync"); err != nil {
		return err
	}
	return runLockedInstall(env, lockedOptions{
		cacheDir:   *cacheDir,
		extract:    *extract || strings.TrimSpace(*installDir) != "",
		installDir: *installDir,
	})
}

type lockedOptions struct {
	cacheDir   string
	installDir string
	extract    bool
}

func runLockedInstall(env pmEnv, opts lockedOptions) error {
	pm := manager.New(env.Dir)
	cacheDir := pm.ArtifactCacheDir()
	if strings.TrimSpace(opts.cacheDir) != "" {
		cacheDir = projectPath(env.Dir, opts.cacheDir)
	}

	registry := manager.NewHTTPRegistry(env.HTTPClient)
	report, err := pm.InstallFromLock(context.Background(), registry, cacheDir)
	if report == nil {
		return err
	}

	for _, result := range report.Results {
		line := fmt.Sprintf("%s %s@%s", result.Status, result.Package, result.Version)
		if result.Err != nil {
			line += ": " + result.Err.Error()
		}
		_, _ = fmt.Fprintln(env.out(), line)
	}

	var errs []error
	if err != nil {
		errs = append(errs, err)
	}

	if opts.extract {
		installRoot := filepath.Join(env.Dir, ".nilpm", "packages")
		if strings.TrimSpace(opts.installDir) != "" {
			installRoot = projectPath(env.Dir, opts.installDir)
		}
		cache := manager.NewArtifactCache(cacheDir)
		installer := manager.NewPackageInstaller(registry, cache)

		for _, result := range report.Results {
			if result.Err != nil || strings.TrimSpace(result.Path) == "" {
				continue
			}
			target, targetErr := packageInstallTarget(installRoot, result.Package, result.Version)
			if targetErr != nil {
				errs = append(errs, targetErr)
				_, _ = fmt.Fprintf(env.err(), "extract %s@%s: %v\n", result.Package, result.Version, targetErr)
				continue
			}
			if info, statErr := os.Stat(target); statErr == nil && info.IsDir() {
				_, _ = fmt.Fprintf(env.out(), "already-installed %s@%s\n", result.Package, result.Version)
				continue
			}

			installed, installErr := installer.Install(context.Background(), manager.InstallRequest{
				Name:    result.Package,
				Version: result.Version,
				Artifact: manager.Artifact{
					Name:      result.Package,
					Version:   result.Version,
					URL:       result.Resolved,
					Integrity: result.Integrity,
				},
				TargetDir: target,
			})
			if installErr != nil {
				errs = append(errs, installErr)
				_, _ = fmt.Fprintf(env.err(), "extract %s@%s: %v\n", result.Package, result.Version, installErr)
				continue
			}
			rel, relErr := filepath.Rel(env.Dir, installed.Extract.Target)
			if relErr != nil || strings.HasPrefix(rel, "..") {
				rel = installed.Extract.Target
			}
			_, _ = fmt.Fprintf(env.out(), "extracted %s@%s -> %s\n", result.Package, result.Version, rel)
		}
	}

	return errors.Join(errs...)
}

func runVerify(env pmEnv, args []string) error {
	fs := newPMFlagSet("verify")
	cacheDir := fs.String("cache-dir", "", "artifact cache directory")
	if err := parsePMFlags(fs, args, "verify"); err != nil {
		return err
	}

	pm := manager.New(env.Dir)
	lock, err := pm.ReadLockfile()
	if err != nil {
		return err
	}
	if err := manager.VerifyLockfile(lock); err != nil {
		return fmt.Errorf("lockfile %s: %w", pm.LockfilePath(), err)
	}

	cacheRoot := pm.ArtifactCacheDir()
	if strings.TrimSpace(*cacheDir) != "" {
		cacheRoot = projectPath(env.Dir, *cacheDir)
	}
	cache := manager.NewArtifactCache(cacheRoot)

	names := make([]string, 0, len(lock.Packages))
	for name := range lock.Packages {
		names = append(names, name)
	}
	sort.Strings(names)

	var errs []error
	cached := 0
	for _, name := range names {
		pkg := lock.Packages[name]
		path, pathErr := cache.ArtifactPath(name, pkg.Version)
		if pathErr != nil {
			errs = append(errs, pathErr)
			_, _ = fmt.Fprintf(env.out(), "FAIL %s@%s: %v\n", name, pkg.Version, pathErr)
			continue
		}
		info, statErr := os.Stat(path)
		if os.IsNotExist(statErr) {
			_, _ = fmt.Fprintf(env.out(), "not-cached %s@%s\n", name, pkg.Version)
			continue
		}
		if statErr != nil {
			errs = append(errs, fmt.Errorf("%s@%s: %w", name, pkg.Version, statErr))
			_, _ = fmt.Fprintf(env.out(), "FAIL %s@%s: %v\n", name, pkg.Version, statErr)
			continue
		}
		if !info.Mode().IsRegular() {
			err := fmt.Errorf("%s@%s: %s is not a regular file", name, pkg.Version, path)
			errs = append(errs, err)
			_, _ = fmt.Fprintf(env.out(), "FAIL %s@%s: cached path is not a regular file\n", name, pkg.Version)
			continue
		}
		integrity, parseErr := manager.ParseIntegrity(pkg.Integrity)
		if parseErr != nil {
			errs = append(errs, fmt.Errorf("%s@%s: %w", name, pkg.Version, parseErr))
			_, _ = fmt.Fprintf(env.out(), "FAIL %s@%s: %v\n", name, pkg.Version, parseErr)
			continue
		}
		if verifyErr := cache.Verify(name, pkg.Version, integrity); verifyErr != nil {
			errs = append(errs, verifyErr)
			_, _ = fmt.Fprintf(env.out(), "FAIL %s@%s: %v\n", name, pkg.Version, verifyErr)
			continue
		}
		cached++
		_, _ = fmt.Fprintf(env.out(), "ok %s@%s\n", name, pkg.Version)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	_, _ = fmt.Fprintf(env.out(), "verified %d package(s), %d cached\n", len(lock.Packages), cached)
	return nil
}

func runList(env pmEnv, args []string) error {
	fs := newPMFlagSet("list")
	if err := parsePMFlags(fs, args, "list"); err != nil {
		return err
	}

	pm := manager.New(env.Dir)
	lock, err := pm.ReadLockfile()
	if err != nil {
		return err
	}
	names := make([]string, 0, len(lock.Packages))
	for name := range lock.Packages {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		_, _ = fmt.Fprintln(env.out(), "no packages")
		return nil
	}
	for _, name := range names {
		_, _ = fmt.Fprintf(env.out(), "%s %s\n", name, lock.Packages[name].Version)
	}
	return nil
}

func runAdd(env pmEnv, args []string) error {
	fs := newPMFlagSet("add")
	versionFlag := fs.String("version", "", "version constraint")
	if err := fs.Parse(args); err != nil {
		return usageErrorf("add: %v", err)
	}
	if err := rejectFlagLikePositionals(fs.Args()); err != nil {
		return err
	}
	if fs.NArg() == 0 || fs.NArg() > 2 {
		return usageErrorf("add: usage: alap pm add <name> [constraint]")
	}

	name := fs.Arg(0)
	constraint := strings.TrimSpace(*versionFlag)
	if fs.NArg() == 2 {
		if constraint != "" {
			return usageErrorf("add: constraint supplied both with --version and as an argument")
		}
		constraint = strings.TrimSpace(fs.Arg(1))
	}
	if constraint == "" {
		parsedName, parsedConstraint, split := splitNameConstraint(name)
		if split {
			name = parsedName
			constraint = parsedConstraint
		}
	}
	if constraint == "" {
		constraint = "^0.1.0"
	}

	if err := manager.ValidatePackageName(name); err != nil {
		return fmt.Errorf("add: %w", err)
	}
	if strings.ContainsAny(constraint, "\r\n\x00") {
		return fmt.Errorf("add: invalid constraint %q", constraint)
	}
	if _, err := manager.ParseConstraint(constraint); err != nil {
		return fmt.Errorf("add: %w", err)
	}

	pm := manager.New(env.Dir)
	if err := pm.AddDependency(name, constraint); err != nil {
		return err
	}
	if err := pm.Install(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(env.out(), "added %s@%s\n", name, constraint)
	return nil
}

func runRemove(env pmEnv, args []string) error {
	fs := newPMFlagSet("remove")
	if err := fs.Parse(args); err != nil {
		return usageErrorf("remove: %v", err)
	}
	if err := rejectFlagLikePositionals(fs.Args()); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return usageErrorf("remove: usage: alap pm remove <name>")
	}
	name := fs.Arg(0)
	if err := manager.ValidatePackageName(name); err != nil {
		return fmt.Errorf("remove: %w", err)
	}

	pm := manager.New(env.Dir)
	if err := pm.RemoveDependency(name); err != nil {
		return err
	}
	if err := pm.Install(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(env.out(), "removed %s\n", name)
	return nil
}

const trustUsage = `Usage: alap pm trust <command> [options]

Commands:
  init --key-id ID --key-file FILE --out TRUST.JSON [--valid-days N]
        Create a locally signed trust root. --key-file is a base64 raw
        Ed25519 private key; it is never echoed.
  show --trust-root TRUST.JSON
        Print the trust root's keys, windows, revocation state, and signatures.
  verify --trust-root TRUST.JSON [--signer ID ...] [--trust-store FILE]
        Verify signatures against a pinned trust store. Without --trust-store
        only structural validation is performed, and that limitation is
        reported explicitly.
  rotate --trust-root TRUST.JSON --old-key-id ID --old-key-file FILE
         --new-key-id ID --new-key-file FILE --out OUT.JSON [--overlap-days N]
        Add a new key, keep the old key valid for an overlap, and sign the
        rotation with both keys.
  fetch --url URL --expect-fingerprint SHA256HEX --out TRUST.JSON
        [--trust-store FILE] [--signer ID ...]
        Download a trust root over HTTP(S) and require the exact SHA-256
        fingerprint supplied out of band. With --trust-store, also verify
        signatures against pinned keys; without one, only the fingerprint and
        structural validity are checked.
  export-store --trust-root TRUST.JSON --out TRUST-STORE.JSON
        Write the existing TrustStore JSON shape for currently usable keys.

Trust roots are distributed out of band. fetch requires a caller-supplied
fingerprint or pinned trust store; NilPM never promotes a downloaded root
automatically.
`

func runTrust(env pmEnv, args []string) error {
	if len(args) == 0 {
		return usageErrorf("trust: missing subcommand")
	}
	switch args[0] {
	case "init":
		return runTrustInit(env, args[1:])
	case "show":
		return runTrustShow(env, args[1:])
	case "verify":
		return runTrustVerify(env, args[1:])
	case "rotate":
		return runTrustRotate(env, args[1:])
	case "fetch":
		return runTrustFetch(env, args[1:])
	case "export-store":
		return runTrustExportStore(env, args[1:])
	case "help", "-h", "--help":
		_, _ = io.WriteString(env.out(), trustUsage)
		return nil
	default:
		return usageErrorf("trust: unknown subcommand %q", args[0])
	}
}

type repeatedStringFlag []string

func (r *repeatedStringFlag) String() string {
	return strings.Join(*r, ",")
}

func (r *repeatedStringFlag) Set(value string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return errors.New("empty value")
	}
	*r = append(*r, value)
	return nil
}

func runTrustInit(env pmEnv, args []string) error {
	fs := newPMFlagSet("trust init")
	keyID := fs.String("key-id", "", "trusted Ed25519 key ID")
	keyFile := fs.String("key-file", "", "base64 raw Ed25519 private key file")
	out := fs.String("out", "", "trust-root JSON output path")
	validDays := fs.Int("valid-days", int(manager.DefaultTrustRootKeyValidity/(24*time.Hour)), "key validity in days")
	if err := parsePMFlags(fs, args, "trust init"); err != nil {
		return err
	}
	if strings.TrimSpace(*keyID) == "" {
		return usageErrorf("trust init: --key-id is required")
	}
	if strings.TrimSpace(*keyFile) == "" {
		return usageErrorf("trust init: --key-file is required")
	}
	if strings.TrimSpace(*out) == "" {
		return usageErrorf("trust init: --out is required")
	}
	if *validDays <= 0 || *validDays > 36500 {
		return usageErrorf("trust init: --valid-days must be between 1 and 36500")
	}
	if err := manager.ValidateKeyID(*keyID); err != nil {
		return fmt.Errorf("trust init: %w", err)
	}

	privateKey, err := loadPrivateKeyFile(*keyFile)
	if err != nil {
		return fmt.Errorf("trust init: %w", err)
	}
	publicKey, ok := privateKey.Public().(ed25519.PublicKey)
	if !ok {
		return errors.New("trust init: private key has no public component")
	}

	now := env.now().UTC()
	until := now.Add(time.Duration(*validDays) * 24 * time.Hour)
	root := &manager.TrustRoot{
		FormatVersion: 1,
		GeneratedAt:   now,
		Keys: []manager.TrustedKey{{
			ID:         *keyID,
			PublicKey:  base64.StdEncoding.EncodeToString(publicKey),
			ValidFrom:  now,
			ValidUntil: until,
		}},
	}
	signature, err := manager.SignTrustRoot(*keyID, privateKey, root)
	if err != nil {
		return fmt.Errorf("trust init: %w", err)
	}
	root.Signatures = []string{signature}
	if err := manager.WriteTrustRootFile(*out, root); err != nil {
		return fmt.Errorf("trust init: %w", err)
	}
	_, _ = fmt.Fprintf(env.out(), "initialized trust root %s (key %s, valid until %s)\n",
		*out, *keyID, until.Format(time.RFC3339))
	return nil
}

func runTrustFetch(env pmEnv, args []string) error {
	fs := newPMFlagSet("trust fetch")
	urlValue := fs.String("url", "", "trust-root HTTP(S) URL")
	out := fs.String("out", "", "trust-root JSON output path")
	fingerprint := fs.String("expect-fingerprint", "", "expected SHA-256 of the downloaded bytes (hex)")
	trustStorePath := fs.String("trust-store", "", "pinned trust-store JSON for signature verification")
	var signers repeatedStringFlag
	fs.Var(&signers, "signer", "required signer key ID (repeatable; requires --trust-store)")
	if err := parsePMFlags(fs, args, "trust fetch"); err != nil {
		return err
	}
	if strings.TrimSpace(*urlValue) == "" {
		return usageErrorf("trust fetch: --url is required")
	}
	if strings.TrimSpace(*out) == "" {
		return usageErrorf("trust fetch: --out is required")
	}
	if strings.TrimSpace(*fingerprint) == "" {
		return usageErrorf("trust fetch: --expect-fingerprint is required")
	}
	if err := manager.ValidateArtifactURL(*urlValue); err != nil {
		return usageErrorf("trust fetch: invalid --url: %v", err)
	}
	want, err := hex.DecodeString(strings.TrimSpace(*fingerprint))
	if err != nil || len(want) != sha256.Size {
		return usageErrorf("trust fetch: --expect-fingerprint must be 64 hex characters (SHA-256)")
	}
	if len(signers) > 0 && strings.TrimSpace(*trustStorePath) == "" {
		return usageErrorf("trust fetch: --signer requires --trust-store")
	}

	client := env.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, *urlValue, nil)
	if err != nil {
		return fmt.Errorf("trust fetch: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("trust fetch: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("trust fetch: HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, manager.DefaultMaxTrustRootSize+1))
	if err != nil {
		return fmt.Errorf("trust fetch: read: %w", err)
	}
	if int64(len(data)) > manager.DefaultMaxTrustRootSize {
		return fmt.Errorf("trust fetch: document exceeds %d bytes", manager.DefaultMaxTrustRootSize)
	}

	sum := sha256.Sum256(data)
	if !bytes.Equal(sum[:], want) {
		return fmt.Errorf("trust fetch: fingerprint mismatch: got %s, want %s",
			hex.EncodeToString(sum[:]), hex.EncodeToString(want))
	}
	root, err := manager.LoadTrustRootBytes(data)
	if err != nil {
		return fmt.Errorf("trust fetch: %w", err)
	}

	now := env.now()
	verifiedAgainst := "pinned document fingerprint only"
	if strings.TrimSpace(*trustStorePath) != "" {
		store, err := loadTrustStoreFile(*trustStorePath)
		if err != nil {
			return fmt.Errorf("trust fetch: trust store: %w", err)
		}
		required := []string(signers)
		if len(required) == 0 {
			required = root.UsableKeyIDs(now)
		}
		if err := manager.VerifyTrustRoot(root, required, store, now); err != nil {
			return fmt.Errorf("trust fetch: %w", err)
		}
		verifiedAgainst = "pinned trust store"
	}

	if err := manager.WriteTrustRootFile(*out, root); err != nil {
		return fmt.Errorf("trust fetch: %w", err)
	}
	_, _ = fmt.Fprintf(env.out(), "✓ fetched trust root %s (%d keys; %s; sha256=%s)\n",
		*out, len(root.Keys), verifiedAgainst, hex.EncodeToString(sum[:]))
	return nil
}

func runTrustShow(env pmEnv, args []string) error {
	fs := newPMFlagSet("trust show")
	rootPath := fs.String("trust-root", "", "trust-root JSON file")
	if err := parsePMFlags(fs, args, "trust show"); err != nil {
		return err
	}
	if strings.TrimSpace(*rootPath) == "" {
		return usageErrorf("trust show: --trust-root is required")
	}

	root, err := manager.LoadTrustRootFile(*rootPath)
	if err != nil {
		return fmt.Errorf("trust show: %w", err)
	}
	now := env.now().UTC()
	keys := append([]manager.TrustedKey(nil), root.Keys...)
	sort.Slice(keys, func(i, j int) bool { return keys[i].ID < keys[j].ID })

	_, _ = fmt.Fprintf(env.out(), "trust root: %s\n", *rootPath)
	_, _ = fmt.Fprintf(env.out(), "formatVersion: %d\n", root.FormatVersion)
	_, _ = fmt.Fprintf(env.out(), "generatedAt: %s\n", root.GeneratedAt.UTC().Format(time.RFC3339))
	_, _ = fmt.Fprintf(env.out(), "signatures: %d\n", len(root.Signatures))
	for _, key := range keys {
		status := "usable"
		switch {
		case key.Revoked:
			status = "revoked"
		case now.Before(key.ValidFrom):
			status = "not-yet-valid"
		case !now.Before(key.ValidUntil):
			status = "expired"
		}
		_, _ = fmt.Fprintf(env.out(), "key %s\n", key.ID)
		_, _ = fmt.Fprintf(env.out(), "  publicKey: %s\n", key.PublicKey)
		_, _ = fmt.Fprintf(env.out(), "  validFrom: %s\n", key.ValidFrom.UTC().Format(time.RFC3339))
		_, _ = fmt.Fprintf(env.out(), "  validUntil: %s\n", key.ValidUntil.UTC().Format(time.RFC3339))
		_, _ = fmt.Fprintf(env.out(), "  status: %s\n", status)
	}
	return nil
}

func runTrustVerify(env pmEnv, args []string) error {
	fs := newPMFlagSet("trust verify")
	rootPath := fs.String("trust-root", "", "trust-root JSON file")
	trustStorePath := fs.String("trust-store", "", "pinned Ed25519 public keys (JSON)")
	var signers repeatedStringFlag
	fs.Var(&signers, "signer", "required signing key ID (repeatable)")
	if err := parsePMFlags(fs, args, "trust verify"); err != nil {
		return err
	}
	if strings.TrimSpace(*rootPath) == "" {
		return usageErrorf("trust verify: --trust-root is required")
	}
	if strings.TrimSpace(*trustStorePath) == "" && len(signers) > 0 {
		return usageErrorf("trust verify: --signer requires --trust-store")
	}

	root, err := manager.LoadTrustRootFile(*rootPath)
	if err != nil {
		return fmt.Errorf("trust verify: %w", err)
	}
	now := env.now().UTC()

	if strings.TrimSpace(*trustStorePath) == "" {
		if err := root.Validate(now); err != nil {
			return fmt.Errorf("trust verify: %w", err)
		}
		_, _ = fmt.Fprintln(env.err(), "warning: no --trust-store supplied; trust root structure was validated but signatures were not verified against pinned keys")
		_, _ = fmt.Fprintf(env.out(), "structurally valid trust root %s (authenticity not established)\n", *rootPath)
		return nil
	}

	trustStore, err := loadTrustStoreFile(*trustStorePath)
	if err != nil {
		return fmt.Errorf("trust verify: trust store: %w", err)
	}
	required := []string(signers)
	if len(required) == 0 {
		required = root.UsableKeyIDs(now)
		if len(required) == 0 {
			return fmt.Errorf("trust verify: %w", manager.ErrNoUsableTrustKey)
		}
	}
	if err := manager.VerifyTrustRoot(root, required, trustStore, now); err != nil {
		return fmt.Errorf("trust verify: %w", err)
	}
	_, _ = fmt.Fprintf(env.out(), "verified trust root %s with signer(s) %s\n",
		*rootPath, strings.Join(required, ", "))
	return nil
}

func runTrustRotate(env pmEnv, args []string) error {
	fs := newPMFlagSet("trust rotate")
	rootPath := fs.String("trust-root", "", "current trust-root JSON file")
	oldID := fs.String("old-key-id", "", "outgoing signing key ID")
	oldFile := fs.String("old-key-file", "", "base64 raw outgoing Ed25519 private key file")
	newID := fs.String("new-key-id", "", "incoming signing key ID")
	newFile := fs.String("new-key-file", "", "base64 raw incoming Ed25519 private key file")
	out := fs.String("out", "", "rotated trust-root JSON output path")
	overlapDays := fs.Int("overlap-days", int(manager.DefaultTrustRootOverlap/(24*time.Hour)), "old-key overlap in days")
	if err := parsePMFlags(fs, args, "trust rotate"); err != nil {
		return err
	}
	for _, required := range []struct {
		name  string
		value string
	}{
		{"--trust-root", *rootPath},
		{"--old-key-id", *oldID},
		{"--old-key-file", *oldFile},
		{"--new-key-id", *newID},
		{"--new-key-file", *newFile},
		{"--out", *out},
	} {
		if strings.TrimSpace(required.value) == "" {
			return usageErrorf("trust rotate: %s is required", required.name)
		}
	}
	if *overlapDays <= 0 || *overlapDays > 36500 {
		return usageErrorf("trust rotate: --overlap-days must be between 1 and 36500")
	}

	current, err := manager.LoadTrustRootFile(*rootPath)
	if err != nil {
		return fmt.Errorf("trust rotate: %w", err)
	}
	oldKey, err := loadPrivateKeyFile(*oldFile)
	if err != nil {
		return fmt.Errorf("trust rotate: old key: %w", err)
	}
	newKey, err := loadPrivateKeyFile(*newFile)
	if err != nil {
		return fmt.Errorf("trust rotate: new key: %w", err)
	}

	rotated, err := manager.RotateTrustRootWithWindow(
		current,
		*oldID,
		oldKey,
		*newID,
		newKey,
		env.now().UTC(),
		time.Duration(*overlapDays)*24*time.Hour,
		manager.DefaultTrustRootKeyValidity,
	)
	if err != nil {
		return fmt.Errorf("trust rotate: %w", err)
	}
	if err := manager.WriteTrustRootFile(*out, rotated); err != nil {
		return fmt.Errorf("trust rotate: %w", err)
	}
	_, _ = fmt.Fprintf(env.out(), "rotated trust root %s -> %s (added key %s, overlap %d day(s))\n",
		*rootPath, *out, *newID, *overlapDays)
	return nil
}

func runTrustExportStore(env pmEnv, args []string) error {
	fs := newPMFlagSet("trust export-store")
	rootPath := fs.String("trust-root", "", "trust-root JSON file")
	out := fs.String("out", "", "trust-store JSON output path")
	if err := parsePMFlags(fs, args, "trust export-store"); err != nil {
		return err
	}
	if strings.TrimSpace(*rootPath) == "" {
		return usageErrorf("trust export-store: --trust-root is required")
	}
	if strings.TrimSpace(*out) == "" {
		return usageErrorf("trust export-store: --out is required")
	}

	root, err := manager.LoadTrustRootFile(*rootPath)
	if err != nil {
		return fmt.Errorf("trust export-store: %w", err)
	}
	store, err := manager.TrustStoreFromRoot(root, env.now().UTC())
	if err != nil {
		return fmt.Errorf("trust export-store: %w", err)
	}

	keys := make(map[string]string, len(store.KeyIDs()))
	for _, id := range store.KeyIDs() {
		publicKey, ok := store.Key(id)
		if !ok {
			return fmt.Errorf("trust export-store: key %q disappeared from the store", id)
		}
		keys[id] = base64.StdEncoding.EncodeToString(publicKey)
	}
	document := struct {
		Keys map[string]string `json:"keys"`
	}{Keys: keys}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		return fmt.Errorf("trust export-store: %w", err)
	}
	data = append(data, '\n')
	if err := os.WriteFile(*out, data, 0o644); err != nil {
		return fmt.Errorf("trust export-store: write %s: %w", *out, err)
	}
	_, _ = fmt.Fprintf(env.out(), "exported %d usable key(s) to %s\n", len(keys), *out)
	return nil
}

// loadPrivateKeyFile reads a base64 raw (64-byte) Ed25519 private key. Errors
// name the path but never include key material.
func loadPrivateKeyFile(path string) (ed25519.PrivateKey, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil, errors.New("empty key file path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("key file %s: %w", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("key file %s is not a regular file", path)
	}
	if info.Size() > 4096 {
		return nil, fmt.Errorf("key file %s is unexpectedly large", path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("key file %s: %w", path, err)
	}
	encoded := strings.TrimSpace(string(data))
	if encoded == "" {
		return nil, fmt.Errorf("key file %s is empty", path)
	}

	var keyBytes []byte
	for _, encoding := range []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	} {
		if decoded, decodeErr := encoding.DecodeString(encoded); decodeErr == nil {
			keyBytes = decoded
			break
		}
	}
	if keyBytes == nil {
		return nil, fmt.Errorf("key file %s is not valid base64", path)
	}
	if len(keyBytes) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("key file %s has %d bytes, want %d",
			path, len(keyBytes), ed25519.PrivateKeySize)
	}
	return ed25519.PrivateKey(keyBytes), nil
}

func runResolve(env pmEnv, args []string) error {
	fs := newPMFlagSet("resolve")
	indexRef := fs.String("index", "", "registry index URL or local file")
	discoverBase := fs.String("discover", "", "discover the registry index from <base-url>/.well-known/nilpm.json")
	token := fs.String("token", "", "bearer token for registry requests (never logged)")
	authHeader := fs.String("auth-header", "", "custom credential header as 'Name: value'")
	trustStorePath := fs.String("trust-store", "", "trusted Ed25519 public keys (JSON)")
	signatureSpec := fs.String("signature", "", "detached signature or file containing one")
	write := fs.Bool("write", false, "write the resolved graph to the lockfile")
	maxSteps := fs.Int("max-steps", 0, "maximum resolver candidate assignments")
	if err := fs.Parse(args); err != nil {
		return usageErrorf("resolve: %v", err)
	}
	if err := rejectFlagLikePositionals(fs.Args()); err != nil {
		return err
	}
	if *maxSteps < 0 {
		return usageErrorf("resolve: --max-steps must not be negative")
	}

	indexSet := strings.TrimSpace(*indexRef) != ""
	discoverSet := strings.TrimSpace(*discoverBase) != ""
	switch {
	case indexSet && discoverSet:
		return usageErrorf("resolve: --index and --discover are mutually exclusive")
	case !indexSet && !discoverSet:
		return usageErrorf("resolve: --index or --discover is required")
	}

	if flagWasSet(fs, "token") && strings.TrimSpace(*token) == "" {
		return usageErrorf("resolve: --token is empty")
	}
	if flagWasSet(fs, "auth-header") && strings.TrimSpace(*authHeader) == "" {
		return usageErrorf("resolve: --auth-header is empty")
	}
	authorizer, err := registryAuthorizer(*token, *authHeader)
	if err != nil {
		return err
	}

	requirements, err := resolveRequirements(env, fs.Args())
	if err != nil {
		return err
	}
	if len(requirements) == 0 {
		return fmt.Errorf("resolve: no dependencies to resolve")
	}

	indexSource := strings.TrimSpace(*indexRef)
	indexAuthorizer := authorizer
	if discoverSet {
		registry := manager.NewHTTPIndexRegistryWithOptions(manager.HTTPIndexOptions{
			Client:    env.HTTPClient,
			Authorize: authorizer,
		})
		discovery, discoverErr := registry.FetchDiscovery(context.Background(), *discoverBase)
		if discoverErr != nil {
			return fmt.Errorf("resolve: discover: %w", discoverErr)
		}
		indexSource = discovery.IndexURL
		if discovery.CrossOriginRedirect {
			// Credentials were stripped on the cross-origin discovery
			// redirect; never re-apply them to the redirected index host.
			indexAuthorizer = nil
		}
	}

	if strings.TrimSpace(*signatureSpec) != "" && strings.TrimSpace(*trustStorePath) == "" {
		return errors.New("resolve: --signature requires --trust-store")
	}
	var trustStore *manager.TrustStore
	var signature string
	if strings.TrimSpace(*trustStorePath) != "" {
		trustStore, err = loadTrustStoreFile(*trustStorePath)
		if err != nil {
			return fmt.Errorf("resolve: trust store: %w", err)
		}
		signature, err = resolveIndexSignature(*signatureSpec, indexSource)
		if err != nil {
			return fmt.Errorf("resolve: %w", err)
		}
	}

	raw, index, err := loadIndexDocument(env, indexSource, indexAuthorizer)
	if err != nil {
		return err
	}
	if trustStore != nil {
		if verifyErr := verifyIndexSignature(raw, index, signature, trustStore); verifyErr != nil {
			return fmt.Errorf("resolve: index signature: %w", verifyErr)
		}
	}

	resolved, err := index.ResolveGraphBacktrackingWithOptions(requirements, manager.ResolverOptions{
		MaxSteps: *maxSteps,
	})
	if err != nil {
		return err
	}

	for _, pkg := range resolved.SortedPackages() {
		_, _ = fmt.Fprintf(env.out(), "%s %s\n", pkg.Name, pkg.Version)
	}

	if *write {
		if err := writeResolvedLockfile(env, resolved); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(env.err(), "wrote %s\n", manager.New(env.Dir).LockfilePath())
	}
	return nil
}

func flagWasSet(fs *flag.FlagSet, name string) bool {
	found := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

// registryAuthorizer builds an opt-in credential authorizer. Tokens are never
// echoed in errors or output.
func registryAuthorizer(token, authHeader string) (manager.Authorizer, error) {
	token = strings.TrimSpace(token)
	authHeader = strings.TrimSpace(authHeader)
	switch {
	case token != "" && authHeader != "":
		return nil, usageErrorf("resolve: --token and --auth-header are mutually exclusive")
	case token != "":
		return manager.BearerToken(token), nil
	case authHeader == "":
		return nil, nil
	}

	name, value, found := strings.Cut(authHeader, ":")
	if !found {
		return nil, usageErrorf("resolve: --auth-header must be 'Name: value'")
	}
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	if !validHeaderName(name) {
		return nil, usageErrorf("resolve: invalid --auth-header name")
	}
	if value == "" {
		return nil, usageErrorf("resolve: --auth-header value is empty")
	}
	if strings.ContainsAny(value, "\r\n\x00") {
		return nil, usageErrorf("resolve: --auth-header contains control characters")
	}
	return manager.AuthorizerFunc(func(req *http.Request) error {
		req.Header.Set(name, value)
		return nil
	}), nil
}

// validHeaderName accepts the RFC 7230 token characters used for header names.
func validHeaderName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if r > 127 {
			return false
		}
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case strings.ContainsRune("!#$%&'*+-.^_`|~", r):
		default:
			return false
		}
	}
	return true
}

func resolveRequirements(env pmEnv, positional []string) (map[string]string, error) {
	requirements := make(map[string]string)
	pm := manager.New(env.Dir)
	if _, err := os.Stat(pm.ManifestPath()); err == nil {
		deps, err := pm.List()
		if err != nil {
			return nil, err
		}
		for name, constraint := range deps {
			requirements[name] = constraint
		}
	}

	for _, arg := range positional {
		name, constraint, split := splitNameConstraint(arg)
		if !split {
			name, constraint = arg, "*"
		}
		if strings.TrimSpace(name) == "" {
			return nil, usageErrorf("resolve: empty requirement %q", arg)
		}
		if err := manager.ValidatePackageName(name); err != nil {
			return nil, fmt.Errorf("resolve: %w", err)
		}
		if strings.ContainsAny(constraint, "\r\n\x00") {
			return nil, fmt.Errorf("resolve: invalid constraint for %s", name)
		}
		if _, err := manager.ParseConstraint(constraint); err != nil {
			return nil, fmt.Errorf("resolve: %s: %w", name, err)
		}
		requirements[name] = constraint
	}
	for name, constraint := range requirements {
		if err := manager.ValidatePackageName(name); err != nil {
			return nil, fmt.Errorf("resolve: %w", err)
		}
		if _, err := manager.ParseConstraint(constraint); err != nil {
			return nil, fmt.Errorf("resolve: %s: %w", name, err)
		}
	}
	return requirements, nil
}

// splitNameConstraint splits "name@constraint" or "name=constraint". A trailing
// @ separator is preferred so scoped names (@scope/pkg@^1.0.0) and constraint
// operators containing '=' (pkg@>=1.0.0) both work. A scoped name without a
// constraint is not split.
func splitNameConstraint(value string) (name, constraint string, ok bool) {
	value = strings.TrimSpace(value)
	sep := strings.LastIndex(value, "@")
	if sep <= 0 {
		sep = strings.Index(value, "=")
	}
	if sep <= 0 || sep == len(value)-1 {
		return value, "", false
	}
	name = strings.TrimSpace(value[:sep])
	constraint = strings.TrimSpace(value[sep+1:])
	if name == "" || constraint == "" {
		return value, "", false
	}
	return name, constraint, true
}

func loadIndexDocument(env pmEnv, ref string, authorizer manager.Authorizer) ([]byte, *manager.Index, error) {
	ref = strings.TrimSpace(ref)
	lower := strings.ToLower(ref)

	var raw []byte
	var err error
	switch {
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
		registry := manager.NewHTTPIndexRegistryWithOptions(manager.HTTPIndexOptions{
			Client:    env.HTTPClient,
			Authorize: authorizer,
		})
		raw, err = registry.FetchIndexBytes(context.Background(), ref)
	case strings.Contains(ref, "://"):
		return nil, nil, fmt.Errorf("resolve: unsupported index URL %q (use http or https)", ref)
	default:
		raw, err = readFileLimited(ref, manager.DefaultMaxIndexSize)
	}
	if err != nil {
		return nil, nil, err
	}
	index, err := manager.LoadIndex(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, err
	}
	return raw, index, nil
}

func readFileLimited(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("read index %s: %w", path, err)
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("read index %s: %w", path, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("read index %s: is a directory", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("read index %s: %d bytes exceeds limit %d", path, info.Size(), maxBytes)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read index %s: %w", path, err)
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("read index %s: exceeds limit %d", path, maxBytes)
	}
	return data, nil
}

func resolveIndexSignature(spec, indexRef string) (string, error) {
	spec = strings.TrimSpace(spec)
	if spec != "" {
		if info, err := os.Stat(spec); err == nil && info.Mode().IsRegular() {
			data, readErr := os.ReadFile(spec)
			if readErr != nil {
				return "", fmt.Errorf("read signature file %s: %w", spec, readErr)
			}
			signature := strings.TrimSpace(string(data))
			if signature == "" {
				return "", fmt.Errorf("signature file %s is empty", spec)
			}
			return signature, nil
		}
		return spec, nil
	}

	lower := strings.ToLower(strings.TrimSpace(indexRef))
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		candidate := indexRef + ".sig"
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			data, readErr := os.ReadFile(candidate)
			if readErr != nil {
				return "", fmt.Errorf("read signature file %s: %w", candidate, readErr)
			}
			signature := strings.TrimSpace(string(data))
			if signature == "" {
				return "", fmt.Errorf("signature file %s is empty", candidate)
			}
			return signature, nil
		}
	}
	return "", errors.New("--trust-store requires --signature or a sibling .sig file for a local index")
}

func verifyIndexSignature(raw []byte, index *manager.Index, signature string, trustStore *manager.TrustStore) error {
	rawErr := manager.VerifySignedData(raw, signature, trustStore)
	if rawErr == nil {
		return nil
	}
	// Signers may canonicalize the index before signing. Parse before trusting
	// it, then verify the canonical serialization as a fallback.
	if canonical, err := index.CanonicalBytes(); err == nil {
		if verifyErr := manager.VerifySignedData(canonical, signature, trustStore); verifyErr == nil {
			return nil
		}
	}
	return rawErr
}

func loadTrustStoreFile(path string) (*manager.TrustStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("trust store is empty")
	}

	entries := map[string]string{}
	var document struct {
		Keys map[string]string `json:"keys"`
	}
	if err := json.Unmarshal(data, &document); err == nil && document.Keys != nil {
		entries = document.Keys
	} else {
		var flat map[string]string
		if err := json.Unmarshal(data, &flat); err == nil && len(flat) > 0 {
			entries = flat
		} else {
			parsed, lineErr := parseTrustStoreLines(data)
			if lineErr != nil {
				return nil, lineErr
			}
			entries = parsed
		}
	}
	if len(entries) == 0 {
		return nil, errors.New("trust store contains no keys")
	}

	store := manager.NewTrustStore()
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("trust store contains an empty key ID")
		}
		if err := store.AddKeyBase64(id, entries[id]); err != nil {
			return nil, fmt.Errorf("key %q: %w", id, err)
		}
	}
	return store, nil
}

func parseTrustStoreLines(data []byte) (map[string]string, error) {
	entries := map[string]string{}
	for lineNo, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("trust store line %d: expected \"keyID base64PublicKey\"", lineNo+1)
		}
		entries[fields[0]] = fields[1]
	}
	return entries, nil
}

func writeResolvedLockfile(env pmEnv, resolved *manager.Resolution) error {
	lock := &manager.Lockfile{
		LockfileVersion: manager.CurrentLockfileVersion,
		GeneratedAt:     env.now().UTC().Format(time.RFC3339),
		Packages:        make(map[string]manager.PackageLock),
	}
	for _, pkg := range resolved.SortedPackages() {
		if err := manager.ValidatePackageName(pkg.Name); err != nil {
			return err
		}
		if err := manager.ValidatePackageVersion(pkg.Version); err != nil {
			return err
		}
		url := strings.TrimSpace(pkg.Entry.DownloadURL())
		if err := manager.ValidateArtifactURL(url); err != nil {
			return fmt.Errorf("%s@%s: %w", pkg.Name, pkg.Version, err)
		}
		integrity := strings.TrimSpace(pkg.Entry.Integrity)
		if integrity == "" || strings.EqualFold(integrity, manager.UnresolvedIntegrity) {
			return fmt.Errorf("%s@%s: index entry has no integrity digest; refusing to write an unverifiable lockfile", pkg.Name, pkg.Version)
		}
		if _, err := manager.ParseIntegrity(integrity); err != nil {
			return fmt.Errorf("%s@%s: %w", pkg.Name, pkg.Version, err)
		}
		lock.Packages[pkg.Name] = manager.PackageLock{
			Version:   pkg.Version,
			Resolved:  url,
			Integrity: integrity,
		}
	}
	if err := manager.VerifyLockfile(lock); err != nil {
		return err
	}
	return manager.New(env.Dir).WriteLockfile(lock)
}

func projectPath(dir, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return dir
	}
	if filepath.IsAbs(value) {
		return value
	}
	return filepath.Join(dir, value)
}

func packageInstallTarget(root, name, version string) (string, error) {
	if err := manager.ValidatePackageName(name); err != nil {
		return "", err
	}
	if err := manager.ValidatePackageVersion(version); err != nil {
		return "", err
	}
	absolute, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	target := filepath.Join(absolute, filepath.FromSlash(name), version)
	rel, err := filepath.Rel(absolute, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("unsafe install target for %s@%s", name, version)
	}
	return target, nil
}
