package manager

import (
	"errors"
	"testing"
)

func entry(deps map[string]string) IndexEntry {
	return IndexEntry{
		URL:          "https://registry.example.com/artifact.tar.gz",
		Dependencies: deps,
	}
}

func TestResolveGraphBacktrackingDowngradesParent(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app": {
				"1.0.0": entry(map[string]string{"shared": "^1.0.0"}),
				"2.0.0": entry(map[string]string{"shared": "^2.0.0"}),
			},
			"plugin": {
				"1.0.0": entry(map[string]string{"shared": "^1.0.0"}),
			},
			"shared": {
				"1.0.0": entry(nil),
				"1.5.0": entry(nil),
				"2.0.0": entry(nil),
			},
		},
	}
	roots := map[string]string{"app": "*", "plugin": "^1.0.0"}

	// The greedy fixed-point resolver picks app 2.0.0 and then cannot satisfy
	// plugin's shared ^1.0.0 together with app's shared ^2.0.0.
	if _, err := index.ResolveGraph(roots); !errors.Is(err, ErrDependencyConflict) {
		t.Fatalf("greedy ResolveGraph error = %v, want ErrDependencyConflict", err)
	}

	resolved, err := index.ResolveGraphBacktracking(roots)
	if err != nil {
		t.Fatalf("ResolveGraphBacktracking: %v", err)
	}
	want := map[string]string{"app": "1.0.0", "plugin": "1.0.0", "shared": "1.5.0"}
	for name, version := range want {
		pkg, ok := resolved.Packages[name]
		if !ok {
			t.Errorf("missing %s", name)
			continue
		}
		if pkg.Version != version {
			t.Errorf("%s = %s, want %s", name, pkg.Version, version)
		}
	}
}

func TestResolveGraphBacktrackingDeterministic(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app": {
				"1.0.0": entry(map[string]string{"b": "^1.0.0", "c": "^1.0.0"}),
				"2.0.0": entry(map[string]string{"b": "^2.0.0", "c": "^1.0.0"}),
			},
			"b": {
				"1.0.0": entry(nil),
				"2.0.0": entry(nil),
			},
			"c": {
				"1.0.0": entry(map[string]string{"b": "^1.0.0"}),
				"1.1.0": entry(map[string]string{"b": "^1.0.0"}),
			},
		},
	}
	roots := map[string]string{"app": "*"}

	first, err := index.ResolveGraphBacktracking(roots)
	if err != nil {
		t.Fatalf("first resolution: %v", err)
	}
	second, err := index.ResolveGraphBacktracking(roots)
	if err != nil {
		t.Fatalf("second resolution: %v", err)
	}
	if len(first.Packages) != len(second.Packages) {
		t.Fatalf("nondeterministic size: %d vs %d", len(first.Packages), len(second.Packages))
	}
	for name, pkg := range first.Packages {
		if second.Packages[name].Version != pkg.Version {
			t.Errorf("nondeterministic %s: %s vs %s", name, pkg.Version, second.Packages[name].Version)
		}
	}
	if first.Packages["app"].Version != "1.0.0" {
		t.Errorf("app = %s, want 1.0.0 after backtracking", first.Packages["app"].Version)
	}
}

func TestResolveGraphBacktrackingCycle(t *testing.T) {
	t.Run("unsatisfiable cycle", func(t *testing.T) {
		index := &Index{
			FormatVersion: 1,
			Packages: map[string]map[string]IndexEntry{
				"cycle-a": {"1.0.0": entry(map[string]string{"cycle-b": "*"})},
				"cycle-b": {"1.0.0": entry(map[string]string{"cycle-a": "*"})},
			},
		}
		_, err := index.ResolveGraphBacktracking(map[string]string{"cycle-a": "^1.0.0"})
		if !errors.Is(err, ErrDependencyCycle) {
			t.Fatalf("error = %v, want ErrDependencyCycle", err)
		}
	})

	t.Run("cycle rejected in favor of lower version", func(t *testing.T) {
		index := &Index{
			FormatVersion: 1,
			Packages: map[string]map[string]IndexEntry{
				"cycle-a": {
					"1.0.0": entry(nil),
					"2.0.0": entry(map[string]string{"cycle-b": "*"}),
				},
				"cycle-b": {"1.0.0": entry(map[string]string{"cycle-a": "*"})},
			},
		}
		resolved, err := index.ResolveGraphBacktracking(map[string]string{"cycle-a": "*"})
		if err != nil {
			t.Fatalf("ResolveGraphBacktracking: %v", err)
		}
		if got := resolved.Packages["cycle-a"].Version; got != "1.0.0" {
			t.Fatalf("cycle-a = %s, want 1.0.0", got)
		}
		if _, exists := resolved.Packages["cycle-b"]; exists {
			t.Fatalf("cycle-b should not be present in the acyclic solution")
		}
	})
}

