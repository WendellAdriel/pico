package version

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
)

func TestSingleMatches(t *testing.T) {
	for _, name := range []string{"successfulVersionMatches", "failingVersionMatches"} {
		want := name == "successfulVersionMatches"
		for _, c := range provider(t, "ConstraintTest::"+name) {
			requireOp, requireVersion, provideOp, provideVersion := c.str(t, 0), c.str(t, 1), c.str(t, 2), c.str(t, 3)
			require, provide := single(t, requireOp, requireVersion), single(t, provideOp, provideVersion)
			label := requireOp + requireVersion + " / " + provideOp + provideVersion

			checks := map[string]bool{
				"matches":           require.Matches(provide),
				"compiled":          matchCompiled(require, provideOp, provideVersion),
				"compact":           CompactConstraint(require).Matches(CompactConstraint(provide)),
				"reverse matches":   provide.Matches(require),
				"reverse compiled":  matchCompiled(provide, requireOp, requireVersion),
				"reverse compact":   CompactConstraint(provide).Matches(CompactConstraint(require)),
				"intersects":        HaveIntersections(require, provide),
				"reverse intersect": HaveIntersections(provide, require),
			}
			// Intervals do not support >, <, >= or <= on dev- versions.
			if !intervalsComparable(requireOp, requireVersion) || !intervalsComparable(provideOp, provideVersion) {
				delete(checks, "intersects")
				delete(checks, "reverse intersect")
			}
			for check, got := range checks {
				if got != want {
					t.Errorf("%s: %s = %v", label, check, got)
				}
			}
		}
	}
}

func TestConstraintMatrix(t *testing.T) {
	for _, c := range provider(t, "ConstraintTest::matrix") {
		requireOp, requireVersion, provideOp, provideVersion := c.str(t, 0), c.str(t, 1), c.str(t, 2), c.str(t, 3)
		require, provide := single(t, requireOp, requireVersion), single(t, provideOp, provideVersion)
		label := requireOp + requireVersion + " / " + provideOp + provideVersion
		want := require.Matches(provide)
		if got := matchCompiled(require, provideOp, provideVersion); got != want {
			t.Errorf("%s: compiled = %v, matches = %v", label, got, want)
		}
		if got := CompactConstraint(require).Matches(CompactConstraint(provide)); got != want {
			t.Errorf("%s: compact = %v, matches = %v", label, got, want)
		}
		if got := matchCompiled(CompactConstraint(require), provideOp, provideVersion); got != want {
			t.Errorf("%s: compiled compact = %v, matches = %v", label, got, want)
		}
		if intervalsComparable(requireOp, requireVersion) && intervalsComparable(provideOp, provideVersion) {
			if got := HaveIntersections(require, provide); got != want {
				t.Errorf("%s: intersects = %v, matches = %v", label, got, want)
			}
		}
	}
}

func TestComparableBranches(t *testing.T) {
	branch := NewSingle(OpEQ, "dev-foo")
	for _, op := range []Op{OpGT, OpLT} {
		require := NewSingle(op, "0.12")
		if require.Matches(branch) || matchCompiled(require, "==", "dev-foo") || HaveIntersections(require, branch) ||
			CompactConstraint(require).Matches(CompactConstraint(branch)) {
			t.Errorf("%s matches dev-foo", require)
		}
		if got := require.MatchSpecific(branch, true); got != (op == OpLT) {
			t.Errorf("%s MatchSpecific(dev-foo, true) = %v", require, got)
		}
	}
}

func TestParseOpRejectsUnknownOperators(t *testing.T) {
	for _, c := range provider(t, "ConstraintTest::invalidOperators") {
		if _, err := ParseOp(c.str(t, 1)); err == nil {
			t.Errorf("ParseOp(%q) accepted", c.str(t, 1))
		}
	}
}

