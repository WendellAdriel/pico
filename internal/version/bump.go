package version

import (
	"regexp"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

var (
	bumpMajor         = lazyregexp.New(`^([1-9][0-9]*|0\.\d+).*`)
	bumpTrailingZeros = lazyregexp.New(`(?:\.(?:0|9999999))+(-dev)?$`)
	bumpSimpleStable  = lazyregexp.New(`^\^\d+(\.\d+)*$`)
)

// BumpRequirement is VersionBumper::bumpRequirement: constraint with its lower bound raised to installed,
// a normalized version. A dev version must already be replaced by its branch alias; one that is not is
// left alone, as are constraints the bump can't raise without changing what else they allow.
func BumpRequirement(constraint Constraint, installed string) (string, error) {
	pretty := constraint.PrettyString()
	if strings.HasPrefix(pretty, "dev-") || strings.HasPrefix(installed, "dev-") || installed == DefaultBranchAlias {
		return pretty, nil
	}
	if len(GetIntervals(constraint).Branches.Names) > 0 {
		return pretty, nil
	}
	major := bumpMajor.ReplaceAllString(installed, "$1")
	withoutSuffix := bumpTrailingZeros.ReplaceAllString(installed, "")
	caret := "^" + withoutSuffix
	if !bumpSimpleStable.MatchString(caret) {
		return pretty, nil
	}
	matches := bumpLowerBounds(pretty, major)
	if len(matches) == 0 {
		return pretty, nil
	}
	modified := pretty
	for _, match := range slices.Backward(matches) {
		bound, offset := match.text, match.offset
		if strings.HasPrefix(bound, ">=") {
			matched, err := partAllows(pretty, offset, installed)
			if err != nil {
				return "", err
			}
			if !matched {
				continue
			}
		}
		suffix := ""
		if strings.Count(bound, ".") == 2 && strings.Count(withoutSuffix, ".") == 1 {
			suffix = ".0"
		}
		var replacement string
		switch dots := strings.Count(bound, "."); {
		case strings.HasPrefix(bound, "~") && dots != 1:
			// As many version bits as the constraint has, so the bump makes it no more specific.
			bits := strings.Split(withoutSuffix, ".")
			for len(bits) < dots+1 {
				bits = append(bits, "0")
			}
			replacement = "~" + strings.Join(bits[:dots+1], ".")
		case bound == "*" || strings.HasPrefix(bound, ">="):
			replacement = ">=" + withoutSuffix + suffix
		default:
			replacement = caret + suffix
		}
		modified = modified[:offset] + replacement + modified[offset+len(bound):]
	}
	bumped, err := ParseConstraints(modified)
	if err != nil {
		return "", err
	}
	if IsSubsetOf(bumped, constraint) && IsSubsetOf(constraint, bumped) {
		return pretty, nil
	}
	// The bump must keep every version the constraint allows from installed up, such as the upper
	// bound of a 0.0 constraint (c71f7e808).
	if !IsSubsetOf(NewMulti([]Constraint{constraint, NewSingle(OpGE, installed)}, true), bumped) {
		return pretty, nil
	}
	return modified, nil
}

type boundMatch struct {
	text   string
	offset int
}

// bumpLowerBounds finds the bounds Composer's pattern does: ^major…, ~major.x…, major.*, >=x or *, each
// after the start, a comma, a space or a pipe and before one of those, the end or an @.
func bumpLowerBounds(pretty, major string) []boundMatch {
	pattern := regexp.MustCompile(`^(\^v?` + major + `(?:\.\d+)*|~v?` + major + `(?:\.\d+){1,3}|v?` + major + `(?:\.[*x])+|>=v?\d+(?:\.\d+)*|\*)(?:[, |@]|$)`)
	var matches []boundMatch
	for i := 0; i < len(pretty); i++ {
		if i > 0 && !strings.ContainsRune(", |", rune(pretty[i-1])) {
			continue
		}
		found := pattern.FindStringSubmatch(pretty[i:])
		if found == nil {
			continue
		}
		matches = append(matches, boundMatch{text: found[1], offset: i})
		i += len(found[1]) - 1
	}
	return matches
}

// partAllows reports whether the OR part holding the bound at offset allows installed, since raising a
// bound in another range would change it.
func partAllows(pretty string, offset int, installed string) (bool, error) {
	start := strings.LastIndex(pretty[:offset], "|") + 1
	end := strings.Index(pretty[offset:], "|")
	if end < 0 {
		end = len(pretty)
	} else {
		end += offset
	}
	part, err := ParseConstraints(strings.TrimSpace(pretty[start:end]))
	if err != nil {
		return false, err
	}
	return part.Matches(NewSingle(OpEQ, installed)), nil
}
