package version

import (
	"slices"
	"sync"
)

// Interval is a numeric range between a ">" or ">=" start and a "<" or "<=" end.
type Interval struct {
	Start, End *Single
}

// Branches lists dev- branch names: the names a constraint allows, or with Exclude, the ones it rejects.
// Names keep the keys PHP's array functions leave, because isSubsetOf compares them by key.
type Branches struct {
	Names   []BranchName
	Exclude bool
}

type BranchName struct {
	Key  int
	Name string
}

// Intervals is what a constraint allows: numeric ranges in order, and dev- branches.
type Intervals struct {
	Numeric  []Interval
	Branches Branches
}

var (
	fromZero              = NewSingle(OpGE, zeroVersion)
	untilPositiveInfinity = NewSingle(OpLT, infinityVersion)
)

func anyDev() Branches { return Branches{Exclude: true} }

func noDev() Branches { return Branches{} }

var (
	intervalsCache sync.Map // string -> Intervals
	compactCache   sync.Map // string -> Constraint
)

// IsSubsetOf reports whether every version candidate allows is also allowed by constraint.
func IsSubsetOf(candidate, constraint Constraint) bool {
	if _, ok := constraint.(*MatchAll); ok {
		return true
	}
	if isMatchNone(candidate) || isMatchNone(constraint) {
		return false
	}
	intersection := GetIntervals(NewMulti([]Constraint{candidate, constraint}, true))
	candidates := GetIntervals(candidate)
	if len(intersection.Numeric) != len(candidates.Numeric) {
		return false
	}
	for i, interval := range intersection.Numeric {
		if candidates.Numeric[i].Start.String() != interval.Start.String() ||
			candidates.Numeric[i].End.String() != interval.End.String() {
			return false
		}
	}
	if intersection.Branches.Exclude != candidates.Branches.Exclude ||
		len(intersection.Branches.Names) != len(candidates.Branches.Names) {
		return false
	}
	for _, name := range intersection.Branches.Names {
		index := slices.IndexFunc(candidates.Branches.Names, func(other BranchName) bool { return other.Key == name.Key })
		if index < 0 || candidates.Branches.Names[index].Name != name.Name {
			return false
		}
	}
	return true
}

// HaveIntersections reports whether some version satisfies both constraints.
func HaveIntersections(a, b Constraint) bool {
	if isMatchAll(a) || isMatchAll(b) {
		return true
	}
	if isMatchNone(a) || isMatchNone(b) {
		return false
	}
	intersection := generateIntervals(NewMulti([]Constraint{a, b}, true), true)
	return len(intersection.Numeric) > 0 || intersection.Branches.Exclude || len(intersection.Branches.Names) > 0
}

// CompactConstraint rewrites a multi constraint as the simplest constraint with the same versions.
func CompactConstraint(constraint Constraint) Constraint {
	multi, ok := constraint.(*Multi)
	if !ok {
		return constraint
	}
	key := multi.String()
	if cached, ok := compactCache.Load(key); ok {
		return cached.(Constraint)
	}
	cached, _ := compactCache.LoadOrStore(key, compact(multi))
	return cached.(Constraint)
}

