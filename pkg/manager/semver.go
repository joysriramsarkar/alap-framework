// Package manager implements semantic versioning and package dependency
// resolution for NilPM.
package manager

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

var (
	// ErrInvalidVersion is returned when a string is not a strict semantic
	// version.
	ErrInvalidVersion = errors.New("nilpm: invalid semantic version")

	// ErrInvalidConstraint is returned when a version constraint cannot be
	// parsed. Constraints are never silently treated as "match anything".
	ErrInvalidConstraint = errors.New("nilpm: invalid version constraint")

	// ErrNoMatchingVersion is returned when no available version satisfies a
	// constraint.
	ErrNoMatchingVersion = errors.New("nilpm: no version satisfies constraint")
)

// Version represents a parsed Semantic Version 2.0.0 value. Build metadata is
// retained for formatting but is ignored by Compare, as required by the SemVer
// specification.
type Version struct {
	Major      int
	Minor      int
	Patch      int
	Prerelease string
	Build      string
}

// ParseVersion parses a strict semantic version: MAJOR.MINOR.PATCH with an
// optional -PRERELEASE and +BUILD suffix. Leading zeroes in numeric core or
// numeric prerelease identifiers are rejected. A single leading "v" is accepted
// for convenience, matching common lockfile output.
func ParseVersion(input string) (Version, error) {
	original := input
	s := strings.TrimSpace(input)
	if s == "" {
		return Version{}, fmt.Errorf("%w: empty version", ErrInvalidVersion)
	}
	if s[0] == 'v' || s[0] == 'V' {
		s = s[1:]
	}
	if s == "" {
		return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, original)
	}

	build := ""
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		build = s[idx+1:]
		s = s[:idx]
		if build == "" {
			return Version{}, fmt.Errorf("%w: %q has an empty build suffix", ErrInvalidVersion, original)
		}
		if err := validateVersionIdentifiers(build, true); err != nil {
			return Version{}, fmt.Errorf("%w: %q: %v", ErrInvalidVersion, original, err)
		}
	}

	prerelease := ""
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		prerelease = s[idx+1:]
		s = s[:idx]
		if prerelease == "" {
			return Version{}, fmt.Errorf("%w: %q has an empty prerelease suffix", ErrInvalidVersion, original)
		}
		if err := validateVersionIdentifiers(prerelease, false); err != nil {
			return Version{}, fmt.Errorf("%w: %q: %v", ErrInvalidVersion, original, err)
		}
	}

	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("%w: %q must have exactly three numeric components", ErrInvalidVersion, original)
	}

	numbers := [3]int{}
	for i, part := range parts {
		n, err := parseCoreNumber(part)
		if err != nil {
			return Version{}, fmt.Errorf("%w: %q: %v", ErrInvalidVersion, original, err)
		}
		numbers[i] = n
	}

	return Version{
		Major:      numbers[0],
		Minor:      numbers[1],
		Patch:      numbers[2],
		Prerelease: prerelease,
		Build:      build,
	}, nil
}

func parseCoreNumber(part string) (int, error) {
	if part == "" {
		return 0, errors.New("empty numeric component")
	}
	if len(part) > 1 && part[0] == '0' {
		return 0, fmt.Errorf("numeric component %q has a leading zero", part)
	}
	for i := 0; i < len(part); i++ {
		if part[i] < '0' || part[i] > '9' {
			return 0, fmt.Errorf("%q is not numeric", part)
		}
	}
	n, err := strconv.Atoi(part)
	if err != nil {
		return 0, fmt.Errorf("numeric component %q is out of range", part)
	}
	return n, nil
}

func validateVersionIdentifiers(value string, build bool) error {
	parts := strings.Split(value, ".")
	for _, part := range parts {
		if part == "" {
			return errors.New("empty identifier")
		}
		for i := 0; i < len(part); i++ {
			c := part[i]
			if (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '-' {
				continue
			}
			return fmt.Errorf("identifier %q contains invalid character %q", part, c)
		}
		if !build && isNumericIdentifier(part) && len(part) > 1 && part[0] == '0' {
			return fmt.Errorf("numeric prerelease identifier %q has a leading zero", part)
		}
	}
	return nil
}

func isNumericIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// String returns the canonical semver representation, including prerelease and
// build suffixes when present.
func (v Version) String() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d.%d.%d", v.Major, v.Minor, v.Patch)
	if v.Prerelease != "" {
		sb.WriteByte('-')
		sb.WriteString(v.Prerelease)
	}
	if v.Build != "" {
		sb.WriteByte('+')
		sb.WriteString(v.Build)
	}
	return sb.String()
}

