package cli

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// requirement is one entry of formatRequirements' name => constraint map.
type requirement struct{ name, constraint string }

// setRequirement replaces the requirement with the same name in place, or appends it, as a PHP array does.
func setRequirement(reqs []requirement, req requirement) []requirement {
	for i, existing := range reqs {
		if existing.name == req.name {
			reqs[i] = req
			return reqs
		}
	}
	return append(reqs, req)
}

// formatRequirements is BaseCommand::formatRequirements: name and constraint pairs, each needing a constraint.
func formatRequirements(pairs []string) ([]requirement, error) {
	var reqs []requirement
	for _, pair := range parseNameVersionPairs(pairs) {
		if !pair.hasVersion {
			return nil, ui.Failure("Option "+pair.name+" is missing a version constraint, use e.g. "+pair.name+":^1.0", ui.Escape(pair.name+" needs a version constraint"), ui.Escape("For example "+pair.name+":^1.0.")).Err()
		}
		reqs = setRequirement(reqs, requirement{pair.name, pair.version})
	}
	return reqs, nil
}

type nameVersion struct {
	name, version string
	hasVersion    bool
}

// parseNameVersionPairs is VersionParser::parseNameVersionPairs: "name:constraint", "name=constraint",
// "name constraint", or a name followed by its constraint as the next item.
func parseNameVersionPairs(pairs []string) []nameVersion {
	var result []nameVersion
	for i := 0; i < len(pairs); i++ {
		pair := pairSeparator.ReplaceAllString(strings.Trim(pairs[i], phpjson.TrimSet), "$1 $2")
		if !strings.Contains(pair, " ") && i+1 < len(pairs) && !strings.Contains(pairs[i+1], "/") &&
			!nameWildcard.MatchString(pairs[i+1]) && !packages.IsPlatformPackage(pairs[i+1]) {
			pair += " " + pairs[i+1]
			i++
		}
		if name, constraint, ok := strings.Cut(pair, " "); ok && name != "" {
			result = append(result, nameVersion{name, constraint, true})
		} else {
			result = append(result, nameVersion{name: pair})
		}
	}
	return result
}
