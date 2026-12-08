package platform

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

// The PHP side of TestRepositoryMatchesComposer: PlatformRepository over a Runtime that answers from
// the facts, the way Composer's own tests mock it.
const repositoryScript = `
use Composer\Package\Dumper\ArrayDumper;
use Composer\Platform\HhvmDetector;
use Composer\Platform\Runtime;
use Composer\Repository\PlatformRepository;

class FactsRuntime extends Runtime
{
	private $facts;
	public function __construct(array $facts) { $this->facts = $facts; }
	public function hasConstant(string $constant, ?string $class = null): bool
	{
		return array_key_exists(ltrim($class.'::'.$constant, ':'), $this->facts['constants']);
	}
	public function getConstant(string $constant, ?string $class = null)
	{
		$name = ltrim($class.'::'.$constant, ':');
		return array_key_exists($name, $this->facts['constants']) ? $this->facts['constants'][$name] : null;
	}
	public function hasFunction(string $fn): bool { return false; }
	// Untyped, so the mocked intl calls work on a PHP without intl.
	public function invoke($callable, array $arguments = [])
	{
		if ($callable === 'curl_version') {
			return array('version' => $this->facts['curlVersion']);
		}
		if ($callable === 'inet_pton') {
			return $this->facts['inetPton'] ? "\0" : false;
		}
		if ($callable === array('ResourceBundle', 'create')) {
			$version = $this->facts['resourceBundleVersion'];
			return $version === null ? null : new class($version) {
				private $version;
				public function __construct($version) { $this->version = $version; }
				public function get($field) { return $this->version; }
			};
		}
		if ($callable === array('IntlChar', 'getUnicodeVersion')) {
			return explode('.', $this->facts['intlUnicodeVersion']);
		}
		throw new \LogicException('unexpected call');
	}
	public function hasClass(string $class): bool
	{
		return ($class === 'ResourceBundle' && $this->facts['resourceBundleVersion'] !== null)
			|| ($class === 'IntlChar' && $this->facts['intlUnicodeVersion'] !== null);
	}
	public function construct(string $class, array $arguments = []): object
	{
		$version = $this->facts['imagickVersion'];
		return new class($version) {
			private $version;
			public function __construct($version) { $this->version = $version; }
			public function getVersion() { return array('versionString' => (string) $this->version); }
		};
	}
	public function getExtensions(): array { return $this->facts['extensions']; }
	public function getExtensionVersion(string $extension): string
	{
		return isset($this->facts['extensionVersions'][$extension]) ? $this->facts['extensionVersions'][$extension] : '0';
	}
	public function getExtensionInfo(string $extension): string
	{
		return isset($this->facts['extensionInfo'][$extension]) ? $this->facts['extensionInfo'][$extension] : '';
	}
}

class FactsHhvmDetector extends HhvmDetector
{
	private $version;
	public function __construct($version) { $this->version = $version; }
	public function getVersion(): ?string { return $this->version; }
}

$dump = function ($package) {
	$links = array();
	foreach (array_merge($package->getReplaces(), $package->getProvides()) as $link) {
		$links[] = (string) $link;
	}
	return array(
		'prettyName' => $package->getPrettyName(),
		'dump' => json_encode((new ArrayDumper())->dump($package), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE),
		'links' => $links,
	);
};
$results = array();
foreach ($input['cases'] as $case) {
	try {
		$repository = new PlatformRepository(array(), $case['overrides'], new FactsRuntime($case['facts']), new FactsHhvmDetector($case['facts']['hhvmVersion']));
		$result = array('packages' => array_map($dump, $repository->getPackages()), 'disabled' => array());
		foreach ($repository->getDisabledPackages() as $package) {
			$result['disabled'][] = $dump($package);
		}
		$result['lastSeenPhp'] = PlatformRepository::getPlatformPhpVersion();
		$results[] = array('ok' => $result);
	} catch (\Exception $e) {
		$results[] = array('error' => $e->getMessage());
	} catch (\Throwable $e) {
		$results[] = array('crash' => get_class($e).': '.$e->getMessage());
	}
}
echo json_encode(array('phpVersionId' => PHP_VERSION_ID, 'results' => $results));
`

