package manager

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

const (
	// DefaultResolveMaxSteps bounds how many candidate assignments the
	// backtracking resolver attempts before failing. It prevents pathological
	// graphs from consuming exponential time.
	DefaultResolveMaxSteps = 100000

	// DefaultResolveMaxNodes bounds the number of packages in one candidate
	// resolution.
	DefaultResolveMaxNodes = 10000
)

var (
	// ErrResolveStepLimit is returned when a backtracking resolution exceeds
	// its configured step or node budget. It is deliberately distinct from a
	// dependency conflict: the graph may still be satisfiable, the search was
	// simply cut short.
	ErrResolveStepLimit = errors.New("nilpm: dependency resolution limit exceeded")

	// ErrResolveLimit is an alias for ErrResolveStepLimit.
	ErrResolveLimit = ErrResolveStepLimit
)

// ResolverOptions configures ResolveGraphBacktrackingWithOptions. Zero or
// negative MaxSteps/MaxNodes select the package defaults.
type ResolverOptions struct {
	MaxSteps int
	MaxNodes int
}

// ResolveOptions is an alias for ResolverOptions.
type ResolveOptions = ResolverOptions

func (o ResolverOptions) maxSteps() int {
	if o.MaxSteps > 0 {
		return o.MaxSteps
	}
	return DefaultResolveMaxSteps
}

func (o ResolverOptions) maxNodes() int {
	if o.MaxNodes > 0 {
		return o.MaxNodes
	}
	return DefaultResolveMaxNodes
}

// ResolveGraphBacktracking resolves a root requirement set with a bounded,
// deterministic backtracking search. Unlike ResolveGraph's single fixed-point
// pass, it can reject a high version of a parent package and retry a lower one
// when that parent's transitive constraints conflict with the rest of the
// graph. Candidates are tried highest-first; package and dependency names are
// visited in sorted order.
func (idx *Index) ResolveGraphBacktracking(requirements map[string]string, options ...ResolverOptions) (*Resolution, error) {
	opts := ResolverOptions{}
	if len(options) > 0 {
		opts = options[0]
	}
	return idx.ResolveGraphBacktrackingWithOptions(requirements, opts)
}

// ResolveGraphBacktrackingWithOptions is ResolveGraphBacktracking with explicit
// search bounds.
func (idx *Index) ResolveGraphBacktrackingWithOptions(requirements map[string]string, opts ResolverOptions) (*Resolution, error) {
	if idx == nil {
		return nil, fmt.Errorf("%w: nil index", ErrInvalidIndex)
	}

	roots := make([]rootRequirement, 0, len(requirements))
	for name, raw := range requirements {
		if err := ValidatePackageName(name); err != nil {
			return nil, err
		}
		constraint, err := ParseConstraint(raw)
		if err != nil {
			return nil, fmt.Errorf("root %s: %w", name, err)
		}
		roots = append(roots, rootRequirement{name: name, constraint: constraint})
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].name < roots[j].name })

	state := &solverState{
		assigned: make(map[string]ResolvedPackage),
		reqs:     make(map[string]map[string]Constraint),
	}
	for _, root := range roots {
		addIncoming(state.reqs, root.name, rootConstraintSource, root.constraint)
	}

	solver := &backtrackingSolver{
		idx:      idx,
		maxSteps: opts.maxSteps(),
		maxNodes: opts.maxNodes(),
	}
	if solver.solve(state) {
		return &Resolution{Packages: solver.solution}, nil
	}
	if solver.fatal != nil {
		return nil, solver.fatal
	}
	return nil, solver.failure()
}

type solverState struct {
	assigned map[string]ResolvedPackage
	reqs     map[string]map[string]Constraint
}

func (s *solverState) clone() *solverState {
	out := &solverState{
		assigned: make(map[string]ResolvedPackage, len(s.assigned)),
		reqs:     make(map[string]map[string]Constraint, len(s.reqs)),
	}
	for name, pkg := range s.assigned {
		out.assigned[name] = pkg
	}
	for name, sources := range s.reqs {
		copied := make(map[string]Constraint, len(sources))
		for source, constraint := range sources {
			copied[source] = constraint
		}
		out.reqs[name] = copied
	}
	return out
}

type backtrackingSolver struct {
	idx      *Index
	maxSteps int
	maxNodes int

	steps    int
	solution map[string]ResolvedPackage

	// fatal ends the whole search (budget or malformed index). The other
	// fields remember representative failures so an exhausted search can
	// report why it failed with useful sentinels.
	fatal       error
	sawConflict error
	sawNoMatch  error
	sawMissing  error
	sawCycle    error
}

