package platform

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/version"
)

// The PHP side of TestFilterMatchesComposer: each filter from PlatformRequirementFilterFactory over
// every requirement, and filterConstraint with and without the upper bound override.
const filterScript = `
use Composer\Filter\PlatformRequirementFilter\IgnoreListPlatformRequirementFilter;
use Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterFactory;
use Composer\Semver\VersionParser;

$parser = new VersionParser();
$results = array();
foreach ($input['filters'] as $list) {
	$filter = PlatformRequirementFilterFactory::fromBoolOrList($list);
	foreach ($input['requirements'] as $requirement) {
		$constraint = $parser->parseConstraints($requirement['constraint']);
		$result = array(
			'ignored' => $filter->isIgnored($requirement['name']),
			'upperBound' => $filter->isUpperBoundIgnored($requirement['name']),
		);
		if ($filter instanceof IgnoreListPlatformRequirementFilter) {
			$result['filtered'] = (string) $filter->filterConstraint($requirement['name'], $constraint);
			$result['filteredPretty'] = $filter->filterConstraint($requirement['name'], $constraint)->getPrettyString();
			$result['unfiltered'] = (string) $filter->filterConstraint($requirement['name'], $constraint, false);
		}
		$results[] = $result;
	}
}
echo json_encode($results);
`

type filterResult struct {
	Ignored        bool   `json:"ignored"`
	UpperBound     bool   `json:"upperBound"`
	Filtered       string `json:"filtered"`
	FilteredPretty string `json:"filteredPretty"`
	Unfiltered     string `json:"unfiltered"`
}

type filterRequirement struct {
	Name       string `json:"name"`
	Constraint string `json:"constraint"`
}

func TestFilterMatchesComposer(t *testing.T) {
	filters := []any{
		true, false,
		[]string{},
		[]string{"php"},
		[]string{"php+"},
		[]string{"ext-*"},
		[]string{"ext-*+", "lib-icu"},
		[]string{"EXT-JSON", "ext-mb*+"},
		[]string{"*"},
		[]string{"*+"},
		[]string{"ext-json", "ext-json+"},
		[]string{"acme/app", "acme/*"},
		[]string{"ext-.", "lib-(a|b)", `ext-\*`, "ext-[x]"},
		[]string{"ext-\u212a", "ext-\u017f*"},
		[]string{"+", "ext-a+b", "php-64bit+"},
	}
	names := []string{
		"php", "PHP", "php-64bit", "ext-json", "ext-mbstring", "ext-k", "ext-s", "lib-icu", "lib-a", "ext-x",
		"acme/app", "composer-plugin-api", "hhvm", "ext-a+b", "ext-ab", "ext-.", "ext-\u212a",
	}
	constraints := []string{
		"*", "^8.1", ">=7.4 <8.3", "~7.4 || ^8.0", "8.2.*", "<8", ">=8.1", "dev-main", "^1.0 || dev-main",
		"!= 8.0.0", ">=7.4, <8.0 || >=8.1, <8.3", "1.2.3", "^0.1@dev",
	}
	rng := rand.New(rand.NewPCG(9, 9)) // #nosec G404 -- seeded, repeatable test data.
	var requirements []filterRequirement
	for _, name := range names {
		for range 4 {
			requirements = append(requirements, filterRequirement{name, constraints[rng.IntN(len(constraints))]})
		}
	}

	var out []filterResult
	testphp.Composer(t, filterScript, map[string]any{"filters": filters, "requirements": requirements}, &out)

	i := 0
	for _, list := range filters {
		var filter Filter
		switch list := list.(type) {
		case bool:
			filter = IgnoreNothing()
			if list {
				filter = IgnoreAll()
			}
		case []string:
			filter = IgnoreList(list)
		}
		for _, r := range requirements {
			constraint, err := version.ParseConstraints(r.Constraint)
			if err != nil {
				t.Fatal(err)
			}
			got := filterResult{Ignored: filter.IsIgnored(r.Name), UpperBound: filter.IsUpperBoundIgnored(r.Name)}
			if filter.IsList() {
				filtered := filter.FilterConstraint(r.Name, constraint, true)
				got.Filtered, got.FilteredPretty = filtered.String(), filtered.PrettyString()
				got.Unfiltered = filter.FilterConstraint(r.Name, constraint, false).String()
			}
			if got != out[i] {
				t.Errorf("filter %v, %s %q: got %+v, want %+v", fmt.Sprint(list), r.Name, r.Constraint, got, out[i])
			}
			i++
		}
	}
	t.Logf("%d checks", i)
}

// The autoload memo key prints the filter, so two equal filters must print alike.
func TestFilterPrintsItsRules(t *testing.T) {
	a, b := fmt.Sprint(IgnoreList([]string{"ext-*", "php+"})), fmt.Sprint(IgnoreList([]string{"ext-*", "php+"}))
	if a != b {
		t.Fatalf("equal filters print %q and %q", a, b)
	}
	if fmt.Sprint(IgnoreList([]string{"ext-intl"})) == a || fmt.Sprint(IgnoreAll()) == fmt.Sprint(IgnoreNothing()) {
		t.Fatal("different filters print alike")
	}
}
