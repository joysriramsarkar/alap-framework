package manager

import (
	"errors"
	"testing"
)

func mustParseVersion(t *testing.T, value string) Version {
	t.Helper()
	version, err := ParseVersion(value)
	if err != nil {
		t.Fatalf("ParseVersion(%q): %v", value, err)
	}
	return version
}

func TestParseVersionStrict(t *testing.T) {
	valid := map[string]Version{
		"1.2.3":                 {Major: 1, Minor: 2, Patch: 3},
		"v1.2.3":                {Major: 1, Minor: 2, Patch: 3},
		"0.0.0":                 {},
		"1.2.3-alpha.1":         {Major: 1, Minor: 2, Patch: 3, Prerelease: "alpha.1"},
		"1.2.3+build.5":         {Major: 1, Minor: 2, Patch: 3, Build: "build.5"},
		"1.2.3-alpha.1+build.5": {Major: 1, Minor: 2, Patch: 3, Prerelease: "alpha.1", Build: "build.5"},
	}
	for input, want := range valid {
		got, err := ParseVersion(input)
		if err != nil {
			t.Fatalf("ParseVersion(%q): %v", input, err)
		}
		if got != want {
			t.Errorf("ParseVersion(%q) = %#v, want %#v", input, got, want)
		}
	}

	invalid := []string{
		"",
		"v",
		"1",
		"1.2",
		"1.2.3.4",
		"01.2.3",
		"1.02.3",
		"1.2.03",
		"1.2.3-",
		"1.2.3+",
		"1.2.3-alpha..1",
		"1.2.3-alpha_1",
		"1.2.3+meta_1",
		"1.2.3-01",
		"1.2.3+build..1",
		"1.2.3-α",
	}
	for _, input := range invalid {
		if _, err := ParseVersion(input); err == nil {
			t.Errorf("ParseVersion(%q) unexpectedly succeeded", input)
		}
	}
}

func TestVersionComparePrereleaseOrdering(t *testing.T) {
	ordered := []string{
		"1.0.0-alpha",
		"1.0.0-alpha.1",
		"1.0.0-alpha.beta",
		"1.0.0-beta",
		"1.0.0-beta.2",
		"1.0.0-beta.11",
		"1.0.0-rc.1",
		"1.0.0",
	}
	for i := 0; i < len(ordered); i++ {
		for j := 0; j < len(ordered); j++ {
			got := mustParseVersion(t, ordered[i]).Compare(mustParseVersion(t, ordered[j]))
			want := compareInt(i, j)
			if got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", ordered[i], ordered[j], got, want)
			}
		}
	}

	plain := mustParseVersion(t, "1.0.0")
	withBuildA := mustParseVersion(t, "1.0.0+001")
	withBuildB := mustParseVersion(t, "1.0.0+zzz")
	if plain.Compare(withBuildA) != 0 || withBuildA.Compare(withBuildB) != 0 {
		t.Errorf("build metadata must not affect precedence")
	}
	if plain.String() != "1.0.0" || withBuildA.String() != "1.0.0+001" {
		t.Errorf("String did not preserve build metadata: %q %q", plain.String(), withBuildA.String())
	}
}

func TestConstraintMatching(t *testing.T) {
	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		{"^1.2.3", "1.2.3", true},
		{"^1.2.3", "1.9.9", true},
		{"^1.2.3", "2.0.0", false},
		{"^1.2.3", "1.2.2", false},

		{"^0.2.3", "0.2.9", true},
		{"^0.2.3", "0.3.0", false},
		{"^0.0.3", "0.0.3", true},
		{"^0.0.3", "0.0.4", false},
		{"^0.0", "0.0.9", true},
		{"^0.0", "0.1.0", false},
		{"^0", "0.9.9", true},
		{"^0", "1.0.0", false},

		{"~1.2.3", "1.2.9", true},
		{"~1.2.3", "1.3.0", false},
		{"~1.2", "1.2.99", true},
		{"~1", "1.9.0", true},
		{"~1", "2.0.0", false},

		{">=1.2.0 <2.0.0", "1.5.0", true},
		{">=1.2.0 <2.0.0", "2.0.0", false},
		{">1.2.3", "1.2.3", false},
		{">1.2.3", "1.2.4", true},
		{"<=2.0.0", "2.0.0", true},
		{"<2.0.0", "1.9.9", true},

		{"1.x", "1.5.0", true},
		{"1.x", "2.0.0", false},
		{"1.2.x", "1.2.9", true},
		{"1.2.x", "1.3.0", false},
		{"1.2.*", "1.2.1", true},
		{"*", "1.0.0", true},

		{"1.x || >=3.0.0", "1.1.0", true},
		{"1.x || >=3.0.0", "3.1.0", true},
		{"1.x || >=3.0.0", "2.5.0", false},

		{"1.2.3", "1.2.3+build.7", true},
		{"=1.2.3", "1.2.3", true},

		{">=1.0.0-alpha <1.0.0", "1.0.0-beta", true},
		{"^1.0.0", "1.1.0-beta", false},
		{"1.0.0-beta", "1.0.0-beta", true},
		{"1.2.3-alpha.x", "1.2.3-alpha.x", true},
		{"1.2.3+build.x", "1.2.3+build.x", true},
		{"~1.2.3-beta.1", "1.2.3-beta.2", true},
		{"~1.2.3-beta.1", "1.2.4-beta.2", false},
	}

	for _, tc := range cases {
		constraint, err := ParseConstraint(tc.constraint)
		if err != nil {
			t.Fatalf("ParseConstraint(%q): %v", tc.constraint, err)
		}
		got := constraint.Matches(mustParseVersion(t, tc.version))
		if got != tc.want {
			t.Errorf("%q matches %q = %v, want %v", tc.constraint, tc.version, got, tc.want)
		}
	}
}