func compact(constraint *Multi) Constraint {
	intervals := generateIntervals(constraint, false)
	var constraints []Constraint
	hasNumericMatchAll := false

	numeric := intervals.Numeric
	if len(numeric) == 1 && isFromZero(numeric[0].Start) && isUntilInfinity(numeric[0].End) {
		constraints = append(constraints, numeric[0].Start)
		hasNumericMatchAll = true
	} else {
		count := len(numeric)
		skipNotEqual := false
		if !intervals.Branches.Exclude && count > 1 && isFromZero(numeric[0].Start) && isUntilInfinity(numeric[count-1].End) {
			skipNotEqual = true
			for i := 0; i < count-1; i++ {
				if numeric[i].End.op != OpLT || numeric[i+1].Start.op != OpGT || numeric[i].End.version != numeric[i+1].Start.version {
					skipNotEqual = false
					break
				}
			}
		}

		var unequal []Constraint
		for i, interval := range numeric {
			if !skipNotEqual && interval.End.op == OpLT && i+1 < count {
				next := numeric[i+1]
				if interval.End.version == next.Start.version && next.Start.op == OpGT {
					if len(unequal) == 0 && !isFromZero(interval.Start) {
						unequal = append(unequal, interval.Start)
					}
					unequal = append(unequal, NewSingle(OpNE, interval.End.version))
					continue
				}
			}
			if len(unequal) > 0 {
				if !isUntilInfinity(interval.End) {
					unequal = append(unequal, interval.End)
				}
				if len(unequal) > 1 {
					constraints = append(constraints, NewMulti(unequal, true))
				} else {
					constraints = append(constraints, unequal[0])
				}
				unequal = nil
				continue
			}
			if interval.Start.version == interval.End.version && interval.Start.op == OpGE && interval.End.op == OpLE {
				constraints = append(constraints, NewSingle(OpEQ, interval.Start.version))
				continue
			}
			switch {
			case isFromZero(interval.Start):
				constraints = append(constraints, interval.End)
			case isUntilInfinity(interval.End):
				constraints = append(constraints, interval.Start)
			default:
				constraints = append(constraints, NewMulti([]Constraint{interval.Start, interval.End}, true))
			}
		}
	}

	branches := intervals.Branches
	if len(branches.Names) == 0 {
		if branches.Exclude && hasNumericMatchAll {
			return &MatchAll{}
		}
	} else {
		devConstraints := make([]Constraint, 0, len(branches.Names))
		op := OpEQ
		if branches.Exclude {
			op = OpNE
		}
		for _, branch := range branches.Names {
			devConstraints = append(devConstraints, NewSingle(op, branch.Name))
		}
		if branches.Exclude {
			if len(constraints) > 1 {
				return NewMulti(append([]Constraint{NewMulti(constraints, false)}, devConstraints...), true)
			}
			if len(constraints) == 1 && constraints[0].String() == fromZero.String() {
				if len(devConstraints) > 1 {
					return NewMulti(devConstraints, true)
				}
				return devConstraints[0]
			}
			return NewMulti(append(constraints, devConstraints...), true)
		}
		constraints = append(constraints, devConstraints...)
	}

	switch len(constraints) {
	case 0:
		return &MatchNone{}
	case 1:
		return constraints[0]
	}
	return NewMulti(constraints, false)
}

// GetIntervals returns the numeric ranges and dev- branches a constraint allows, cached per string.
func GetIntervals(constraint Constraint) Intervals {
	key := constraint.String()
	if cached, ok := intervalsCache.Load(key); ok {
		return cached.(Intervals)
	}
	cached, _ := intervalsCache.LoadOrStore(key, generateIntervals(constraint, false))
	return cached.(Intervals)
}

type border struct {
	version string
	op      Op
	start   bool
}

var opSortOrder = map[Op]int{OpGE: -3, OpLT: -2, OpGT: 2, OpLE: 3}

func generateIntervals(constraint Constraint, stopOnFirstValidInterval bool) Intervals {
	switch c := constraint.(type) {
	case *MatchAll:
		return Intervals{Numeric: []Interval{{fromZero, untilPositiveInfinity}}, Branches: anyDev()}
	case *MatchNone:
		return Intervals{}
	case *Single:
		return singleIntervals(c)
	}
	multi := constraint.(*Multi)

	numericGroups := make([][]Interval, 0, len(multi.constraints))
	branchGroups := make([]Branches, 0, len(multi.constraints))
	for _, c := range multi.constraints {
		intervals := GetIntervals(c)
		numericGroups = append(numericGroups, intervals.Numeric)
		branchGroups = append(branchGroups, intervals.Branches)
	}
	branches := combineBranches(branchGroups, multi.conjunctive)
	if len(numericGroups) == 1 {
		return Intervals{Numeric: numericGroups[0], Branches: branches}
	}

	var borders []border
	for _, group := range numericGroups {
		for _, interval := range group {
			borders = append(borders,
				border{interval.Start.version, interval.Start.op, true},
				border{interval.End.version, interval.End.op, false})
		}
	}
	slices.SortStableFunc(borders, func(a, b border) int {
		if order := CompareVersions(a.version, b.version); order != 0 {
			return order
		}
		return opSortOrder[a.op] - opSortOrder[b.op]
	})

	threshold := 1
	if multi.conjunctive {
		threshold = len(numericGroups)
	}
	var numeric []Interval
	active := 0
	var start *Single
	for _, b := range borders {
		if b.start {
			active++
		} else {
			active--
		}
		if start == nil && active >= threshold {
			start = NewSingle(b.op, b.version)
			continue
		}
		if start == nil || active >= threshold {
			continue
		}
		empty := VersionCompare(start.version, b.version, "=") &&
			((start.op == OpGT && b.op == OpLE) || (start.op == OpGE && b.op == OpLT))
		if !empty {
			numeric = append(numeric, Interval{start, NewSingle(b.op, b.version)})
			if stopOnFirstValidInterval {
				break
			}
		}
		start = nil
	}
	return Intervals{Numeric: numeric, Branches: branches}
}

