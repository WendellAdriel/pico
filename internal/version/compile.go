package version

import "sync"

// compiled is the checker composer/semver's compile() turns into PHP code. always and never mark the
// "true" and "false" results that MultiConstraint folds away.
type compiled struct {
	always, never bool
	check         func(v string, branch bool) bool
}

var (
	alwaysTrue  = compiled{always: true}
	alwaysFalse = compiled{never: true}
)

func (c compiled) eval(v string, branch bool) bool {
	switch {
	case c.always:
		return true
	case c.never:
		return false
	}
	return c.check(v, branch)
}

func checker(check func(v string, branch bool) bool) compiled { return compiled{check: check} }

func (c *Single) compile(other Op) compiled {
	version := c.version
	if isBranch(version) {
		switch {
		case c.op == OpEQ && other == OpEQ:
			return checker(func(v string, b bool) bool { return b && v == version })
		case c.op == OpEQ && other == OpNE, c.op == OpNE && other == OpEQ:
			return checker(func(v string, b bool) bool { return !b || v != version })
		case c.op == OpNE && other == OpNE:
			return alwaysTrue
		case c.op == OpNE:
			return checker(func(_ string, b bool) bool { return !b })
		}
		return alwaysFalse
	}

	// The constraint's side is canonicalized once here instead of on every comparison.
	raw := version
	if version != "" {
		version = canonical(version)
	}
	versionCompare := func(v, operator string) bool {
		if compare, empty := compareEmpty(v, raw); empty {
			return compareResult(compare, operator)
		}
		return compareResult(compareCanonical(canonical(v), version), operator)
	}
	switch c.op {
	case OpEQ:
		switch other {
		case OpEQ:
			return checker(func(v string, _ bool) bool { return versionCompare(v, "==") })
		case OpNE:
			return checker(func(v string, b bool) bool { return b || versionCompare(v, "!=") })
		}
		operator := other.String()
		return checker(func(v string, b bool) bool {
			if compare, empty := compareEmpty(raw, v); empty {
				return !b && compareResult(compare, operator)
			}
			return !b && compareResult(compareCanonical(version, canonical(v)), operator)
		})
	case OpNE:
		switch other {
		case OpEQ:
			return checker(func(v string, b bool) bool { return b || versionCompare(v, "!=") })
		case OpNE:
			return alwaysTrue
		}
		return checker(func(_ string, b bool) bool { return !b })
	case OpLT, OpLE:
		if other == OpLT || other == OpLE {
			return checker(func(_ string, b bool) bool { return !b })
		}
	default:
		if other == OpGT || other == OpGE {
			return checker(func(_ string, b bool) bool { return !b })
		}
	}
	if other == OpNE {
		return alwaysTrue
	}

	operator := c.op.String()
	if (c.op == OpLE && other == OpGT) || (c.op == OpGE && other == OpLT) {
		return checker(func(v string, b bool) bool {
			return !b && versionCompare(v, "!=") && versionCompare(v, operator)
		})
	}
	return checker(func(v string, b bool) bool { return !b && versionCompare(v, operator) })
}

func (c *Multi) compile(other Op) compiled {
	var parts []compiled
	for _, constraint := range c.constraints {
		part := constraint.compile(other)
		switch {
		case part.always:
			if !c.conjunctive {
				return alwaysTrue
			}
		case part.never:
			if c.conjunctive {
				return alwaysFalse
			}
		default:
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		if c.conjunctive {
			return alwaysTrue
		}
		return alwaysFalse
	}
	conjunctive := c.conjunctive
	return checker(func(v string, b bool) bool {
		for _, part := range parts {
			if part.check(v, b) != conjunctive {
				return !conjunctive
			}
		}
		return conjunctive
	})
}

func (c *MatchAll) compile(Op) compiled { return alwaysTrue }

func (c *MatchNone) compile(Op) compiled { return alwaysFalse }

type matchKey struct {
	op         Op
	constraint string
}

var compiledCache sync.Map // matchKey -> compiled

// Match is composer/semver's CompilingMatcher::match: whether constraint matches "operator version". It
// caches the compiled checker per operator and constraint string, as Composer does for the whole run.
func Match(constraint Constraint, operator Op, version string) bool {
	key := matchKey{operator, constraint.String()}
	check, ok := compiledCache.Load(key)
	if !ok {
		check, _ = compiledCache.LoadOrStore(key, constraint.compile(operator))
	}
	return check.(compiled).eval(version, isBranch(version))
}