// IsPrerelease reports whether v has a prerelease suffix.
func (v Version) IsPrerelease() bool { return v.Prerelease != "" }

// Compare returns -1 if v < other, 0 if v == other, and 1 if v > other. Build
// metadata is ignored, as required by SemVer precedence rules.
func (v Version) Compare(other Version) int {
	if v.Major != other.Major {
		return compareInt(v.Major, other.Major)
	}
	if v.Minor != other.Minor {
		return compareInt(v.Minor, other.Minor)
	}
	if v.Patch != other.Patch {
		return compareInt(v.Patch, other.Patch)
	}
	return comparePrerelease(v.Prerelease, other.Prerelease)
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

func comparePrerelease(a, b string) int {
	if a == "" && b == "" {
		return 0
	}
	// A version without a prerelease has higher precedence than one with a
	// prerelease.
	if a == "" {
		return 1
	}
	if b == "" {
		return -1
	}

	aParts := strings.Split(a, ".")
	bParts := strings.Split(b, ".")
	limit := len(aParts)
	if len(bParts) < limit {
		limit = len(bParts)
	}
	for i := 0; i < limit; i++ {
		cmp := comparePrereleaseIdentifier(aParts[i], bParts[i])
		if cmp != 0 {
			return cmp
		}
	}
	switch {
	case len(aParts) < len(bParts):
		return -1
	case len(aParts) > len(bParts):
		return 1
	default:
		return 0
	}
}

func comparePrereleaseIdentifier(a, b string) int {
	aNumeric := isNumericIdentifier(a)
	bNumeric := isNumericIdentifier(b)
	switch {
	case aNumeric && bNumeric:
		// Numeric identifiers have no leading zeroes, so length is the most
		// significant comparison and avoids integer overflow.
		if len(a) != len(b) {
			return compareInt(len(a), len(b))
		}
		return strings.Compare(a, b)
	case aNumeric:
		return -1
	case bNumeric:
		return 1
	default:
		return strings.Compare(a, b)
	}
}

// SortVersions sorts versions in ascending SemVer precedence order. Build
// metadata is used only as a deterministic tie-breaker.
func SortVersions(versions []Version) {
	sort.SliceStable(versions, func(i, j int) bool {
		cmp := versions[i].Compare(versions[j])
		if cmp != 0 {
			return cmp < 0
		}
		return versions[i].Build < versions[j].Build
	})
}

// constraintComparator is one operator/version pair inside a constraint group.
type constraintComparator struct {
	op      string
	version Version
	any     bool
}

func (c constraintComparator) matches(v Version) bool {
	if c.any {
		return true
	}
	cmp := v.Compare(c.version)
	switch c.op {
	case "=":
		return cmp == 0
	case ">=":
		return cmp >= 0
	case ">":
		return cmp > 0
	case "<=":
		return cmp <= 0
	case "<":
		return cmp < 0
	default:
		return false
	}
}

// Constraint is a parsed version constraint. A constraint is a disjunction
// ("||") of conjunction groups. Inside one group every comparator must match.
type Constraint struct {
	groups [][]constraintComparator
	raw    string
}

// String returns the original constraint text.
func (c Constraint) String() string { return c.raw }

// IsZero reports whether c is an unparsed zero constraint.
func (c Constraint) IsZero() bool { return len(c.groups) == 0 }

// ParseConstraint parses a NilPM version constraint. Supported forms:
//
//	1.2.3                  exact precedence match
//	=1.2.3                 exact precedence match
//	>1.2.3 >=1.2.3 <2.0.0  comparator bounds
//	^1.2.3                 >=1.2.3 <2.0.0 (and npm-style 0.x rules)
//	~1.2.3                 >=1.2.3 <1.3.0
//	1.x, 1.2.*, *          wildcard ranges
//	>=1.0.0 <2.0.0         space-separated AND
//	^1.0.0 || ^2.0.0       "||"-separated OR
//
// Malformed constraints return ErrInvalidConstraint.
func ParseConstraint(input string) (Constraint, error) {
	raw := strings.TrimSpace(input)
	if raw == "" {
		return Constraint{}, fmt.Errorf("%w: empty constraint", ErrInvalidConstraint)
	}

	constraint := Constraint{raw: raw}
	groupTexts := strings.Split(raw, "||")
	for _, groupText := range groupTexts {
		groupText = strings.TrimSpace(groupText)
		if groupText == "" {
			return Constraint{}, fmt.Errorf("%w: %q has an empty group", ErrInvalidConstraint, raw)
		}
		tokens, err := splitConstraintTokens(groupText)
		if err != nil {
			return Constraint{}, fmt.Errorf("%w: %q: %v", ErrInvalidConstraint, raw, err)
		}
		var group []constraintComparator
		for _, token := range tokens {
			comparators, err := parseConstraintToken(token)
			if err != nil {
				return Constraint{}, fmt.Errorf("%w: %q: %v", ErrInvalidConstraint, raw, err)
			}
			group = append(group, comparators...)
		}
		if len(group) == 0 {
			return Constraint{}, fmt.Errorf("%w: %q has an empty group", ErrInvalidConstraint, raw)
		}
		constraint.groups = append(constraint.groups, group)
	}
	return constraint, nil
}

func splitConstraintTokens(group string) ([]string, error) {
	fields := strings.Fields(group)
	tokens := make([]string, 0, len(fields))
	for i := 0; i < len(fields); i++ {
		field := fields[i]
		if isBareConstraintOperator(field) {
			if i+1 >= len(fields) {
				return nil, fmt.Errorf("operator %q has no version", field)
			}
			tokens = append(tokens, field+fields[i+1])
			i++
			continue
		}
		tokens = append(tokens, field)
	}
	return tokens, nil
}

func isBareConstraintOperator(s string) bool {
	switch s {
	case ">=", ">", "<=", "<", "=", "^", "~":
		return true
	default:
		return false
	}
}

func parseConstraintToken(token string) ([]constraintComparator, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, errors.New("empty token")
	}

	op := ""
	for _, candidate := range []string{">=", "<=", "^", "~", ">", "<", "="} {
		if strings.HasPrefix(token, candidate) {
			op = candidate
			token = strings.TrimSpace(token[len(candidate):])
			break
		}
	}
	if token == "" {
		return nil, errors.New("operator has no version")
	}

	switch op {
	case "^":
		return caretConstraint(token)
	case "~":
		return tildeConstraint(token)
	case ">", ">=", "<", "<=":
		version, err := ParseVersion(token)
		if err != nil {
			return nil, err
		}
		return []constraintComparator{{op: op, version: version}}, nil
	case "=":
		version, err := ParseVersion(token)
		if err != nil {
			return nil, err
		}
		return []constraintComparator{{op: "=", version: version}}, nil
	}

	// No explicit operator.
	if strings.ContainsAny(token, "-+") {
		// A prerelease/build suffix may contain dots and "x" identifiers; route
		// the whole token through strict version parsing before wildcard
		// detection.
		version, err := ParseVersion(token)
		if err != nil {
			return nil, err
		}
		return []constraintComparator{{op: "=", version: version}}, nil
	}
	if isAnyPlaceholder(token) {
		return []constraintComparator{{any: true}}, nil
	}
	if constraintHasWildcard(token) {
		return wildcardConstraint(token)
	}
	if countConstraintComponents(token) < 3 {
		return partialWildcardConstraint(token)
	}
	version, err := ParseVersion(token)
	if err != nil {
		return nil, err
	}
	return []constraintComparator{{op: "=", version: version}}, nil
}

