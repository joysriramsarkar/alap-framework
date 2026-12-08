package main

import (
	"bytes"
	"context"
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
