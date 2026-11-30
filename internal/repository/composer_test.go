package repository

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/WendellAdriel/pico/internal/advisory"
	"github.com/WendellAdriel/pico/internal/version"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// route is one file the metadata server serves. A request whose If-Modified-Since equals lastModified
// gets a 304.
type route struct {
	status       int
	body         string
	lastModified string
	// failConditional answers conditional requests with a 500, as a broken mirror would.
	failConditional bool
}

type metadataServer struct {
	*httptest.Server
	mu     sync.Mutex
	routes map[string]route
	log    map[string][]string
}

func newMetadataServer(t *testing.T, routes map[string]route) *metadataServer {
	t.Helper()
	s := &metadataServer{routes: routes, log: map[string][]string{}}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		client := "php"
		if strings.HasPrefix(r.UserAgent(), "Pico/") {
			client = "go"
		}
		ims := r.Header.Get("If-Modified-Since")
		entry := r.Method + " " + r.URL.RequestURI()
		if ims != "" {
			entry += " if-modified-since " + ims
		}
		s.mu.Lock()
		s.log[client] = append(s.log[client], entry)
		rt, ok := s.routes[r.URL.RequestURI()]
		s.mu.Unlock()
		if !ok {
			http.NotFound(w, r)
			return
		}
		if rt.failConditional && ims != "" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		if rt.lastModified != "" {
			if ims == rt.lastModified {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("Last-Modified", rt.lastModified)
		}
		w.Header().Set("Content-Type", "application/json")
		if rt.status != 0 {
			w.WriteHeader(rt.status)
		}
		_, _ = w.Write([]byte(strings.ReplaceAll(rt.body, "{{url}}", s.URL)))
	}))
	t.Cleanup(s.Close)
	return s
}

// takeLog returns and clears a client's requests, sorted because PHP sends parallel requests in any order.
func (s *metadataServer) takeLog(client string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	log := s.log[client]
	s.log[client] = nil
	slices.Sort(log)
	if log == nil {
		log = []string{}
	}
	return log
}

// call is one repository method call. Op is load, find, names, search or providers.
type call struct {
	Op         string            `json:"op"`
	Names      map[string]string `json:"names,omitempty"`
	Order      []string          `json:"order,omitempty"`
	Acceptable []string          `json:"acceptable,omitempty"`
	Flags      map[string]int    `json:"flags,omitempty"`
	Name       string            `json:"name,omitempty"`
	Constraint *string           `json:"constraint,omitempty"`
	Query      string            `json:"query,omitempty"`
	Mode       int               `json:"mode,omitempty"`
	Partial    bool              `json:"partial,omitempty"`
	Lists      []string          `json:"lists,omitempty"`
}