func TestConstraintRejectsMalformed(t *testing.T) {
	invalid := []string{
		"",
		"abc",
		"^",
		">=",
		">=1.2",
		"1.2.3.4",
		"1.x.3",
		"||",
		"1.x ||",
		"~>1.2.3",
		">=1.2.3 || || <2.0.0",
		"01.2.3",
	}
	for _, input := range invalid {
		if _, err := ParseConstraint(input); err == nil {
			t.Errorf("ParseConstraint(%q) unexpectedly succeeded", input)
		}
	}
}

func TestSelectHighestVersion(t *testing.T) {
	versions := []string{
		"1.0.0",
		"1.2.0",
		"1.10.0",
		"2.0.0-alpha.1",
		"2.0.0",
		"2.0.0+build.9",
		"1.2.0+abc",
	}

	cases := map[string]string{
		"^1.0.0":          "1.10.0",
		">=1.0.0 <2.0.0":  "1.10.0",
		"*":               "2.0.0",
		">=2.0.0-alpha.1": "2.0.0",
		"2.0.0":           "2.0.0",
		"1.2.0":           "1.2.0",
		">=1.2.0 <1.3.0":  "1.2.0",
	}
	for constraint, want := range cases {
		got, err := SelectHighestString(versions, constraint)
		if err != nil {
			t.Fatalf("SelectHighestString(%q): %v", constraint, err)
		}
		if got != want {
			t.Errorf("SelectHighestString(%q) = %q, want %q", constraint, got, want)
		}
	}

	if _, err := SelectHighestString(versions, ">=3.0.0"); !errors.Is(err, ErrNoMatchingVersion) {
		t.Errorf("expected ErrNoMatchingVersion, got %v", err)
	}
	if _, err := SelectHighestString(versions, "not-a-constraint"); !errors.Is(err, ErrInvalidConstraint) {
		t.Errorf("expected ErrInvalidConstraint, got %v", err)
	}
	if _, err := SelectHighestString([]string{"1.0.0", "bad"}, "*"); !errors.Is(err, ErrInvalidVersion) {
		t.Errorf("expected ErrInvalidVersion for malformed list, got %v", err)
	}
}

func TestSortVersions(t *testing.T) {
	versions := []Version{
		mustParseVersion(t, "2.0.0"),
		mustParseVersion(t, "1.0.0-beta"),
		mustParseVersion(t, "1.0.0"),
		mustParseVersion(t, "1.0.0-alpha"),
	}
	SortVersions(versions)
	want := []string{"1.0.0-alpha", "1.0.0-beta", "1.0.0", "2.0.0"}
	for i, version := range versions {
		if version.String() != want[i] {
			t.Errorf("sorted[%d] = %s, want %s", i, version, want[i])
		}
	}
}

func TestMatchesConstraintCompatibility(t *testing.T) {
	version := mustParseVersion(t, "1.2.3")
	if !version.MatchesConstraint("") || !version.MatchesConstraint("latest") {
		t.Errorf("empty and latest constraints should match for compatibility")
	}
	if version.MatchesConstraint("garbage") {
		t.Errorf("malformed constraint must return false from compatibility predicate")
	}
}
