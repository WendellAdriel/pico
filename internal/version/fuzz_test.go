package version

import "testing"

var fuzzSeeds = []string{
	"^1.2", "~1.2.3", ">=1.0,<2.0 || ^3", "1.0 - 2.0", "1.*", "dev-main as 1.0.x-dev", "1.0.x-dev#abc", "*@dev",
	"v2.0.0-beta.1+build", "2024.01.02", "~>1.2", "!= 1.0, != dev-foo", "1.2.3a1", "0.x", ">= 1.2.3 <= 2", "1 - 2.0.x-dev",
	"99999999999999999999.0", "foobar-dev", "1.0@stable || 0@dev", "",
}

func FuzzParseConstraints(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		constraint, err := parseConstraints(input)
		if err != nil {
			return
		}
		constraint.LowerBound()
		constraint.UpperBound()
		compacted := CompactConstraint(constraint)
		_ = HaveIntersections(constraint, compacted)
		// The matcher and its compiled form must agree, as composer/semver's tests require of CompilingMatcher.
		// Compaction is not checked: Composer's own compacts "!=00 !=0" to a constraint dev-main fails.
		for _, v := range fuzzProbes {
			matches := constraint.Matches(NewSingle(OpEQ, v))
			if compiled := Match(constraint, OpEQ, v); compiled != matches {
				t.Fatalf("%q: Matches(%s) = %v, compiled = %v", input, v, matches, compiled)
			}
			_ = compacted.Matches(NewSingle(OpEQ, v))
		}
	})
}

var fuzzProbes = []string{
	"0.0.0.0", "1.0.0.0", "1.2.0.0", "1.2.3.0", "2.0.0.0-beta1", "3.0.0.0-RC1", "3.1.0.0", "9999999-dev", "1.9999999.9999999.9999999-dev",
	"dev-main", "dev-foo",
}

func FuzzNormalize(f *testing.F) {
	for _, seed := range fuzzSeeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		normalized, err := Normalize(input)
		_ = ParseStability(input)
		_ = NormalizeBranch(input)
		_, _ = ParseNumericAliasPrefix(input)
		if err != nil {
			return
		}
		// A normalized version normalizes again. Not always to itself: Composer turns the date version
		// "2024-01" into "2024.01" and that into "2024.01.0.0".
		if _, err := Normalize(normalized); err != nil {
			t.Fatalf("%q normalizes to %q, which does not normalize: %v", input, normalized, err)
		}
	})
}

func FuzzCompareVersions(f *testing.F) {
	for i, seed := range fuzzSeeds {
		f.Add(seed, fuzzSeeds[(i+1)%len(fuzzSeeds)])
	}
	// PHP's version_compare is neither symmetric nor reflexive for odd input (". " is lower than itself), so
	// only the range is checked here; TestMatchesComposer compares the results with PHP.
	f.Fuzz(func(t *testing.T, a, b string) {
		if compare := CompareVersions(a, b); compare < -1 || compare > 1 {
			t.Fatalf("CompareVersions(%q, %q) = %d", a, b, compare)
		}
	})
}