const composerRepoScript = `
use Composer\Config;
use Composer\IO\BufferIO;
use Composer\Package\AliasPackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Repository\ComposerRepository;
use Composer\Semver\VersionParser;
use Composer\Util\HttpDownloader;
$parser = new VersionParser();
$dumper = new ArrayDumper();
$describe = function ($p) use ($dumper) {
	return $p->getName().' '.$p->getVersion().($p instanceof AliasPackage ? ' alias' : '').' '.json_encode($dumper->dump($p), JSON_UNESCAPED_SLASHES);
};
$out = [];
foreach ($input['runs'] as $run) {
	$io = new BufferIO();
	$config = new Config(false);
	$config->merge(['config' => ['cache-repo-dir' => $input['cacheDir'], 'secure-http' => false]]);
	$repo = new ComposerRepository(['type' => 'composer', 'url' => $input['url']], $io, $config, new HttpDownloader($io, $config));
	$results = [];
	foreach ($run as $c) {
		try {
			switch ($c['op']) {
				case 'load':
					$map = [];
					foreach ($c['order'] as $name) {
						$map[$name] = isset($c['names'][$name]) ? $parser->parseConstraints($c['names'][$name]) : null;
					}
					$res = $repo->loadPackages($map, array_fill_keys($c['acceptable'], true), $c['flags'] ?? []);
					$described = array_values(array_map($describe, $res['packages']));
					sort($described);
					$results[] = ['names' => $res['namesFound'], 'packages' => $described];
					break;
				case 'find':
					$results[] = array_values(array_map($describe, $repo->findPackages($c['name'], $c['constraint'] ?? null)));
					break;
				case 'names':
					$results[] = array_values($repo->getPackageNames($c['name'] ?? null));
					break;
				case 'search':
					$results[] = $repo->search($c['query'], $c['mode'] ?? 0);
					break;
				case 'providers':
					$results[] = array_values($repo->getProviders($c['name']));
					break;
				case 'has':
					$results[] = [$repo->hasSecurityAdvisories(), $repo->hasFilter(), $repo->getFilterLists()];
					break;
				case 'advisories':
					$map = [];
					foreach ($c['order'] as $name) {
						$map[$name] = $parser->parseConstraints($c['names'][$name] ?? '*');
					}
					$res = [];
					foreach ($repo->getSecurityAdvisories($map, $c['partial'] ?? false)['advisories'] as $name => $list) {
						foreach ($list as $a) {
							$res[$name][] = [$a->advisoryId, $a instanceof \Composer\Advisory\SecurityAdvisory, (string) $a->affectedVersions->getPrettyString()];
						}
					}
					$results[] = $res;
					break;
				case 'filter':
					$map = [];
					foreach ($c['order'] as $name) {
						$map[$name] = $parser->parseConstraints($c['names'][$name] ?? '*');
					}
					$res = [];
					foreach ($repo->getFilter($map, $c['lists'])['filter'] as $list => $entries) {
						foreach ($entries as $e) {
							$res[$list][] = [$e->packageName, $e->constraint->getPrettyString(), $e->url, $e->reason, $e->id, $e->source];
						}
					}
					$results[] = $res;
					break;
			}
		} catch (\Exception $e) {
			$results[] = ['error' => $e->getMessage()];
		}
	}
	$out[] = ['results' => $results, 'output' => str_replace("\r\n", "\n", $io->getOutput())];
}
echo json_encode($out, JSON_UNESCAPED_SLASHES);
`

type runOutput struct {
	Results []json.RawMessage `json:"results"`
	Output  string            `json:"output"`
}

// symfonyStyles are the tags BufferIO's undecorated formatter knows and drops; Composer's own styles,
// such as <warning>, stay in its output.
var symfonyStyles = regexp.MustCompile(`</?(?:error|info|comment|question)>`)

// quietIO records normal-verbosity messages as Composer's undecorated BufferIO prints them.
type quietIO struct {
	mu       sync.Mutex
	messages []string
}

func (o *quietIO) Interactive() bool { return false }

func (o *quietIO) WriteErrorAt(v ui.Verbosity, message string) {
	if v > ui.Normal {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.messages = append(o.messages, symfonyStyles.ReplaceAllString(message, "")+"\n")
}

func (o *quietIO) Ask(_ context.Context, _ ui.Question, fallback string) (string, error) {
	return fallback, nil
}

func (o *quietIO) Choose(_ context.Context, _ ui.Question, fallback string) (string, error) {
	return fallback, nil
}

func (o *quietIO) AskSecret(context.Context, ui.Question) (string, error) { return "", nil }

func (o *quietIO) Confirm(_ context.Context, _ ui.Question, fallback bool) (bool, error) {
	return fallback, nil
}

func (o *quietIO) text() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return strings.Join(o.messages, "")
}

// The PHP side sorts loaded packages: Composer adds them in the order parallel downloads finish.

