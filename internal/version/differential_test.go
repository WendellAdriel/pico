package version

import (
	"encoding/json"
	"math/rand/v2"
	"runtime"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// The PHP side of TestMatchesComposer: the same operations through the pinned Composer's classes.
const differentialScript = `
use Composer\Semver\Constraint\Constraint;
use Composer\Semver\Intervals;
use Composer\Semver\CompilingMatcher;
use Composer\Package\Version\VersionParser;

$parser = new VersionParser();
$attempt = function (callable $f) {
	try {
		return array('ok' => $f());
	} catch (\Exception $e) {
		return array('error' => $e->getMessage());
	}
};
$versions = array();
foreach ($input['versions'] as $v) {
	$alias = $parser->parseNumericAliasPrefix($v);
	$versions[] = array(
		'normalize' => $attempt(function () use ($parser, $v) { return $parser->normalize($v); }),
		'stability' => VersionParser::parseStability($v),
		'branch' => $parser->normalizeBranch($v),
		'alias' => $alias === false ? null : $alias,
	);
}
$constraints = array();
foreach ($input['constraints'] as $c) {
	$constraints[] = $attempt(function () use ($parser, $c, $input) {
		$parsed = $parser->parseConstraints($c);
		$matches = array();
		foreach ($input['probes'] as $probe) {
			$matches[] = array(
				$parsed->matches(new Constraint($probe[0], $probe[1])),
				CompilingMatcher::match($parsed, Constraint::getOperatorConstant($probe[0]), $probe[1]),
			);
		}
		return array(
			'string' => (string) $parsed,
			'pretty' => $parsed->getPrettyString(),
			'lower' => (string) $parsed->getLowerBound(),
			'upper' => (string) $parsed->getUpperBound(),
			'compact' => (string) Intervals::compactConstraint($parsed),
			'matches' => $matches,
		);
	});
}
$compare = array();
foreach ($input['pairs'] as $pair) {
	$compare[] = version_compare($pair[0], $pair[1]);
}
$pairs = array();
foreach ($input['constraintPairs'] as $pair) {
	$a = $parser->parseConstraints($pair[0]);
	$b = $parser->parseConstraints($pair[1]);
	$pairs[] = array(Intervals::isSubsetOf($a, $b), Intervals::haveIntersections($a, $b), $a->matches($b));
}
echo json_encode(array('php' => PHP_VERSION_ID, 'versions' => $versions, 'constraints' => $constraints, 'compare' => $compare, 'pairs' => $pairs));
`

type phpAttempt[T any] struct {
	OK    *T      `json:"ok"`
	Error *string `json:"error"`
}

type phpVersion struct {
	Normalize phpAttempt[string] `json:"normalize"`
	Stability string             `json:"stability"`
	Branch    string             `json:"branch"`
	Alias     *string            `json:"alias"`
}

type phpConstraint struct {
	String  string    `json:"string"`
	Pretty  string    `json:"pretty"`
	Lower   string    `json:"lower"`
	Upper   string    `json:"upper"`
	Compact string    `json:"compact"`
	Matches [][2]bool `json:"matches"`
}

func TestMatchesComposer(t *testing.T) {
	versions, constraints := differentialCorpus(t)
	probes := [][2]string{
		{"==", "1.0.0.0"}, {"==", "1.2.3.0"}, {"==", "2.0.0.0-beta1"}, {"==", "0.1.0.0"}, {"==", "dev-main"},
		{"==", "9999999-dev"}, {"!=", "1.0.0.0"}, {"<", "1.5.0.0"}, {">=", "2.0.0.0-dev"}, {"<=", "dev-foo"},
	}
	var valid []string
	for _, c := range constraints {
		if _, err := ParseConstraints(c); err == nil {
			valid = append(valid, c)
		}
	}
	var constraintPairs [][2]string
	for i := 0; i+1 < len(valid) && len(constraintPairs) < 2000; i += 2 {
		constraintPairs = append(constraintPairs, [2]string{valid[i], valid[i+1]}, [2]string{valid[i+1], valid[i]})
	}
	var pairs [][2]string
	for i := 0; i+1 < len(versions); i++ {
		pairs = append(pairs, [2]string{versions[i], versions[i+1]})
	}

	var out struct {
		PHP         int                         `json:"php"`
		Versions    []phpVersion                `json:"versions"`
		Constraints []phpAttempt[phpConstraint] `json:"constraints"`
		Compare     []int                       `json:"compare"`
		Pairs       [][3]bool                   `json:"pairs"`
	}
	testphp.Composer(t, differentialScript, map[string]any{
		"versions": versions, "constraints": constraints, "probes": probes, "pairs": pairs, "constraintPairs": constraintPairs,
	}, &out)

	for i, v := range versions {
		want := out.Versions[i]
		got, err := Normalize(v)
		assertAttempt(t, "Normalize("+quote(v)+")", got, err, want.Normalize)
		if got := ParseStability(v); got != want.Stability {
			t.Errorf("ParseStability(%q) = %q, want %q", v, got, want.Stability)
		}
		if got := NormalizeBranch(v); got != want.Branch {
			t.Errorf("NormalizeBranch(%q) = %q, want %q", v, got, want.Branch)
		}
		if got, ok := ParseNumericAliasPrefix(v); ok != (want.Alias != nil) || (ok && got != *want.Alias) {
			t.Errorf("ParseNumericAliasPrefix(%q) = %q, %v", v, got, ok)
		}
	}

	for i, c := range constraints {
		if comparesLongNumbers(out.PHP) && exceedsMaxInt(c) {
			continue
		}
		want := out.Constraints[i]
		parsed, err := ParseConstraints(c)
		if want.Error != nil || err != nil {
			if want.Error == nil || err == nil || err.Error() != *want.Error {
				t.Errorf("ParseConstraints(%q) error %v, want %v", c, err, phpjson.Nullable(want.Error))
			}
			continue
		}
		got := phpConstraint{
			String: parsed.String(), Pretty: parsed.PrettyString(), Lower: parsed.LowerBound().String(),
			Upper: parsed.UpperBound().String(), Compact: CompactConstraint(parsed).String(),
		}
		for _, probe := range probes {
			op, _ := ParseOp(probe[0])
			got.Matches = append(got.Matches, [2]bool{parsed.Matches(NewSingle(op, probe[1])), Match(parsed, op, probe[1])})
		}
		if gotJSON, wantJSON := marshal(t, got), marshal(t, want.OK); gotJSON != wantJSON {
			t.Errorf("ParseConstraints(%q)\n got %s\nwant %s", c, gotJSON, wantJSON)
		}
	}

	for i, pair := range pairs {
		// PHP before 8.4 keeps an empty last component; Pico follows 8.4 and later.
		if out.PHP < 80400 && (emptyLastComponent(pair[0]) || emptyLastComponent(pair[1])) {
			continue
		}
		if dependsOnCLibrary(pair[0]) || dependsOnCLibrary(pair[1]) {
			continue
		}
		if comparesLongNumbers(out.PHP) && (exceedsMaxInt(pair[0]) || exceedsMaxInt(pair[1])) {
			continue
		}
		if got := CompareVersions(pair[0], pair[1]); got != out.Compare[i] {
			t.Errorf("CompareVersions(%q, %q) = %d, want %d", pair[0], pair[1], got, out.Compare[i])
		}
	}

	for i, pair := range constraintPairs {
		if comparesLongNumbers(out.PHP) && (exceedsMaxInt(pair[0]) || exceedsMaxInt(pair[1])) {
			continue
		}
		a, b := mustParse(t, pair[0]), mustParse(t, pair[1])
		if got := [3]bool{IsSubsetOf(a, b), HaveIntersections(a, b), a.Matches(b)}; got != out.Pairs[i] {
			t.Errorf("%q / %q: subset, intersects, matches = %v, want %v", pair[0], pair[1], got, out.Pairs[i])
		}
	}
}

// differentialCorpus is every version and constraint in the semver cases, plus generated strings that mix
// the tokens Composer's parser treats specially.
func differentialCorpus(t *testing.T) (versions, constraints []string) {
	t.Helper()
	cases, err := loadCases()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, rows := range cases.Providers {
		for _, row := range rows {
			for _, arg := range row.Args {
				collectStrings(arg, func(s string) {
					if !seen[s] {
						seen[s] = true
						versions = append(versions, s)
						constraints = append(constraints, s)
					}
				})
			}
		}
	}

	versionTokens := []string{"0", "1", "2", "10", "007", "99999", "123456", "2024", "01", ".", ".", ".", "-", "_", "+", "x", "X", "*",
		"v", "dev", "-dev", "dev-", "alpha", "a", "beta", "b", "B", "RC", "rc", "p", "pl", "patch", "stable", "STABLE", "@dev",
		"@stable", "#abc", " as ", "master", "foo", "é", "\n", "\t", "\v", ":", "9223372036854775807", "99999999999999999999"}
	constraintTokens := append([]string{" ", ",", ", ", " || ", "|", "^", "~", "~>", ">", "<", ">=", "<=", "=", "==", "!=", "<>", " - ", "-", "as"}, versionTokens...)
	rng := rand.New(rand.NewPCG(4, 2)) // #nosec G404 -- seeded, repeatable test data.
	generate := func(tokens []string) string {
		var b strings.Builder
		for range 1 + rng.IntN(7) {
			b.WriteString(tokens[rng.IntN(len(tokens))])
		}
		return b.String()
	}
	for range 3000 {
		versions = append(versions, generate(versionTokens))
		constraints = append(constraints, generate(constraintTokens))
	}
	return versions, constraints
}

func collectStrings(raw json.RawMessage, add func(string)) {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return
	}
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			add(v)
		case []any:
			for _, item := range v {
				walk(item)
			}
		case map[string]any:
			for _, item := range v {
				walk(item)
			}
		}
	}
	walk(v)
}

