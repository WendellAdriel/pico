package version

import (
	"errors"
	"strconv"
	"strings"
)

// Constraint is composer/semver's ConstraintInterface.
type Constraint interface {
	// Matches reports whether the two constraints have versions in common.
	Matches(provider Constraint) bool
	String() string
	PrettyString() string
	SetPrettyString(pretty string)
	LowerBound() Bound
	UpperBound() Bound
	compile(other Op) compiled
}

// Op is a comparison operator.
type Op int

const (
	OpEQ Op = iota
	OpLT
	OpLE
	OpGT
	OpGE
	OpNE
)

var opStrings = [...]string{OpEQ: "==", OpLT: "<", OpLE: "<=", OpGT: ">", OpGE: ">=", OpNE: "!="}

func (o Op) String() string { return opStrings[o] }

// ParseOp reads one of Composer's operators: =, ==, <, <=, >, >=, <> or !=.
func ParseOp(operator string) (Op, error) {
	switch operator {
	case "=", "==":
		return OpEQ, nil
	case "<":
		return OpLT, nil
	case "<=":
		return OpLE, nil
	case ">":
		return OpGT, nil
	case ">=":
		return OpGE, nil
	case "<>", "!=":
		return OpNE, nil
	}
	return 0, errors.New(`Invalid operator "` + operator + `" given, expected one of: =, ==, <, <=, >, >=, <>, !=`)
}

// Single is composer/semver's Constraint: one operator and one normalized version.
type Single struct {
	op      Op
	version string
	pretty  string
}

// NewSingle builds a constraint from an operator and a normalized version.
func NewSingle(op Op, version string) *Single {
	return &Single{op: op, version: version}
}

func (c *Single) Op() Op { return c.op }

func (c *Single) Version() string { return c.version }

func (c *Single) String() string { return c.op.String() + " " + c.version }

func (c *Single) PrettyString() string { return prettyOr(c.pretty, c) }

func (c *Single) SetPrettyString(pretty string) { c.pretty = pretty }

func (c *Single) Matches(provider Constraint) bool {
	if single, ok := provider.(*Single); ok {
		return c.MatchSpecific(single, false)
	}
	return provider.Matches(c)
}

// MatchSpecific compares two single constraints. compareBranches lets dev- branches compare as versions.
func (c *Single) MatchSpecific(provider *Single, compareBranches bool) bool {
	noEqualOp := strings.ReplaceAll(c.op.String(), "=", "")
	providerNoEqualOp := strings.ReplaceAll(provider.op.String(), "=", "")

	isEqualOp := c.op == OpEQ
	isNonEqualOp := c.op == OpNE
	isProviderEqualOp := provider.op == OpEQ
	isProviderNonEqualOp := provider.op == OpNE

	if isNonEqualOp || isProviderNonEqualOp {
		if isNonEqualOp && !isProviderNonEqualOp && !isProviderEqualOp && isBranch(provider.version) {
			return false
		}
		if isProviderNonEqualOp && !isNonEqualOp && !isEqualOp && isBranch(c.version) {
			return false
		}
		if !isEqualOp && !isProviderEqualOp {
			return true
		}
		return versionCompare(provider.version, c.version, "!=", compareBranches)
	}

	if c.op != OpEQ && noEqualOp == providerNoEqualOp {
		return !isBranch(c.version) && !isBranch(provider.version)
	}

	version1, version2, op := provider.version, c.version, c.op
	if isEqualOp {
		version1, version2, op = c.version, provider.version, provider.op
	}
	if versionCompare(version1, version2, op.String(), compareBranches) {
		// require >= 1.0 and provide < 1.0 meet at 1.0, which the provided interval excludes.
		return provider.op.String() != providerNoEqualOp || c.op.String() == noEqualOp ||
			!VersionCompare(provider.version, c.version, "==")
	}
	return false
}

// versionCompare is Constraint::versionCompare: dev- branches only equal themselves unless compareBranches.
func versionCompare(a, b, operator string, compareBranches bool) bool {
	aIsBranch, bIsBranch := isBranch(a), isBranch(b)
	if operator == "!=" && (aIsBranch || bIsBranch) {
		return a != b
	}
	if aIsBranch && bIsBranch {
		return operator == "==" && a == b
	}
	if !compareBranches && (aIsBranch || bIsBranch) {
		return false
	}
	return VersionCompare(a, b, operator)
}