// combineBranches follows PHP's array_merge, array_diff and array_intersect, including the keys they keep.
func combineBranches(groups []Branches, conjunctive bool) Branches {
	branches := noDev()
	if conjunctive {
		branches = anyDev()
	}
	for _, b := range groups {
		switch {
		case conjunctive && b.Exclude && branches.Exclude, !conjunctive && !b.Exclude && !branches.Exclude:
			branches.Names = mergeNames(branches.Names, b.Names)
		case conjunctive && b.Exclude, !conjunctive && !b.Exclude:
			branches.Names = diffNames(branches.Names, b.Names)
		case conjunctive && branches.Exclude:
			branches.Names = diffNames(b.Names, branches.Names)
			branches.Exclude = false
		case conjunctive:
			branches.Names = intersectNames(branches.Names, b.Names)
		case branches.Exclude:
			branches.Names = intersectNames(branches.Names, b.Names)
		default:
			branches.Exclude = true
			branches.Names = diffNames(b.Names, branches.Names)
		}
	}
	branches.Names = uniqueNames(branches.Names)
	return branches
}

func mergeNames(a, b []BranchName) []BranchName {
	merged := make([]BranchName, 0, len(a)+len(b))
	for _, name := range slices.Concat(a, b) {
		merged = append(merged, BranchName{len(merged), name.Name})
	}
	return merged
}

func diffNames(a, b []BranchName) []BranchName {
	var kept []BranchName
	for _, name := range a {
		if !containsName(b, name.Name) {
			kept = append(kept, name)
		}
	}
	return kept
}

func intersectNames(a, b []BranchName) []BranchName {
	var kept []BranchName
	for _, name := range a {
		if containsName(b, name.Name) {
			kept = append(kept, name)
		}
	}
	return kept
}

func uniqueNames(names []BranchName) []BranchName {
	var unique []BranchName
	for _, name := range names {
		if !containsName(unique, name.Name) {
			unique = append(unique, name)
		}
	}
	return unique
}

func containsName(names []BranchName, name string) bool {
	return slices.ContainsFunc(names, func(other BranchName) bool { return other.Name == name })
}

func singleIntervals(c *Single) Intervals {
	if isBranch(c.version) {
		switch c.op {
		case OpNE:
			return Intervals{
				Numeric:  []Interval{{fromZero, untilPositiveInfinity}},
				Branches: Branches{Names: []BranchName{{0, c.version}}, Exclude: true},
			}
		case OpEQ:
			return Intervals{Branches: Branches{Names: []BranchName{{0, c.version}}}}
		}
		return Intervals{}
	}
	switch c.op {
	case OpGT, OpGE:
		return Intervals{Numeric: []Interval{{c, untilPositiveInfinity}}}
	case OpLT, OpLE:
		if c.op == OpLT && c.version == zeroVersion {
			return Intervals{}
		}
		return Intervals{Numeric: []Interval{{fromZero, c}}}
	case OpNE:
		return Intervals{
			Numeric: []Interval{
				{fromZero, NewSingle(OpLT, c.version)},
				{NewSingle(OpGT, c.version), untilPositiveInfinity},
			},
			Branches: anyDev(),
		}
	}
	return Intervals{Numeric: []Interval{{NewSingle(OpGE, c.version), NewSingle(OpLE, c.version)}}}
}

func isFromZero(c *Single) bool { return c.String() == fromZero.String() }

func isUntilInfinity(c *Single) bool { return c.String() == untilPositiveInfinity.String() }

func isMatchAll(c Constraint) bool {
	_, ok := c.(*MatchAll)
	return ok
}

func isMatchNone(c Constraint) bool {
	_, ok := c.(*MatchNone)
	return ok
}