func isAnyPlaceholder(token string) bool {
	switch token {
	case "*", "x", "X":
		return true
	default:
		return false
	}
}

func isWildcardComponent(s string) bool {
	return s == "*" || s == "x" || s == "X"
}

func constraintHasWildcard(token string) bool {
	for _, part := range strings.Split(token, ".") {
		if isWildcardComponent(part) {
			return true
		}
	}
	return false
}

func countConstraintComponents(token string) int {
	if token == "" {
		return 0
	}
	return len(strings.Split(token, "."))
}

func wildcardConstraint(token string) ([]constraintComparator, error) {
	parts := strings.Split(token, ".")
	if len(parts) > 3 {
		return nil, fmt.Errorf("%q has too many components", token)
	}

	numbers := make([]int, 0, 3)
	wildcardAt := -1
	for i, part := range parts {
		if isWildcardComponent(part) {
			if wildcardAt < 0 {
				wildcardAt = i
			}
			continue
		}
		if wildcardAt >= 0 {
			return nil, fmt.Errorf("%q has a numeric component after a wildcard", token)
		}
		n, err := parseCoreNumber(part)
		if err != nil {
			return nil, err
		}
		numbers = append(numbers, n)
	}

	if wildcardAt < 0 {
		return nil, fmt.Errorf("%q has no wildcard", token)
	}
	return wildcardRange(numbers, wildcardAt)
}