type dumped struct {
	PrettyName string   `json:"prettyName"`
	Dump       string   `json:"dump"`
	Links      []string `json:"links"`
}

type repositoryCase struct {
	Name      string          `json:"name"`
	Facts     json.RawMessage `json:"facts"`
	Overrides json.RawMessage `json:"overrides"`
}

func TestRepositoryMatchesComposer(t *testing.T) {
	cases := fixtureCases(t)
	cases = append(cases, overrideCases(t)...)
	cases = append(cases, generatedCases(t, 3000)...)

	var out struct {
		PHPVersionID int64 `json:"phpVersionId"`
		Results      []struct {
			OK *struct {
				Packages    []dumped `json:"packages"`
				Disabled    []dumped `json:"disabled"`
				LastSeenPHP *string  `json:"lastSeenPhp"`
			} `json:"ok"`
			Error *string `json:"error"`
			Crash *string `json:"crash"`
		} `json:"results"`
	}
	testphp.Composer(t, repositoryScript, map[string]any{"cases": cases}, &out)

	for i, c := range cases {
		facts, err := ParseFacts(c.Facts)
		if err != nil {
			t.Fatal(err)
		}
		facts.PHPVersionID = out.PHPVersionID
		overrides := decodeArray(t, c.Overrides)
		got, err := New(facts, overrides)
		want := out.Results[i]
		if want.Crash != nil {
			t.Fatalf("%s: PHP %s", c.Name, *want.Crash)
		}
		if want.Error != nil || err != nil {
			if want.Error == nil || err == nil || err.Error() != *want.Error {
				t.Errorf("%s: error %v, want %s", c.Name, err, phpjson.Deref(want.Error))
			}
			continue
		}
		if g, w := dumpAll(got.Packages), want.OK.Packages; !slices.EqualFunc(g, w, equalDumped) {
			t.Errorf("%s: packages\n got %v\nwant %v", c.Name, g, w)
		}
		if g, w := dumpAll(got.Disabled), want.OK.Disabled; !slices.EqualFunc(g, w, equalDumped) {
			t.Errorf("%s: disabled\n got %v\nwant %v", c.Name, g, w)
		}
		// The last seen php is a static in Composer, so it only says something when this case set it.
		if lastSeen := phpjson.Deref(want.OK.LastSeenPHP); got.PHPVersion != "" && got.PHPVersion != lastSeen {
			t.Errorf("%s: php version %q, want %q", c.Name, got.PHPVersion, lastSeen)
		}
	}
	t.Logf("%d cases", len(cases))
}

// TestComposerExpectations checks the expectations of Composer's PlatformRepositoryTest providers.
func TestComposerExpectations(t *testing.T) {
	var fixture struct {
		Cases []struct {
			Name   string                     `json:"name"`
			Facts  json.RawMessage            `json:"facts"`
			Expect map[string]json.RawMessage `json:"expect"`
		} `json:"cases"`
	}
	readJSON(t, "testdata/composer/cases.json", &fixture)
	for _, c := range fixture.Cases {
		facts, err := ParseFacts(c.Facts)
		if err != nil {
			t.Fatal(err)
		}
		facts.PHPVersionID = 80500
		repo, err := New(facts, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.Name, err)
		}
		libraries := 0
		for _, p := range repo.Packages {
			if strings.HasPrefix(p.Name(), "lib-") {
				libraries++
			}
		}
		expectedLibraries := 0
		for name, raw := range c.Expect {
			var expectation []json.RawMessage
			if raw[0] != '[' {
				expectation = []json.RawMessage{raw}
			} else if err := json.Unmarshal(raw, &expectation); err != nil {
				t.Fatal(err)
			}
			pkg := repo.Find(name)
			var wantVersion string
			if json.Unmarshal(expectation[0], &wantVersion) != nil {
				if pkg != nil {
					t.Errorf("%s: %s should be missing, got %s", c.Name, name, pkg.PrettyVersion())
				}
				continue
			}
			if strings.HasPrefix(name, "lib-") {
				expectedLibraries++
			}
			if pkg == nil {
				t.Errorf("%s: %s is missing", c.Name, name)
				continue
			}
			if pkg.PrettyVersion() != wantVersion {
				t.Errorf("%s: %s is %s, want %s", c.Name, name, pkg.PrettyVersion(), wantVersion)
			}
			for i, linkType := range []string{packages.Replace, packages.Provide} {
				var want []string
				if len(expectation) > i+1 {
					if err := json.Unmarshal(expectation[i+1], &want); err != nil {
						t.Fatal(err)
					}
				}
				var targets []string
				for _, link := range pkg.Links(linkType) {
					targets = append(targets, link.Target)
				}
				if len(expectation) > 1 && !slices.Equal(targets, want) {
					t.Errorf("%s: %s %s %v, want %v", c.Name, name, linkType, targets, want)
				}
			}
		}
		if libraries != expectedLibraries {
			t.Errorf("%s: %d libraries, want %d", c.Name, libraries, expectedLibraries)
		}
	}
}