func (c *Single) LowerBound() Bound {
	lower, _ := c.bounds()
	return lower
}

func (c *Single) UpperBound() Bound {
	_, upper := c.bounds()
	return upper
}

func (c *Single) bounds() (lower, upper Bound) {
	if isBranch(c.version) {
		return ZeroBound(), PositiveInfinityBound()
	}
	switch c.op {
	case OpEQ:
		return Bound{c.version, true}, Bound{c.version, true}
	case OpLT:
		return ZeroBound(), Bound{c.version, false}
	case OpLE:
		return ZeroBound(), Bound{c.version, true}
	case OpGT:
		return Bound{c.version, false}, PositiveInfinityBound()
	case OpGE:
		return Bound{c.version, true}, PositiveInfinityBound()
	}
	return ZeroBound(), PositiveInfinityBound()
}

// Multi is composer/semver's MultiConstraint: constraints joined by AND (conjunctive) or OR.
type Multi struct {
	constraints []Constraint
	conjunctive bool
	pretty      string
	str         string
}

// NewMulti joins at least two constraints. Use Create to simplify fewer or mergeable constraints.
func NewMulti(constraints []Constraint, conjunctive bool) *Multi {
	if len(constraints) < 2 {
		panic("version: a Multi needs at least two constraints")
	}
	parts := make([]string, len(constraints))
	for i, constraint := range constraints {
		parts[i] = constraint.String()
	}
	separator := " || "
	if conjunctive {
		separator = " "
	}
	// Built here, not on first use: parsed constraints are cached and shared between goroutines.
	str := "[" + strings.Join(parts, separator) + "]"
	return &Multi{constraints: constraints, conjunctive: conjunctive, str: str}
}

func (c *Multi) Constraints() []Constraint { return c.constraints }

func (c *Multi) IsConjunctive() bool { return c.conjunctive }

func (c *Multi) IsDisjunctive() bool { return !c.conjunctive }

func (c *Multi) PrettyString() string { return prettyOr(c.pretty, c) }

func (c *Multi) SetPrettyString(pretty string) { c.pretty = pretty }

func (c *Multi) String() string { return c.str }

func (c *Multi) Matches(provider Constraint) bool {
	if !c.conjunctive {
		for _, constraint := range c.constraints {
			if provider.Matches(constraint) {
				return true
			}
		}
		return false
	}
	// [>1 <2] must not match [<1 || >2] through different parts of the disjunction, so iterate over it.
	if multi, ok := provider.(*Multi); ok && multi.IsDisjunctive() {
		return multi.Matches(c)
	}
	for _, constraint := range c.constraints {
		if !provider.Matches(constraint) {
			return false
		}
	}
	return true
}

func (c *Multi) LowerBound() Bound {
	lower, _ := c.bounds()
	return lower
}

func (c *Multi) UpperBound() Bound {
	_, upper := c.bounds()
	return upper
}

func (c *Multi) bounds() (lower, upper Bound) {
	for i, constraint := range c.constraints {
		if i == 0 {
			lower, upper = constraint.LowerBound(), constraint.UpperBound()
			continue
		}
		operator := "<"
		if c.conjunctive {
			operator = ">"
		}
		if candidate := constraint.LowerBound(); candidate.CompareTo(lower, operator) {
			lower = candidate
		}
		candidate := constraint.UpperBound()
		switch cmp := CompareVersions(candidate.Version, upper.Version); {
		case cmp == 0:
			// For upper bounds an inclusive bound is the higher one; CompareTo assumes lower bounds.
			if candidate.Inclusive == c.IsDisjunctive() {
				upper = candidate
			}
		case c.conjunctive && cmp == -1, !c.conjunctive && cmp == 1:
			upper = candidate
		}
	}
	return lower, upper
}

// Create is MultiConstraint::create: no constraints match all, one stays itself, and contiguous OR ranges
// such as [>= 1 < 2] || [>= 2 < 3] merge into [>= 1 < 3].
func Create(constraints []Constraint, conjunctive bool) Constraint {
	switch len(constraints) {
	case 0:
		return &MatchAll{}
	case 1:
		return constraints[0]
	}
	if !conjunctive {
		if merged, ok := mergeContiguous(constraints); ok {
			if len(merged) == 1 {
				return merged[0]
			}
			return NewMulti(merged, false)
		}
	}
	return NewMulti(constraints, conjunctive)
}