// newGoComposerRepo returns a Go repository for url that caches in cacheDir and writes to io.
func newGoComposerRepo(t *testing.T, url, cacheDir string, io *quietIO) *Composer {
	t.Helper()
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	values, _ := phpjson.DecodeString(`{"config":{"cache-repo-dir":`+jsonString(cacheDir)+`,"secure-http":false}}`, true)
	if err := config.Merge(values, "test"); err != nil {
		t.Fatal(err)
	}
	auth := transport.NewAuth(config, io, nil)
	auth.GitConfig = func(context.Context, string) (string, bool) { return "", false }
	dl, err := transport.New(transport.Settings{MaxJobs: 12, UserAgent: transport.UserAgent(transport.UserAgentInfo{})}, auth, io, transport.NewProxies(func(string) string { return "" }))
	if err != nil {
		t.Fatal(err)
	}
	repo, err := NewComposer(t.Context(), phpjson.Pair("url", url), io, config, dl)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

// runComposerRepo runs the calls of each run against a fresh Go repository sharing one cache directory.
func runComposerRepo(t *testing.T, url, cacheDir string, runs [][]call) []runOutput {
	t.Helper()
	var outputs []runOutput
	for _, run := range runs {
		io := &quietIO{}
		repo := newGoComposerRepo(t, url, cacheDir, io)
		var results []json.RawMessage
		for _, c := range run {
			results = append(results, mustJSON(t, goCall(t, repo, c)))
		}
		outputs = append(outputs, runOutput{Results: results, Output: io.text()})
	}
	return outputs
}

func goCall(t *testing.T, repo *Composer, c call) any {
	t.Helper()
	fail := func(err error) any { return map[string]string{"error": err.Error()} }
	switch c.Op {
	case "load":
		req := LoadRequest{Acceptable: map[string]bool{}, Flags: phpjson.NewArray()}
		for _, name := range c.Order {
			var constraint *string
			if s, ok := c.Names[name]; ok {
				constraint = &s
			}
			req.Names = append(req.Names, Wanted{Name: name, Constraint: parseOrNil(t, constraint)})
		}
		for _, s := range c.Acceptable {
			req.Acceptable[s] = true
		}
		for name, flag := range c.Flags {
			req.Flags.SetString(name, int64(flag))
		}
		res, err := repo.LoadPackages(req)
		if err != nil {
			return fail(err)
		}
		names := res.NamesFound
		if names == nil {
			names = []string{}
		}
		dumped := dumpAll(res.Packages)
		slices.Sort(dumped)
		return map[string]any{"names": names, "packages": dumped}
	case "find":
		found, err := repo.FindPackages(c.Name, parseOrNil(t, c.Constraint))
		if err != nil {
			return fail(err)
		}
		return dumpAll(found)
	case "names":
		names, err := repo.PackageNames(c.Name)
		if err != nil {
			return fail(err)
		}
		if names == nil {
			names = []string{}
		}
		return names
	case "search":
		results, err := repo.Search(c.Query, SearchMode(c.Mode), nil)
		if err != nil {
			return fail(err)
		}
		return searchJSON(results)
	case "providers":
		providers, err := repo.Providers(c.Name)
		if err != nil {
			return fail(err)
		}
		return providersJSON(providers)
	case "has":
		advisories, err := repo.HasSecurityAdvisories()
		if err != nil {
			return fail(err)
		}
		filter, err := repo.HasFilter()
		if err != nil {
			return fail(err)
		}
		lists, err := repo.FilterLists()
		if err != nil {
			return fail(err)
		}
		if lists == nil {
			lists = []string{}
		}
		return []any{advisories, filter, lists}
	case "advisories":
		found, err := repo.SecurityAdvisories(wantedOf(t, c), c.Partial)
		if err != nil {
			return fail(err)
		}
		result := map[string][]any{}
		for _, p := range found {
			for _, a := range p.Advisories {
				result[p.Name] = append(result[p.Name], []any{a.ID, a.Complete, a.Affected.PrettyString()})
			}
		}
		return emptyAsList(result)
	case "filter":
		found, err := repo.Filter(wantedOf(t, c), c.Lists)
		if err != nil {
			return fail(err)
		}
		result := map[string][]any{}
		for _, list := range found {
			for _, e := range list.Entries {
				result[list.Name] = append(result[list.Name], []any{e.PackageName, e.Constraint.PrettyString(), e.URL, e.Reason, e.ID, e.Source})
			}
		}
		return emptyAsList(result)
	}
	t.Fatalf("unknown op %q", c.Op)
	return nil
}

func dumpAll(pkgs []packages.Interface) []string {
	out := []string{}
	for _, p := range pkgs {
		out = append(out, describe(p)+" "+phpjson.MustEncode(packages.Dump(p), phpjson.UnescapedSlashes))
	}
	return out
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func jsonString(s string) string {
	data, _ := json.Marshal(s)
	return string(data)
}

// sameJSON compares two JSON documents by value.
func sameJSON(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	return string(mustMarshal(x)) == string(mustMarshal(y))
}

func mustMarshal(v any) []byte {
	data, _ := json.Marshal(v)
	return data
}

// compareComposerRepo runs the same calls through Composer and Pico against one server, each with its
// own cache, and compares results, messages and requests run by run.
func compareComposerRepo(t *testing.T, server *metadataServer, path string, runs [][]call) {
	t.Helper()
	phpCache, goCache := t.TempDir(), t.TempDir()
	var want []runOutput
	home := t.TempDir()
	testphp.ComposerEnv(t, composerRepoScript, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home, "COMPOSER_HOME=" + filepath.Join(home, ".composer")},
		map[string]any{"url": server.URL + path, "cacheDir": phpCache, "runs": runs}, &want)
	phpLog := server.takeLog("php")
	got := runComposerRepo(t, server.URL+path, goCache, runs)
	goLog := server.takeLog("go")
	if len(got) != len(runs) || len(want) != len(runs) {
		t.Fatalf("got %d Pico and %d Composer runs, want %d", len(got), len(want), len(runs))
	}
	for i := range runs {
		if len(got[i].Results) != len(runs[i]) || len(want[i].Results) != len(runs[i]) {
			t.Fatalf("run %d: got %d Pico and %d Composer results", i, len(got[i].Results), len(want[i].Results))
		}
		for j, c := range runs[i] {
			g, w := got[i].Results[j], want[i].Results[j] // #nosec G602 -- lengths checked above.
			if !sameJSON(g, w) {
				t.Errorf("run %d call %d (%s):\n pico     %s\n composer %s", i, j, c.Op, g, w)
			}
		}
		if got[i].Output != want[i].Output {
			t.Errorf("run %d output:\n pico     %q\n composer %q", i, got[i].Output, want[i].Output)
		}
	}
	if !slices.Equal(goLog, phpLog) {
		t.Errorf("requests:\n pico     %q\n composer %q", goLog, phpLog)
	}
}

// Fetching requirements ahead skips the packages a repository's available-packages list leaves out, as
// loading them does.
func TestPrefetchSkipsPackagesTheRepositoryLacks(t *testing.T) {
	server := newMetadataServer(t, map[string]route{
		"/packages.json": {body: `{"packages":[],"metadata-url":"/p2/%package%.json","available-packages":["acme/p","acme/q"]}`},
		"/p2/acme/p.json": {body: `{"packages":{"acme/p":[{"name":"acme/p","version":"1.0.0",` +
			`"require":{"acme/q":"^1.0","other/lib":"^1.0","php":">=8.1"}}]}}`},
	})
	repo := newGoComposerRepo(t, server.URL, t.TempDir(), &quietIO{})
	req := LoadRequest{Names: []Wanted{{Name: "acme/p"}}, Acceptable: map[string]bool{"stable": true}, Flags: phpjson.NewArray(), Prefetch: true}
	if _, err := repo.LoadPackages(req); err != nil {
		t.Fatal(err)
	}
	for _, f := range repo.ahead {
		<-f.done
	}
	for _, request := range server.takeLog("go") {
		if strings.Contains(request, "other/lib") {
			t.Errorf("fetched a package missing from available-packages: %s", request)
		}
	}
}

func wantedOf(t *testing.T, c call) *advisory.Wanted {
	t.Helper()
	wanted := advisory.NewWanted()
	for _, name := range c.Order {
		constraint := "*"
		if s, ok := c.Names[name]; ok {
			constraint = s
		}
		parsed, err := version.ParseConstraints(constraint)
		if err != nil {
			t.Fatal(err)
		}
		wanted.Set(name, parsed)
	}
	return wanted
}

// emptyAsList encodes an empty map as PHP's json_encode does an empty array.
func emptyAsList(m map[string][]any) any {
	if len(m) == 0 {
		return []any{}
	}
	return m
}