func fixtureCases(t *testing.T) []repositoryCase {
	var fixture struct {
		Cases []repositoryCase `json:"cases"`
	}
	readJSON(t, "testdata/composer/cases.json", &fixture)
	for i := range fixture.Cases {
		fixture.Cases[i].Overrides = json.RawMessage(`{}`)
	}
	return fixture.Cases
}

// overrideCases puts config.platform overrides, disabled packages and their errors over one platform.
func overrideCases(t *testing.T) []repositoryCase {
	facts := marshal(t, map[string]any{
		"constants":  map[string]any{"PHP_VERSION": "8.2.10-1+ubuntu", "PHP_INT_SIZE": 8, "PHP_DEBUG": false, "PCRE_VERSION": "10.42 2022-12-11"},
		"extensions": []string{"Core", "json", "pcre", "Zend OPcache", "uuid", "mbstring"},
		"extensionVersions": map[string]string{
			"json": "8.2.10", "pcre": "8.2.10", "Zend OPcache": "8.2.10-1", "uuid": "1.2.0", "mbstring": "8.2.10",
		},
		"extensionInfo": map[string]string{"mbstring": "libmbfl version => 1.3.2\noniguruma version => 6.9.8\n"},
		"inetPton":      true,
		"hhvmVersion":   "4.1.0-dev",
	})
	overrides := []string{
		`{}`,
		`{"php": "7.4.0"}`,
		`{"php": "8.2.10"}`,
		`{"PHP": "8.1"}`,
		`{"php": "8.1.2.3"}`,
		`{"php": "7.4.0", "php-64bit": false}`,
		`{"php-64bit": "1.0.0"}`,
		`{"ext-json": false}`,
		`{"ext-json": "1.0.0", "ext-missing": "2.0"}`,
		`{"ext-missing": false}`,
		`{"Ext-Json": "1.0", "ext-json": "2.0"}`,
		`{"ext-json": "1.0", "EXT-JSON": false}`,
		`{"ext-uuid": false, "lib-uuid": "3.0"}`,
		`{"lib-pcre": "10.42"}`,
		`{"lib-mbstring-oniguruma": false}`,
		`{"composer": "1.10.0"}`,
		`{"composer-plugin-api": false, "composer-runtime-api": "2.0.0"}`,
		`{"hhvm": "3.0"}`,
		`{"ext-zend-opcache": "8.2.10"}`,
		`{"php": false}`,
		`{"ext-json": true}`,
		`{"ext-json": null}`,
		`{"ext-json": 1}`,
		`{"ext-json": 1.5}`,
		`{"ext-json": 2.0}`,
		`{"ext-json": ["1.0", {"a": "it's"}]}`,
		`{"ext-json": {"version": "1.0"}}`,
		`{"bad name": "1.0"}`,
		`{"vendor/package": "1.0"}`,
		`{"ext-json": "not a version"}`,
		`{"ext-json": ""}`,
		`{"php": "dev-main"}`,
	}
	cases := make([]repositoryCase, len(overrides))
	for i, o := range overrides {
		cases[i] = repositoryCase{Name: "override " + o, Facts: facts, Overrides: json.RawMessage(o)}
	}
	return cases
}