func TestBounds(t *testing.T) {
	for _, c := range provider(t, "ConstraintTest::bounds") {
		constraint := single(t, c.str(t, 0), c.str(t, 1))
		assertBounds(t, c, constraint, 2)
	}
	for _, c := range provider(t, "MultiConstraintTest::bounds") {
		var parts []exported
		c.arg(t, 0, &parts)
		constraints := make([]Constraint, len(parts))
		for i, part := range parts {
			constraints[i] = part.constraint(t)
		}
		assertBounds(t, c, NewMulti(constraints, c.boolean(t, 1)), 2)
	}
	for _, c := range provider(t, "MultiConstraintTest::boundsIntegration") {
		assertBounds(t, c, mustParse(t, c.str(t, 0)), 1)
	}

	merged := NewMulti([]Constraint{mustParse(t, "^7.0"), mustParse(t, "^7.2"), mustParse(t, "7.4.*"), mustParse(t, "7.2.* || 7.4.*")}, true)
	if merged.LowerBound() != (Bound{"7.4.0.0-dev", true}) || merged.UpperBound() != (Bound{"7.5.0.0-dev", false}) {
		t.Errorf("merging: %v %v", merged.LowerBound(), merged.UpperBound())
	}
	gaps := NewMulti([]Constraint{mustParse(t, "^7.1.15 || ^7.2.3"), mustParse(t, "^7.2.2")}, true)
	if gaps.LowerBound() != (Bound{"7.2.2.0-dev", true}) || gaps.UpperBound() != (Bound{"8.0.0.0-dev", false}) {
		t.Errorf("gaps: %v %v", gaps.LowerBound(), gaps.UpperBound())
	}
}

func assertBounds(t *testing.T, c providerCase, constraint Constraint, first int) {
	t.Helper()
	var lower, upper exported
	c.arg(t, first, &lower)
	c.arg(t, first+1, &upper)
	if got := constraint.LowerBound(); got != lower.bound() {
		t.Errorf("%s: lower %v, want %v", c.Name, got, lower.bound())
	}
	if got := constraint.UpperBound(); got != upper.bound() {
		t.Errorf("%s: upper %v, want %v", c.Name, got, upper.bound())
	}
}

func TestMultiMatches(t *testing.T) {
	start, end := NewSingle(OpGT, "1.0"), NewSingle(OpLT, "1.2")
	tests := []struct {
		name             string
		require, provide Constraint
		want             bool
	}{
		{"version inside", NewMulti([]Constraint{start, end}, true), NewSingle(OpEQ, "1.1"), true},
		{"ranges overlap", NewMulti([]Constraint{start, end}, true), NewMulti([]Constraint{NewSingle(OpGE, "1.1"), NewSingle(OpLT, "2.0")}, true), true},
		{"disjunctions", NewMulti([]Constraint{start, end}, false), NewMulti([]Constraint{NewSingle(OpGT, "1.0"), NewSingle(OpLT, "1.2")}, false), true},
		{"conjunction outside disjunction", NewMulti([]Constraint{start, end}, true), NewMulti([]Constraint{NewSingle(OpLT, "1.0"), NewSingle(OpGT, "2.0")}, false), false},
		{"version at the end", NewMulti([]Constraint{start, end}, true), NewSingle(OpEQ, "1.2"), false},
		{"only false parts", NewMulti([]Constraint{NewSingle(OpGT, "dev-foo"), NewSingle(OpGT, "dev-bar")}, false), NewSingle(OpEQ, "1.1"), false},
		{"only true parts", NewMulti([]Constraint{NewSingle(OpNE, "dev-foo"), NewSingle(OpNE, "dev-bar")}, true), NewSingle(OpNE, "1.1"), true},
	}
	for _, tt := range tests {
		checks := []bool{
			tt.require.Matches(tt.provide), tt.provide.Matches(tt.require), HaveIntersections(tt.require, tt.provide),
		}
		if single, ok := tt.provide.(*Single); ok {
			checks = append(checks, matchCompiled(tt.require, single.op.String(), single.version))
		}
		if tt.name != "only false parts" && tt.name != "only true parts" {
			checks = append(checks,
				CompactConstraint(tt.require).Matches(CompactConstraint(tt.provide)),
				CompactConstraint(tt.provide).Matches(CompactConstraint(tt.require)))
		}
		for i, got := range checks {
			if got != tt.want {
				t.Errorf("%s: check %d = %v", tt.name, i, got)
			}
		}
	}
}

func TestCreate(t *testing.T) {
	if _, ok := Create(nil, true).(*MatchAll); !ok {
		t.Error("Create of nothing is not MatchAll")
	}
	all := &MatchAll{}
	if got := Create([]Constraint{NewSingle(OpGE, "2.5.0.0-dev"), NewSingle(OpLE, "3.0.0.0-dev"), all}, true).String(); got != "[>= 2.5.0.0-dev <= 3.0.0.0-dev *]" {
		t.Errorf("conjunctive: %s", got)
	}
	if got := Create([]Constraint{NewSingle(OpGE, "2.5.0.0-dev"), all}, false).String(); got != "[>= 2.5.0.0-dev || *]" {
		t.Errorf("disjunctive: %s", got)
	}
}