func partialWildcardConstraint(token string) ([]constraintComparator, error) {
	parts := strings.Split(token, ".")
	if len(parts) == 0 || len(parts) > 2 {
		return nil, fmt.Errorf("%q is not a complete version", token)
	}
	numbers := make([]int, 0, len(parts))
	for _, part := range parts {
		n, err := parseCoreNumber(part)
		if err != nil {
			return nil, err
		}
		numbers = append(numbers, n)
	}
	return wildcardRange(numbers, len(numbers))
}

// wildcardRange builds the lower/upper bound pair for a wildcard. wildcardAt is
// the index of the first wildcard component; a value of len(numbers) means the
// token was a partial numeric version such as "1" or "1.2".
func wildcardRange(numbers []int, wildcardAt int) ([]constraintComparator, error) {
	lower := Version{}
	for i := 0; i < len(numbers) && i < 3; i++ {
		switch i {
		case 0:
			lower.Major = numbers[i]
		case 1:
			lower.Minor = numbers[i]
		case 2:
			lower.Patch = numbers[i]
		}
	}

	switch wildcardAt {
	case 0:
		return []constraintComparator{{any: true}}, nil
	case 1:
		upper := Version{Major: lower.Major + 1}
		return []constraintComparator{
			{op: ">=", version: lower},
			{op: "<", version: upper},
		}, nil
	case 2:
		upper := Version{Major: lower.Major, Minor: lower.Minor + 1}
		return []constraintComparator{
			{op: ">=", version: lower},
			{op: "<", version: upper},
		}, nil
	default:
		return nil, errors.New("wildcard is not in a supported position")
	}
}

func caretConstraint(token string) ([]constraintComparator, error) {
	base, precision, err := parsePartialVersion(token)
	if err != nil {
		return nil, err
	}
	upper := Version{}
	switch {
	case base.Major > 0 || precision == 1:
		upper = Version{Major: base.Major + 1}
	case base.Minor > 0 || precision == 2:
		upper = Version{Major: base.Major, Minor: base.Minor + 1}
	default:
		upper = Version{Major: base.Major, Minor: base.Minor, Patch: base.Patch + 1}
	}
	return []constraintComparator{
		{op: ">=", version: base},
		{op: "<", version: upper},
	}, nil
}

func tildeConstraint(token string) ([]constraintComparator, error) {
	base, precision, err := parsePartialVersion(token)
	if err != nil {
		return nil, err
	}
	var upper Version
	if precision >= 2 {
		upper = Version{Major: base.Major, Minor: base.Minor + 1}
	} else {
		upper = Version{Major: base.Major + 1}
	}
	return []constraintComparator{
		{op: ">=", version: base},
		{op: "<", version: upper},
	}, nil
}

// parsePartialVersion parses "1", "1.2", or a full version and reports how many
// numeric components were present.
func parsePartialVersion(token string) (Version, int, error) {
	if strings.ContainsAny(token, "-+") {
		// A full version may carry prerelease and build metadata. Their dots
		// must not be mistaken for additional core components.
		version, err := ParseVersion(token)
		if err != nil {
			return Version{}, 0, fmt.Errorf("%q is not a valid partial version: %v", token, err)
		}
		return version, 3, nil
	}
	parts := strings.Split(token, ".")
	if len(parts) == 0 || len(parts) > 3 {
		return Version{}, 0, fmt.Errorf("%q is not a valid partial version", token)
	}
	if len(parts) == 3 {
		version, err := ParseVersion(token)
		if err != nil {
			return Version{}, 0, err
		}
		return version, 3, nil
	}
	numbers := [3]int{}
	for i, part := range parts {
		n, err := parseCoreNumber(part)
		if err != nil {
			return Version{}, 0, err
		}
		numbers[i] = n
	}
	return Version{Major: numbers[0], Minor: numbers[1], Patch: numbers[2]}, len(parts), nil
}