// generatedCases builds extension info text from the lines PlatformRepository parses, with versions
// that do and do not normalize, line endings, and missing values.
func generatedCases(t *testing.T, n int) []repositoryCase {
	rng := rand.New(rand.NewPCG(4, 4)) // #nosec G404 -- seeded, repeatable test data.
	pick := func(options ...string) string { return options[rng.IntN(len(options))] }
	versions := []string{
		"1.2.3", "1.0.2k", "1.1.1g", "3.0.2", "3.0.0-beta1", "1.0.1t-fips", "1.1.1-pre9", "9c", "2019c", "2020a", "537",
		"0-9-1", "1.0.6, 6-Sept-2010", "", " ", "1.2 ", "x.y", "10.42 2022-12-11", "2.9.14", "1.4.3", "6.9.0", "15.0.2",
		"14.3 (Ubuntu 14.3-1.pgdg22.04+1)", "mysqlnd 8.1.2 ", "ß1.0", "1.2.3.4.5", "v2.0", "2018.03", "2023.3.system", "70.1",
	}
	version := func() string { return pick(versions...) }
	lines := []func() string{
		func() string { return "librabbitmq version => " + version() },
		func() string { return "AMQP protocol version => " + pick("0-9-1", "1-0", version()) },
		func() string { return "BZip2 Version => " + version() + pick(",", ", 6-Sept-2010", "") },
		func() string {
			return "SSL Version => " + pick("OpenSSL/", "LibreSSL/", "GnuTLS/", "NSS/", "(SecureTransport) OpenSSL/", "(SecureTransport) LibreSSL/", "Schannel", "OpenSSL") + version() + pick("", "\r")
		},
		func() string {
			return "libSSH Version => " + pick("libssh2/", "libssh/", "") + version() + pick("", "/openssl/zlib")
		},
		func() string { return "ZLib Version => " + version() },
		func() string { return "timelib version => " + version() },
		func() string { return "Timezone Database => " + pick("internal", "external", "bundled") },
		func() string { return `"Olson" Timezone Database Version => ` + version() },
		func() string { return "libmagic => " + version() },
		func() string { return "libJPEG Version => " + version() + pick("", " compatible") },
		func() string { return "libPNG Version => " + version() },
		func() string { return "FreeType Version => " + version() },
		func() string { return "libXpm Version => " + pick("30411", "30512", "x", "999999") },
		func() string { return "ICU version => " + version() },
		func() string { return "ICU TZData version => " + version() },
		func() string { return "Vendor Version => " + pick("20446", "30401", "x") },
		func() string { return "Vendor Name => " + pick("OpenLDAP", "Bad Name", "") },
		func() string { return "libmbfl version => " + version() },
		func() string { return pick("oniguruma", "Multibyte regex (oniguruma)") + " version => " + version() },
		func() string { return "libmemcached version => " + version() },
		func() string { return "PCRE Unicode Version => " + version() },
		func() string {
			return pick("Client API version", "Version") + " => mysqlnd " + version() + " - 20180412"
		},
		func() string { return "libmongoc bundled version => " + version() },
		func() string { return "libbson bundled version => " + version() },
		func() string { return "PostgreSQL(libpq) Version => " + version() },
		func() string { return "libpq => " + version() + " => " + version() },
		func() string { return "SQLite Library => " + version() },
		func() string { return "libssh2 version => " + version() },
		func() string { return "libxslt compiled against libxml Version => " + version() },
		func() string { return "LibYAML Version => " + version() },
		func() string { return "Linked Version => " + version() },
		func() string { return "Directive => Local Value => Master Value" },
	}
	extensions := []string{
		"amqp", "bz2", "curl", "date", "fileinfo", "gd", "gmp", "iconv", "intl", "imagick", "ldap", "libxml", "mbstring",
		"memcached", "openssl", "pcre", "mysqlnd", "pdo_mysql", "mongodb", "pgsql", "pdo_pgsql", "pq", "rdkafka", "libsodium",
		"sodium", "sqlite3", "pdo_sqlite", "ssh2", "xsl", "yaml", "zip", "zlib", "timezonedb", "dom", "SimpleXML", "xml",
		"xmlwriter", "uuid", "Zend OPcache",
	}
	constants := map[string]func() any{
		"GD_VERSION": func() any { return version() }, "GMP_VERSION": func() any { return version() },
		"ICONV_VERSION": func() any { return version() }, "INTL_ICU_VERSION": func() any { return version() },
		"LIBXML_DOTTED_VERSION": func() any { return version() }, "PCRE_VERSION": func() any { return version() + pick("", "\v2022", " 2022") },
		"OPENSSL_VERSION_TEXT": func() any {
			return pick("OpenSSL ", "LibreSSL ", "", "openssl\t", "OpenSSL\v") + version() + pick("  21 Apr 2020", "", " (Library: x)")
		},
		"PGSQL_LIBPQ_VERSION": func() any { return version() }, "RD_KAFKA_VERSION": func() any { return rng.Int64N(0x7FFFFFFF) },
		"SODIUM_LIBRARY_VERSION": func() any { return version() }, "LIBXSLT_DOTTED_VERSION": func() any { return version() },
		"ZLIB_VERSION": func() any { return version() }, "ZipArchive::LIBZIP_VERSION": func() any { return version() },
		"MB_ONIGURUMA_VERSION": func() any { return version() }, "AF_INET6": func() any { return 10 },
		"PHP_ZTS": func() any { return rng.IntN(2) }, "PHP_DEBUG": func() any { return rng.IntN(2) == 0 },
		"PHP_INT_SIZE": func() any { return 4 + 4*rng.IntN(2) },
	}
	ownConstants := map[string]string{
		"gd": "GD_VERSION", "gmp": "GMP_VERSION", "iconv": "ICONV_VERSION", "libxml": "LIBXML_DOTTED_VERSION",
		"openssl": "OPENSSL_VERSION_TEXT", "pcre": "PCRE_VERSION", "xsl": "LIBXSLT_DOTTED_VERSION",
	}
	names := make([]string, 0, len(constants))
	for name := range constants {
		names = append(names, name)
	}
	slices.Sort(names)

	cases := make([]repositoryCase, n)
	for i := range cases {
		facts := map[string]any{"inetPton": rng.IntN(2) == 0}
		consts := map[string]any{"PHP_VERSION": pick("8.3.1", "7.4.33-nmm1", "8.4.0RC1", "8.1.2-1ubuntu2.19")}
		for _, name := range names {
			if rng.IntN(3) == 0 {
				consts[name] = constants[name]()
			}
		}
		facts["constants"] = consts
		var loaded []string
		versions := map[string]string{}
		info := map[string]string{}
		for range 1 + rng.IntN(6) {
			name := pick(extensions...)
			if slices.Contains(loaded, name) {
				continue
			}
			loaded = append(loaded, name)
			// A loaded extension always defines its own constants.
			if constant, ok := ownConstants[name]; ok {
				consts[constant] = constants[constant]()
			}
			versions[name] = pick("8.3.1", "1.0.0", "2.1.0-dev", "0.9.1-beta", "7.4.33-nmm1", "abc", "1.2.3.4.5")
			var text []string
			for range rng.IntN(8) {
				text = append(text, lines[rng.IntN(len(lines))]())
			}
			info[name] = "\n" + name + "\n\n" + strings.Join(text, pick("\n", "\r\n")) + "\n"
		}
		facts["extensions"], facts["extensionVersions"], facts["extensionInfo"] = loaded, versions, info
		for _, field := range []string{"curlVersion", "resourceBundleVersion", "hhvmVersion"} {
			if rng.IntN(2) == 0 {
				facts[field] = version()
			}
		}
		// The probe keeps the first three parts of IntlChar::getUnicodeVersion(), as Composer does.
		if rng.IntN(2) == 0 {
			facts["intlUnicodeVersion"] = pick("15.1.0", "14.0", "x.0.0")
		}
		if rng.IntN(2) == 0 {
			facts["imagickVersion"] = "ImageMagick " + pick("6.2.9 08/24/06 Q16", "7.0.8-34 Q16 x86_64", "x", "7.1") + " https://imagemagick.org"
		}
		cases[i] = repositoryCase{Name: fmt.Sprintf("generated %d", i), Facts: marshal(t, facts), Overrides: json.RawMessage(`{}`)}
	}
	return cases
}