func mergeContiguous(constraints []Constraint) ([]Constraint, bool) {
	left := constraints[0]
	var merged []Constraint
	optimized := false
	for _, right := range constraints[1:] {
		if lower, upper, ok := contiguous(left, right); ok {
			optimized = true
			left = NewMulti([]Constraint{lower, upper}, true)
			continue
		}
		merged = append(merged, left)
		left = right
	}
	if !optimized {
		return nil, false
	}
	return append(merged, left), true
}

func contiguous(left, right Constraint) (lower, upper Constraint, ok bool) {
	l, lok := left.(*Multi)
	r, rok := right.(*Multi)
	if !lok || !rok || !l.conjunctive || !r.conjunctive || len(l.constraints) != 2 || len(r.constraints) != 2 {
		return nil, nil, false
	}
	left0, left1 := l.constraints[0].String(), l.constraints[1].String()
	right0, right1 := r.constraints[0].String(), r.constraints[1].String()
	if !strings.HasPrefix(left0, ">=") || left1[0] != '<' || !strings.HasPrefix(right0, ">=") || right1[0] != '<' ||
		substr(left1, 2) != substr(right0, 3) {
		return nil, nil, false
	}
	return l.constraints[0], r.constraints[1], true
}

// MatchAll is composer/semver's MatchAllConstraint, "*".
type MatchAll struct{ pretty string }

func (c *MatchAll) Matches(Constraint) bool { return true }

func (c *MatchAll) String() string { return "*" }

func (c *MatchAll) PrettyString() string { return prettyOr(c.pretty, c) }

func (c *MatchAll) SetPrettyString(pretty string) { c.pretty = pretty }

func (c *MatchAll) LowerBound() Bound { return ZeroBound() }

func (c *MatchAll) UpperBound() Bound { return PositiveInfinityBound() }

// MatchNone is composer/semver's MatchNoneConstraint, which nothing satisfies.
type MatchNone struct{ pretty string }

func (c *MatchNone) Matches(Constraint) bool { return false }

func (c *MatchNone) String() string { return "[]" }

func (c *MatchNone) PrettyString() string { return prettyOr(c.pretty, c) }

func (c *MatchNone) SetPrettyString(pretty string) { c.pretty = pretty }

func (c *MatchNone) LowerBound() Bound { return Bound{zeroVersion, false} }

func (c *MatchNone) UpperBound() Bound { return Bound{zeroVersion, false} }

const zeroVersion = "0.0.0.0-dev"

var infinityVersion = strconv.FormatInt(1<<63-1, 10) + ".0.0.0"

// Bound is one end of a constraint's range.
type Bound struct {
	Version   string
	Inclusive bool
}

func ZeroBound() Bound { return Bound{zeroVersion, true} }

func PositiveInfinityBound() Bound { return Bound{infinityVersion, false} }

func (b Bound) IsZero() bool { return b.Version == zeroVersion && b.Inclusive }

func (b Bound) IsPositiveInfinity() bool { return b.Version == infinityVersion && !b.Inclusive }

// CompareTo reports whether b is higher (">") or lower ("<") than other, both read as lower bounds.
func (b Bound) CompareTo(other Bound, operator string) bool {
	if b == other {
		return false
	}
	if compare := CompareVersions(b.Version, other.Version); compare != 0 {
		if operator == ">" {
			return compare == 1
		}
		return compare == -1
	}
	if operator == ">" {
		return other.Inclusive
	}
	return !other.Inclusive
}

func (b Bound) String() string {
	if b.Inclusive {
		return b.Version + " [inclusive]"
	}
	return b.Version + " [exclusive]"
}

func prettyOr(pretty string, c Constraint) string {
	if pretty != "" && pretty != "0" {
		return pretty
	}
	return c.String()
}

func isBranch(version string) bool { return strings.HasPrefix(version, "dev-") }

// substr is PHP's substr with a start offset: past the end it is empty.
func substr(s string, start int) string {
	if start >= len(s) {
		return ""
	}
	return s[start:]
}