// Matches reports whether v satisfies the constraint.
func (c Constraint) Matches(v Version) bool {
	if len(c.groups) == 0 {
		return false
	}
	for _, group := range c.groups {
		if constraintGroupMatches(group, v) {
			return true
		}
	}
	return false
}

func constraintGroupMatches(group []constraintComparator, v Version) bool {
	prereleaseAllowed := v.Prerelease == ""
	for _, comparator := range group {
		if !comparator.matches(v) {
			return false
		}
		if !comparator.any && comparator.version.Prerelease != "" &&
			comparator.version.Major == v.Major &&
			comparator.version.Minor == v.Minor &&
			comparator.version.Patch == v.Patch {
			prereleaseAllowed = true
		}
	}
	return prereleaseAllowed
}

// Select returns the highest version that satisfies the constraint. The second
// return value is false when no version matches. Ties caused by build metadata
// are broken deterministically: a version without build metadata wins,
// otherwise the lexicographically smaller build string wins.
func (c Constraint) Select(versions []Version) (Version, bool) {
	var best Version
	found := false
	for _, version := range versions {
		if !c.Matches(version) {
			continue
		}
		if !found {
			best = version
			found = true
			continue
		}
		cmp := compareVersionForSelection(version, best)
		if cmp > 0 {
			best = version
		}
	}
	return best, found
}

// compareVersionForSelection orders versions for resolution: SemVer precedence
// first, then a deterministic build-metadata rule. A version without build
// metadata wins; otherwise the lexicographically smaller build string wins.
func compareVersionForSelection(a, b Version) int {
	if cmp := a.Compare(b); cmp != 0 {
		return cmp
	}
	switch {
	case a.Build == "" && b.Build == "":
		return 0
	case a.Build == "":
		return 1
	case b.Build == "":
		return -1
	case a.Build < b.Build:
		return 1
	case a.Build > b.Build:
		return -1
	default:
		return 0
	}
}

// MatchConstraint reports whether v satisfies the constraint string. It is the
// compatibility entry point used by the existing manager. Because callers of
// this helper historically used it as a predicate, malformed constraints return
// false instead of panicking.
func (v Version) MatchesConstraint(constraint string) bool {
	trimmed := strings.TrimSpace(constraint)
	if trimmed == "" || strings.EqualFold(trimmed, "latest") {
		return true
	}
	parsed, err := ParseConstraint(trimmed)
	if err != nil {
		return false
	}
	return parsed.Matches(v)
}

// SelectHighest returns the highest version from versions that satisfies the
// constraint. A malformed constraint returns ErrInvalidConstraint; no match
// returns ErrNoMatchingVersion.
func SelectHighest(versions []Version, constraint string) (Version, error) {
	parsed, err := ParseConstraint(constraint)
	if err != nil {
		return Version{}, err
	}
	best, ok := parsed.Select(versions)
	if !ok {
		return Version{}, fmt.Errorf("%w: %q", ErrNoMatchingVersion, constraint)
	}
	return best, nil
}

// SelectHighestString is the string-keyed form of SelectHighest. Every input
// version must be valid semver; a malformed input fails closed. The returned
// string is the original spelling of the winning version.
func SelectHighestString(versions []string, constraint string) (string, error) {
	parsedConstraint, err := ParseConstraint(constraint)
	if err != nil {
		return "", err
	}
	type candidate struct {
		raw     string
		version Version
	}
	candidates := make([]candidate, 0, len(versions))
	for _, raw := range versions {
		version, err := ParseVersion(raw)
		if err != nil {
			return "", err
		}
		candidates = append(candidates, candidate{raw: raw, version: version})
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		cmp := candidates[i].version.Compare(candidates[j].version)
		if cmp != 0 {
			return cmp < 0
		}
		return candidates[i].raw < candidates[j].raw
	})
	var best *candidate
	for i := range candidates {
		if !parsedConstraint.Matches(candidates[i].version) {
			continue
		}
		if best == nil {
			best = &candidates[i]
			continue
		}
		cmp := compareVersionForSelection(candidates[i].version, best.version)
		if cmp > 0 {
			best = &candidates[i]
			continue
		}
		if cmp == 0 && candidates[i].raw < best.raw {
			best = &candidates[i]
		}
	}
	if best == nil {
		return "", fmt.Errorf("%w: %q", ErrNoMatchingVersion, constraint)
	}
	return best.raw, nil
}