func (s *backtrackingSolver) solve(state *solverState) bool {
	if s.fatal != nil {
		return false
	}
	if len(state.assigned) > s.maxNodes {
		s.fatal = fmt.Errorf("%w: more than %d packages selected", ErrResolveStepLimit, s.maxNodes)
		return false
	}

	for name, pkg := range state.assigned {
		sources := state.reqs[name]
		if len(sources) == 0 {
			s.sawConflict = fmt.Errorf("%w: %s was selected without a requirement", ErrDependencyConflict, name)
			return false
		}
		version, err := ParseVersion(pkg.Version)
		if err != nil {
			s.fatal = fmt.Errorf("%w: selected %s@%s: %v", ErrInvalidIndex, name, pkg.Version, err)
			return false
		}
		for _, constraint := range sources {
			if !constraint.Matches(version) {
				s.sawConflict = fmt.Errorf("%w: %s@%s does not satisfy %s",
					ErrDependencyConflict, name, pkg.Version, constraintTexts(sources))
				return false
			}
		}
	}

	next := s.nextOpen(state)
	if next == "" {
		s.solution = state.assigned
		return true
	}

	constraints := sortedConstraints(state.reqs[next])
	candidates, err := s.candidates(next, constraints)
	if err != nil {
		if errors.Is(err, ErrPackageNotFound) {
			s.sawMissing = err
			return false
		}
		s.fatal = err
		return false
	}
	if len(candidates) == 0 {
		s.recordNoCandidate(next, constraints)
		return false
	}

	for _, candidate := range candidates {
		if s.fatal != nil {
			return false
		}
		s.steps++
		if s.steps > s.maxSteps {
			s.fatal = fmt.Errorf("%w: more than %d candidate assignments", ErrResolveStepLimit, s.maxSteps)
			return false
		}

		branch := state.clone()
		resolved := ResolvedPackage{
			Name:    next,
			Version: candidate.raw,
			Entry:   candidate.entry,
		}
		branch.assigned[next] = resolved
		if err := s.addDependencies(branch, resolved); err != nil {
			s.fatal = err
			return false
		}

		if err := detectDependencyCycle(branch.assigned); err != nil {
			s.sawCycle = err
			continue
		}
		if s.solve(branch) {
			return true
		}
	}
	return false
}

func (s *backtrackingSolver) nextOpen(state *solverState) string {
	best := ""
	for name := range state.reqs {
		if _, assigned := state.assigned[name]; assigned {
			continue
		}
		if best == "" || name < best {
			best = name
		}
	}
	return best
}

func (s *backtrackingSolver) candidates(name string, constraints []Constraint) ([]indexedVersion, error) {
	versions, err := s.idx.sortedVersions(name)
	if err != nil {
		return nil, err
	}

	matches := make([]indexedVersion, 0, len(versions))
	for _, candidate := range versions {
		if candidate.entry.Yanked {
			continue
		}
		ok := true
		for _, constraint := range constraints {
			if !constraint.Matches(candidate.version) {
				ok = false
				break
			}
		}
		if ok {
			matches = append(matches, candidate)
		}
	}

	// Highest precedence first, with a deterministic raw-string tiebreak. This
	// mirrors the selection preference used by Resolve/selectAll.
	sort.SliceStable(matches, func(i, j int) bool {
		cmp := compareVersionForSelection(matches[i].version, matches[j].version)
		if cmp != 0 {
			return cmp > 0
		}
		return matches[i].raw < matches[j].raw
	})
	return matches, nil
}

func (s *backtrackingSolver) addDependencies(state *solverState, pkg ResolvedPackage) error {
	deps := make([]string, 0, len(pkg.Entry.Dependencies))
	for depName := range pkg.Entry.Dependencies {
		deps = append(deps, depName)
	}
	sort.Strings(deps)

	for _, depName := range deps {
		if err := ValidatePackageName(depName); err != nil {
			return fmt.Errorf("%s@%s dependency: %w", pkg.Name, pkg.Version, err)
		}
		constraint, err := ParseConstraint(pkg.Entry.Dependencies[depName])
		if err != nil {
			return fmt.Errorf("%s@%s dependency %s: %w", pkg.Name, pkg.Version, depName, err)
		}
		addIncoming(state.reqs, depName, pkg.Name, constraint)
	}
	return nil
}

func (s *backtrackingSolver) recordNoCandidate(name string, constraints []Constraint) {
	if len(constraints) == 1 {
		// Treat a missing version as a conflict too so callers can use a
		// single sentinel for unsatisfiable graphs while still getting the
		// more specific ErrNoMatchingVersion.
		s.sawNoMatch = fmt.Errorf("%w: %w: %s@%s",
			ErrDependencyConflict, ErrNoMatchingVersion, name, constraints[0].String())
		return
	}
	s.sawConflict = fmt.Errorf("%w: %s cannot satisfy %s",
		ErrDependencyConflict, name, constraintSliceTexts(constraints))
}

func (s *backtrackingSolver) failure() error {
	var errs []error
	for _, err := range []error{s.sawConflict, s.sawNoMatch, s.sawMissing, s.sawCycle} {
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return fmt.Errorf("%w: no solution", ErrDependencyConflict)
	}
	return errors.Join(errs...)
}

func constraintTexts(sources map[string]Constraint) string {
	constraints := sortedConstraints(sources)
	parts := make([]string, 0, len(constraints))
	for _, constraint := range constraints {
		parts = append(parts, constraint.String())
	}
	sort.Strings(parts)
	return strings.Join(parts, " and ")
}

// constraintTexts already accepts a source map; this helper mirrors it for a
// plain slice so error rendering stays consistent.
func constraintSliceTexts(constraints []Constraint) string {
	parts := make([]string, 0, len(constraints))
	for _, constraint := range constraints {
		parts = append(parts, constraint.String())
	}
	sort.Strings(parts)
	return strings.Join(parts, " and ")
}