func TestResolveGraphBacktrackingUnsatisfiable(t *testing.T) {
	t.Run("conflicting constraints", func(t *testing.T) {
		index := &Index{
			FormatVersion: 1,
			Packages: map[string]map[string]IndexEntry{
				"app":    {"2.0.0": entry(map[string]string{"shared": "^2.0.0"})},
				"plugin": {"1.0.0": entry(map[string]string{"shared": "^1.0.0"})},
				"shared": {
					"1.0.0": entry(nil),
					"2.0.0": entry(nil),
				},
			},
		}
		_, err := index.ResolveGraphBacktracking(map[string]string{"app": "*", "plugin": "*"})
		if !errors.Is(err, ErrDependencyConflict) {
			t.Fatalf("error = %v, want ErrDependencyConflict", err)
		}
	})

	t.Run("single constraint with no version", func(t *testing.T) {
		index := &Index{
			FormatVersion: 1,
			Packages: map[string]map[string]IndexEntry{
				"app": {"1.0.0": entry(nil)},
			},
		}
		_, err := index.ResolveGraphBacktracking(map[string]string{"app": "^2.0.0"})
		if !errors.Is(err, ErrNoMatchingVersion) {
			t.Fatalf("error = %v, want ErrNoMatchingVersion", err)
		}
	})
}

func TestResolveGraphBacktrackingDuplicateConstraints(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app":    {"1.0.0": entry(map[string]string{"shared": "^1.0.0"})},
			"plugin": {"1.0.0": entry(map[string]string{"shared": "^1.0.0"})},
			"shared": {
				"1.0.0": entry(nil),
				"1.2.0": entry(nil),
				"2.0.0": entry(nil),
			},
		},
	}
	resolved, err := index.ResolveGraphBacktracking(map[string]string{
		"app":    "*",
		"plugin": "*",
		"shared": "^1.0.0",
	})
	if err != nil {
		t.Fatalf("ResolveGraphBacktracking: %v", err)
	}
	if got := resolved.Packages["shared"].Version; got != "1.2.0" {
		t.Fatalf("shared = %s, want 1.2.0", got)
	}
	if len(resolved.Packages) != 3 {
		t.Fatalf("resolved %d packages, want 3", len(resolved.Packages))
	}
}

func TestResolveGraphBacktrackingStepLimit(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app": {"1.0.0": entry(map[string]string{"lib": "^1.0.0"})},
			"lib": {"1.0.0": entry(nil)},
		},
	}
	roots := map[string]string{"app": "*"}

	_, err := index.ResolveGraphBacktrackingWithOptions(roots, ResolverOptions{MaxSteps: 1})
	if !errors.Is(err, ErrResolveStepLimit) {
		t.Fatalf("error = %v, want ErrResolveStepLimit", err)
	}

	resolved, err := index.ResolveGraphBacktrackingWithOptions(roots, ResolverOptions{MaxSteps: 2})
	if err != nil {
		t.Fatalf("MaxSteps=2: %v", err)
	}
	if resolved.Packages["lib"].Version != "1.0.0" {
		t.Fatalf("lib = %s", resolved.Packages["lib"].Version)
	}

	_, err = index.ResolveGraphBacktrackingWithOptions(roots, ResolverOptions{MaxNodes: 1})
	if !errors.Is(err, ErrResolveStepLimit) {
		t.Fatalf("MaxNodes error = %v, want ErrResolveStepLimit", err)
	}
}

func TestResolveGraphBacktrackingMissingDependency(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app": {"1.0.0": entry(map[string]string{"missing": "^1.0.0"})},
		},
	}
	_, err := index.ResolveGraphBacktracking(map[string]string{"app": "*"})
	if !errors.Is(err, ErrPackageNotFound) {
		t.Fatalf("error = %v, want ErrPackageNotFound", err)
	}
}

func TestResolveGraphBacktrackingRejectsMalformedRoots(t *testing.T) {
	index := &Index{
		FormatVersion: 1,
		Packages: map[string]map[string]IndexEntry{
			"app": {"1.0.0": entry(nil)},
		},
	}
	if _, err := index.ResolveGraphBacktracking(map[string]string{"app": "not-a-range"}); !errors.Is(err, ErrInvalidConstraint) {
		t.Errorf("expected ErrInvalidConstraint, got %v", err)
	}
	if _, err := index.ResolveGraphBacktracking(map[string]string{"../evil": "^1.0.0"}); err == nil {
		t.Error("expected unsafe root name rejection")
	}
}