func TestPrettyString(t *testing.T) {
	for _, c := range []Constraint{NewSingle(OpEQ, "1"), NewMulti([]Constraint{NewSingle(OpGT, "1.0"), NewSingle(OpLT, "1.2")}, true), &MatchAll{}, &MatchNone{}} {
		c.SetPrettyString("pretty-string")
		if c.PrettyString() != "pretty-string" {
			t.Errorf("%s: %q", c, c.PrettyString())
		}
		c.SetPrettyString("")
		if c.PrettyString() != c.String() {
			t.Errorf("%s: %q", c, c.PrettyString())
		}
	}
	if (&MatchNone{}).Matches(NewSingle(OpEQ, "1")) || !(&MatchAll{}).Matches(&MatchNone{}) {
		t.Error("match all or none")
	}
}

func TestIntervals(t *testing.T) {
	infinity := "< " + strconv.FormatInt(1<<63-1, 10) + ".0.0.0"
	for _, c := range provider(t, "IntervalsTest::intervalsProvider") {
		constraint := c.constraintOrString(t, 1)
		var want any
		c.arg(t, 0, &want)
		switch want {
		case "*/dev*":
			want = map[string]any{"numeric": []any{map[string]any{"start": ">= 0.0.0.0-dev", "end": infinity}}, "branches": map[string]any{"names": []any{}, "exclude": true}}
		case "*":
			want = map[string]any{"numeric": []any{map[string]any{"start": ">= 0.0.0.0-dev", "end": infinity}}, "branches": map[string]any{"names": []any{}, "exclude": false}}
		case "":
			want = map[string]any{"numeric": []any{}, "branches": map[string]any{"names": []any{}, "exclude": false}}
		}
		got := exportIntervals(GetIntervals(constraint))
		if !jsonEqual(t, got, want) {
			t.Errorf("%s: got %s", c.Name, mustJSON(t, got))
		}
	}
}

// exportIntervals writes intervals as the PHPUnit test compares them, with names keyed like PHP's array.
func exportIntervals(intervals Intervals) map[string]any {
	numeric := []any{}
	for _, interval := range intervals.Numeric {
		numeric = append(numeric, map[string]any{"start": interval.Start.String(), "end": interval.End.String()})
	}
	var names any
	isList := true
	for i, name := range intervals.Branches.Names {
		isList = isList && name.Key == i
	}
	if isList {
		list := []any{}
		for _, name := range intervals.Branches.Names {
			list = append(list, name.Name)
		}
		names = list
	} else {
		keyed := map[string]any{}
		for _, name := range intervals.Branches.Names {
			keyed[strconv.Itoa(name.Key)] = name.Name
		}
		names = keyed
	}
	return map[string]any{"numeric": numeric, "branches": map[string]any{"names": names, "exclude": intervals.Branches.Exclude}}
}

func TestCompactConstraint(t *testing.T) {
	for _, c := range provider(t, "IntervalsTest::compactProvider") {
		multi := multiOfStrings(t, c, 1, 2)
		want := "[]"
		if expected := c.str(t, 0); expected != "" {
			want = mustParse(t, expected).String()
		}
		if got := CompactConstraint(multi).String(); got != want {
			t.Errorf("%s: %s, want %s", c.Name, got, want)
		}
	}
	dev := NewSingle(OpEQ, "dev-foo")
	for _, c := range provider(t, "IntervalsTest::compactDevSafetyProvider") {
		multi := multiOfStrings(t, c, 0, 1)
		compacted := CompactConstraint(multi)
		if multi.Matches(dev) != compacted.Matches(dev) || !IsSubsetOf(compacted, multi) || !IsSubsetOf(multi, compacted) {
			t.Errorf("%s: %s", c.Name, compacted)
		}
	}
}

func multiOfStrings(t *testing.T, c providerCase, partsArg, conjunctiveArg int) *Multi {
	t.Helper()
	var parts []string
	c.arg(t, partsArg, &parts)
	constraints := make([]Constraint, len(parts))
	for i, part := range parts {
		constraints[i] = mustParse(t, part)
	}
	return NewMulti(constraints, c.boolean(t, conjunctiveArg))
}

