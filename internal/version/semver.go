package version

import "slices"

// Satisfies reports whether version matches the constraints string.
func Satisfies(version, constraints string) (bool, error) {
	normalized, err := Normalize(version)
	if err != nil {
		return false, err
	}
	parsed, err := ParseConstraints(constraints)
	if err != nil {
		return false, err
	}
	return parsed.Matches(NewSingle(OpEQ, normalized)), nil
}

// SatisfiedBy returns the versions that match the constraints string, in their original order.
func SatisfiedBy(versions []string, constraints string) ([]string, error) {
	var matching []string
	for _, v := range versions {
		ok, err := Satisfies(v, constraints)
		if err != nil {
			return nil, err
		}
		if ok {
			matching = append(matching, v)
		}
	}
	return matching, nil
}

// Sort orders versions from lowest to highest, with default branches sorting as 9999999-dev.
func Sort(versions []string) ([]string, error) { return sortVersions(versions, 1) }

// Rsort orders versions from highest to lowest.
func Rsort(versions []string) ([]string, error) { return sortVersions(versions, -1) }

func sortVersions(versions []string, direction int) ([]string, error) {
	type entry struct {
		normalized string
		index      int
	}
	entries := make([]entry, len(versions))
	for i, v := range versions {
		normalized, err := Normalize(v)
		if err != nil {
			return nil, err
		}
		entries[i] = entry{NormalizeDefaultBranch(normalized), i}
	}
	slices.SortStableFunc(entries, func(a, b entry) int {
		if a.normalized == b.normalized {
			return 0
		}
		if LessThan(a.normalized, b.normalized) {
			return -direction
		}
		return direction
	})
	sorted := make([]string, len(entries))
	for i, e := range entries {
		sorted[i] = versions[e.index]
	}
	return sorted, nil
}

// Compare evaluates "version1 operator version2" on normalized versions, where dev- branches compare.
func Compare(version1, operator, version2 string) (bool, error) {
	op, err := ParseOp(operator)
	if err != nil {
		return false, err
	}
	return NewSingle(op, version2).MatchSpecific(NewSingle(OpEQ, version1), true), nil
}

func GreaterThan(version1, version2 string) bool { return compareOp(version1, OpGT, version2) }

func GreaterThanOrEqualTo(version1, version2 string) bool { return compareOp(version1, OpGE, version2) }

func LessThan(version1, version2 string) bool { return compareOp(version1, OpLT, version2) }

func LessThanOrEqualTo(version1, version2 string) bool { return compareOp(version1, OpLE, version2) }

func EqualTo(version1, version2 string) bool { return compareOp(version1, OpEQ, version2) }

func NotEqualTo(version1, version2 string) bool { return compareOp(version1, OpNE, version2) }

func compareOp(version1 string, op Op, version2 string) bool {
	return NewSingle(op, version2).MatchSpecific(NewSingle(OpEQ, version1), true)
}

// IsUpgrade reports whether going from one normalized version to another is an upgrade. Moving onto a
// branch always is, and moving off one never is.
func IsUpgrade(from, to string) (bool, error) {
	if from == to {
		return true, nil
	}
	// Dev branches cannot be ordered, so moving onto one is an upgrade and off one a downgrade.
	if isBranch(to) {
		return true, nil
	}
	if isBranch(from) {
		return false, nil
	}
	sorted, err := Sort([]string{to, from})
	if err != nil {
		return false, err
	}
	return sorted[0] == from, nil
}