func dumpAll(list []*packages.Package) []dumped {
	out := make([]dumped, len(list))
	for i, p := range list {
		var links []string
		for _, linkType := range []string{packages.Replace, packages.Provide} {
			for _, link := range p.Links(linkType) {
				links = append(links, link.String())
			}
		}
		out[i] = dumped{
			PrettyName: p.PrettyName(),
			Dump:       phpjson.MustEncode(packages.Dump(p), phpjson.UnescapedSlashes|phpjson.UnescapedUnicode),
			Links:      links,
		}
	}
	return out
}

func equalDumped(a, b dumped) bool {
	return a.PrettyName == b.PrettyName && a.Dump == b.Dump && slices.Equal(a.Links, b.Links)
}

func decodeArray(t *testing.T, raw json.RawMessage) *phpjson.Array {
	t.Helper()
	decoded, err := phpjson.Decode(raw, true)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := decoded.(*phpjson.Array); ok {
		return a
	}
	return phpjson.NewArray()
}

func readJSON(t *testing.T, path string, v any) {
	t.Helper()
	data, err := os.ReadFile(path) // #nosec G304 -- fixed test fixture path.
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, v); err != nil {
		t.Fatal(err)
	}
}

// marshal encodes facts, filling the fields the PHP runtime reads with their empty values.
func marshal(t *testing.T, facts map[string]any) json.RawMessage {
	t.Helper()
	for _, field := range []string{"curlVersion", "resourceBundleVersion", "intlUnicodeVersion", "imagickVersion", "hhvmVersion"} {
		if _, ok := facts[field]; !ok {
			facts[field] = nil
		}
	}
	data, err := json.Marshal(facts)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// The PHP side of TestProbeMatchesComposer: Composer's PlatformRepository on the real runtime.
const realPlatformScript = `
use Composer\Package\Dumper\ArrayDumper;
use Composer\Repository\PlatformRepository;

$packages = array();
foreach ((new PlatformRepository())->getPackages() as $package) {
	$links = array();
	foreach (array_merge($package->getReplaces(), $package->getProvides()) as $link) {
		$links[] = (string) $link;
	}
	$packages[] = array(
		'prettyName' => $package->getPrettyName(),
		'dump' => json_encode((new ArrayDumper())->dump($package), JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE),
		'links' => $links,
	);
}
echo json_encode($packages);
`

// TestProbeMatchesComposer probes the test PHP and compares the platform with Composer's on that PHP.
// PICO_TEST_PHP picks another PHP, such as an old one.
func TestProbeMatchesComposer(t *testing.T) {
	var want []dumped
	testphp.Composer(t, realPlatformScript, map[string]any{}, &want)
	facts, err := Probe(t.Context(), testphp.Binary(), nil)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := New(facts, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := dumpAll(repo.Packages)
	if !slices.EqualFunc(got, want, equalDumped) {
		for i := range max(len(got), len(want)) {
			var g, w dumped
			if i < len(got) {
				g = got[i]
			}
			if i < len(want) {
				w = want[i]
			}
			if !equalDumped(g, w) {
				t.Errorf("package %d\n got %v\nwant %v", i, g, w)
			}
		}
	}
	t.Logf("%d packages from %d extensions", len(got), len(facts.Extensions))
}