func assertAttempt(t *testing.T, label, got string, err error, want phpAttempt[string]) {
	t.Helper()
	switch {
	case want.Error != nil && (err == nil || err.Error() != *want.Error):
		t.Errorf("%s = %q, %v; want error %s", label, got, err, *want.Error)
	case want.OK != nil && (err != nil || got != *want.OK):
		t.Errorf("%s = %q, %v; want %q", label, got, err, *want.OK)
	}
}

// emptyLastComponent reports whether PHP's canonical form of v ends in a dot, which PHP 8.4 drops.
// dependsOnCLibrary reports a version whose version_compare result depends on the OS's C library:
// macOS classifies bytes above 0x7f. Pico follows Linux.
func dependsOnCLibrary(v string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	for i := range len(v) {
		if v[i] >= 0x80 {
			return true
		}
	}
	return false
}

// comparesLongNumbers reports a PHP whose version_compare compares numeric parts of any length (php-src
// GH-25536): 8.4.29, 8.5.14, 8.6.1 and later. Pico, like earlier PHP, caps a part at PHP_INT_MAX.
func comparesLongNumbers(php int) bool {
	return php >= 80601 || (php >= 80514 && php < 80600) || (php >= 80429 && php < 80500)
}

// exceedsMaxInt reports a run of digits above PHP_INT_MAX, the only parts where the two behaviours differ.
func exceedsMaxInt(v string) bool {
	const maxInt = "9223372036854775807"
	for i := 0; i < len(v); {
		if !isDigit(v[i]) {
			i++
			continue
		}
		start := i
		for i < len(v) && isDigit(v[i]) {
			i++
		}
		run := strings.TrimLeft(v[start:i], "0")
		if len(run) > len(maxInt) || (len(run) == len(maxInt) && run > maxInt) {
			return true
		}
	}
	return false
}

func emptyLastComponent(v string) bool {
	return v != "" && v[0] != '#' && !isAlnum(v[len(v)-1])
}

func marshal(t *testing.T, v any) string {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func quote(s string) string { return `"` + s + `"` }