func TestIsSubsetOf(t *testing.T) {
	for _, name := range []string{"subsets", "notSubsets"} {
		for _, c := range provider(t, "SubsetsTest::"+name) {
			if got := IsSubsetOf(mustParse(t, c.str(t, 0)), mustParse(t, c.str(t, 1))); got != (name == "subsets") {
				t.Errorf("IsSubsetOf(%q, %q) = %v", c.str(t, 0), c.str(t, 1), got)
			}
		}
	}
	none := &MatchNone{}
	for _, s := range []string{"1.0.0", "^1.0", ">3", "<3", "dev-foo", "!= 1", "!= dev-foo", "<= dev-foo"} {
		other := mustParse(t, s)
		if IsSubsetOf(none, other) || IsSubsetOf(other, none) {
			t.Errorf("match none and %s", s)
		}
	}
	if !IsSubsetOf(none, &MatchAll{}) || IsSubsetOf(&MatchAll{}, none) {
		t.Error("match none and match all")
	}
}

func TestSemver(t *testing.T) {
	for _, c := range provider(t, "SemverTest::satisfiesProvider") {
		if got, err := Satisfies(c.str(t, 1), c.str(t, 2)); err != nil || got != c.boolean(t, 0) {
			t.Errorf("Satisfies(%q, %q) = %v, %v", c.str(t, 1), c.str(t, 2), got, err)
		}
	}
	for _, c := range provider(t, "SemverTest::satisfiedByProvider") {
		var versions, want []string
		c.arg(t, 1, &versions)
		c.arg(t, 2, &want)
		if got, err := SatisfiedBy(versions, c.str(t, 0)); err != nil || !slices.Equal(got, want) {
			t.Errorf("SatisfiedBy(%q) = %v, %v; want %v", c.str(t, 0), got, err, want)
		}
	}
	for _, c := range provider(t, "SemverTest::sortProvider") {
		var versions, sorted, rsorted []string
		c.arg(t, 0, &versions)
		c.arg(t, 1, &sorted)
		c.arg(t, 2, &rsorted)
		if got, err := Sort(versions); err != nil || !slices.Equal(got, sorted) {
			t.Errorf("Sort(%v) = %v, %v", versions, got, err)
		}
		if got, err := Rsort(versions); err != nil || !slices.Equal(got, rsorted) {
			t.Errorf("Rsort(%v) = %v, %v", versions, got, err)
		}
	}
}

func TestComparator(t *testing.T) {
	functions := map[string]func(string, string) bool{
		"greaterThanProvider":          GreaterThan,
		"greaterThanOrEqualToProvider": GreaterThanOrEqualTo,
		"lessThanProvider":             LessThan,
		"lessThanOrEqualToProvider":    LessThanOrEqualTo,
		"equalToProvider":              EqualTo,
		"notEqualToProvider":           NotEqualTo,
	}
	for name, compare := range functions {
		for _, c := range provider(t, "ComparatorTest::"+name) {
			if got := compare(c.str(t, 0), c.str(t, 1)); got != c.boolean(t, 2) {
				t.Errorf("%s(%q, %q) = %v", name, c.str(t, 0), c.str(t, 1), got)
			}
		}
	}
	for _, c := range provider(t, "ComparatorTest::compareProvider") {
		if got, err := Compare(c.str(t, 0), c.str(t, 1), c.str(t, 2)); err != nil || got != c.boolean(t, 3) {
			t.Errorf("Compare(%q %s %q) = %v, %v", c.str(t, 0), c.str(t, 1), c.str(t, 2), got, err)
		}
	}
}

func TestMatchCachesPerOperatorAndConstraint(t *testing.T) {
	constraint := mustParse(t, "^1.0 || dev-main")
	for _, tt := range []struct {
		op      Op
		version string
		want    bool
	}{
		{OpEQ, "1.5.0.0", true}, {OpEQ, "2.0.0.0", false}, {OpEQ, "dev-main", true}, {OpLT, "1.0.0.0", true}, {OpLT, "1.0.0.0-dev", false}, {OpGT, "1.5.0.0", true},
	} {
		if got := Match(constraint, tt.op, tt.version); got != tt.want {
			t.Errorf("Match(%s %s) = %v", tt.op, tt.version, got)
		}
	}
}

func single(t *testing.T, operator, version string) *Single {
	t.Helper()
	op, err := ParseOp(operator)
	if err != nil {
		t.Fatal(err)
	}
	return NewSingle(op, version)
}

func intervalsComparable(operator, version string) bool {
	return !isBranch(version) || operator == "==" || operator == "!="
}

func jsonEqual(t *testing.T, a, b any) bool {
	t.Helper()
	return mustJSON(t, a) == mustJSON(t, b)
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
