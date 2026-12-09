package benchmarks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Tool is a package manager under test, started as Argv followed by the scenario's arguments.
type Tool struct {
	Name    string   `json:"name"`
	Version string   `json:"version"`
	Argv    []string `json:"-"`
}

// pico reports whether the tool is Pico, which keeps its packages in a store under the tool home.
func (t Tool) pico() bool { return t.Name == "pico" }

type Run struct {
	WallMS   float64 `json:"wall_ms"`
	UserMS   float64 `json:"user_ms"`
	SystemMS float64 `json:"system_ms"`
	// MaxRSSKB is the peak RSS of the largest single process in the run's tree, not the tree's sum.
	MaxRSSKB int64 `json:"max_rss_kb"`
	// TreeRSSKB is the peak summed RSS of the tool and all its child processes, the memory target's metric.
	TreeRSSKB   int64 `json:"tree_rss_kb"`
	BytesServed int64 `json:"bytes_served,omitempty"`
	ExitCode    int   `json:"exit_code,omitempty"`
}

type Result struct {
	Workload string `json:"workload"`
	Variant  string `json:"variant"`
	Scenario string `json:"scenario"`
	Mode     string `json:"mode"`
	Runs     []Run  `json:"runs,omitempty"`
	// DiskBytes is set for the disk scenario: physical bytes used by all projects plus the tool's cache or store.
	DiskBytes int64  `json:"disk_bytes,omitempty"`
	NotRun    string `json:"not_run,omitempty"`
	// PicoOwned marks runs without scripts or Composer plugins, where wall time is Pico-owned time.
	PicoOwned bool `json:"pico_owned,omitempty"`
	// Outcome is a digest of what the runs produced: the locked set (ResolvedDigest), or an audit's exit code and output.
	Outcome string `json:"outcome,omitempty"`
}

// Suite runs every scenario for one tool. Mode is "mirror" (local mirror, used for targets)
// or "live" (Packagist and GitHub, informational only).
type Suite struct {
	Root      string
	Tool      Tool
	Mode      string
	Runs      int
	WorkDir   string
	MirrorDir string
	// Workloads overrides the target workloads, such as to add the informational ones.
	Workloads []Workload
	// Only, when set, limits the suite to rows whose "workload/variant/scenario" it lists.
	Only []string
	// Baton interleaves this suite with another one, on Side 0 or 1 (see Baton).
	Baton  *Baton
	Side   int
	mirror *Mirror
}

// Workload is a project the suite measures. Committed workloads live in benchmarks/workloads/<name>;
// a workload with Repo is cloned at Commit into .cache/bench/workloads/<name> instead, never committed.
type Workload struct {
	Name   string
	Repo   string
	Commit string
	// Args go to every command of both tools, such as --ignore-platform-req for extensions the machine lacks.
	Args []string
	// Scenarios limits the workload to these scenario names; empty runs them all.
	Scenarios []string
	// NoDefault, when set, is why the workload's own scripts don't run (the default variant is skipped).
	NoDefault string
	// Update is the package the selected update scenario updates with its dependencies.
	Update string
	// NoDists marks a workload whose packages have no dist archives, which only resolves and is never installed.
	NoDists bool
	// Extensions are PHP extensions the workload requires. The bench passes --ignore-platform-req for each
	// one the machine's PHP lacks, to both tools, and lists them in the report.
	Extensions []string
	// OutsideVendor maps packages a custom installer puts outside vendor/ to their folder in the project
	// (vendor/ when plugins are off).
	OutsideVendor map[string]string
	// Generate writes a generated workload's metadata into the mirror and its root into the workload folder.
	Generate func(mirrorDir, dir string) error
}

// Target workloads are the ones section 3's targets are measured on.
var Workloads = []Workload{{Name: "laravel", Update: "laravel/framework"}, {Name: "symfony", Update: "symfony/framework-bundle"}}

// Informational workloads have no target (Phase 15 kickoff decision 1).
var Informational = []Workload{
	{Name: "library", Update: "guzzlehttp/guzzle", NoDefault: "the library has no scripts"},
	{Name: "monica", Repo: "https://github.com/monicahq/monica.git", Commit: "1ee9cabc506de8192280ed9bd4e738955c49aa8f",
		Update: "laravel/framework", Extensions: []string{"bcmath", "intl"}},
	{Name: "mautic", Repo: "https://github.com/mautic/mautic.git", Commit: "f5afd9cda0652818d540f2967beca4e00811425a",
		Extensions: []string{"gd", "imap", "intl", "bcmath"}, OutsideVendor: map[string]string{"mautic/core-lib": "app"},
		NoDefault: "its post-install-cmd runs npm ci and builds assets",
		// Its two git repositories would make a resolution query GitHub, which the mirror can't serve.
		Scenarios: []string{"no-op install", "warm install", "cold install", "prefetch", "offline frozen install",
			"dump-autoload --optimize", "disk, 10 projects", "audit"}},
	{Name: "synthetic", Generate: GenerateSynthetic, NoDists: true, NoDefault: "the synthetic root has no scripts",
		Scenarios: []string{"unlocked resolution", "metadata fetch"}},
}

// workloadNames lists the names of the target workloads.
func workloadNames() []string {
	names := make([]string, len(Workloads))
	for i, w := range Workloads {
		names[i] = w.Name
	}
	return names
}

// WorkloadDir is where a workload's files live.
func WorkloadDir(root string, w Workload) string {
	if w.Repo != "" || w.Generate != nil {
		return filepath.Join(root, ".cache", "bench", "workloads", w.Name)
	}
	return filepath.Join(root, "benchmarks", "workloads", w.Name)
}

// workload finds a workload by name among every workload the suite knows.
func (s *Suite) workload(name string) Workload {
	for _, w := range s.workloads() {
		if w.Name == name {
			return w
		}
	}
	return Workload{Name: name}
}

func (s *Suite) workloads() []Workload {
	if s.Workloads != nil {
		return s.Workloads
	}
	return Workloads
}

// selected reports whether Only, if set, lists the row.
func (s *Suite) selected(workload, variant, scenario string) bool {
	return len(s.Only) == 0 || slices.Contains(s.Only, workload+"/"+variant+"/"+scenario)
}

// runsTargets reports whether the suite runs every target workload, which the workspace scenarios use.
func (s *Suite) runsTargets() bool {
	for _, name := range workloadNames() {
		if !slices.ContainsFunc(s.workloads(), func(w Workload) bool { return w.Name == name }) {
			return false
		}
	}
	return true
}

// file reads a file from the workload's directory.
func (s *Suite) file(workload, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(WorkloadDir(s.Root, s.workload(workload)), name)) // #nosec G304 -- a benchmark workload.
}

// scenario measures one command on a workload.
type scenario struct {
	name string
	run  func(ctx context.Context, workload string, variant Variant) (Result, error)
}

// scenarios lists what each workload and variant runs, in order, for the suite's tool and mode.
func (s *Suite) scenarios() []scenario {
	if s.Mode != "mirror" {
		return []scenario{{"cold install", s.coldInstall}, {"unlocked resolution", s.resolution}}
	}
	list := []scenario{{"no-op install", s.noopInstall}, {"warm install", s.warmInstall}, {"cold install", s.coldInstall}, {"prefetch", s.prefetch}}
	if s.Tool.pico() {
		list = append(list, scenario{"offline frozen install", s.offlineFrozenInstall})
	}
	return append(list, scenario{"unlocked resolution", s.resolution}, scenario{"metadata fetch", s.metadataFetch},
		scenario{"selected update", s.selectedUpdate}, scenario{"dump-autoload --optimize", s.dumpAutoload})
}

// Variant is a set of extra arguments added to every scenario command.
type Variant struct {
	Name string
	Args []string
}

var Variants = []Variant{{Name: "default"}, {Name: "no-scripts", Args: []string{"--no-scripts"}}}

// noPlugins is the variant a workload with plugins also runs, so the plugins' share of a run shows.
var noPlugins = Variant{Name: "no-plugins", Args: []string{"--no-scripts", "--no-plugins"}}

// deadProxy refuses connections, so any request that bypasses the mirror fails the run.
const deadProxy = "http://127.0.0.1:9"

func (s *Suite) Execute(ctx context.Context) ([]Result, error) {
	if s.Baton != nil {
		s.Baton.wait(s.Side)
		defer s.Baton.finish(s.Side)
	}
	if s.Mode == "mirror" {
		stop, err := s.startMirror(ctx)
		if err != nil {
			return nil, err
		}
		defer stop()
	}

	var results []Result
	for _, w := range s.workloads() {
		workload := w.Name
		if w.Generate != nil && s.Mode != "mirror" {
			// Its packages exist only in the local mirror.
			results = append(results, Result{Workload: workload, Variant: "all", Scenario: "all", Mode: s.Mode, NotRun: "mirror mode only"})
			continue
		}
		variants := Variants
		if s.hasPlugins(workload) {
			variants = append(slices.Clone(Variants), noPlugins)
		}
		for _, variant := range variants {
			if len(s.Only) > 0 && !slices.ContainsFunc(s.Only, func(row string) bool { return strings.HasPrefix(row, workload+"/"+variant.Name+"/") }) {
				continue
			}
			if s.Mode == "live" && variant.Name == "default" {
				// Workload scripts need vendor/, and a live install needs GitHub API dist downloads.
				results = append(results, Result{Workload: workload, Variant: variant.Name, Scenario: "all", Mode: s.Mode,
					NotRun: "workload scripts need an installed vendor directory; live runs use the no-scripts variant"})
				continue
			}
			if variant.Name == "default" && w.NoDefault != "" {
				results = append(results, Result{Workload: workload, Variant: variant.Name, Scenario: "all", Mode: s.Mode, NotRun: w.NoDefault})
				continue
			}
			variant.Args = append(slices.Clone(variant.Args), w.Args...)
			for _, scenario := range s.scenarios() {
				if len(w.Scenarios) > 0 && !slices.Contains(w.Scenarios, scenario.name) || !s.selected(workload, variant.Name, scenario.name) {
					continue
				}
				result, err := scenario.run(ctx, workload, variant)
				if err != nil {
					return results, err
				}
				results = append(results, result)
			}
		}
		if s.Mode != "mirror" {
			continue
		}
		if (len(w.Scenarios) == 0 || slices.Contains(w.Scenarios, "disk, 10 projects")) &&
			(s.selected(workload, "no-scripts", "disk, 10 projects") || s.selected(workload, "no-scripts", "multi-project install")) {
			disk, installs, err := s.disk(ctx, workload)
			if err != nil {
				return results, err
			}
			results = append(results, disk, installs)
		}
		if (len(w.Scenarios) == 0 || slices.Contains(w.Scenarios, "audit")) && s.selected(workload, "no-scripts", "audit") {
			result, err := s.audit(ctx, workload)
			if err != nil {
				return results, err
			}
			results = append(results, result)
		}
	}
	workspace := strings.Join(workloadNames(), "+")
	if s.Tool.pico() && s.Mode == "mirror" && s.runsTargets() &&
		(s.selected(workspace, "no-scripts", "workspace warm install") || s.selected(workspace, "no-scripts", "workspace no-op install")) {
		warm, noop, err := s.workspaceInstall(ctx)
		if err != nil {
			return results, err
		}
		results = append(results, warm, noop)
	}
	return results, nil
}

func (s *Suite) startMirror(ctx context.Context) (func(), error) {
	var listen net.ListenConfig
	listener, err := listen.Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	s.mirror = &Mirror{Dir: s.MirrorDir, URL: "http://" + listener.Addr().String()}
	server := &http.Server{Handler: s.mirror, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	return func() { _ = server.Close() }, nil
}

// project copies the workload into a fresh directory and, in mirror mode, points its lock at the mirror.
func (s *Suite) project(workload, name string) (string, error) {
	dir := filepath.Join(s.WorkDir, "projects", name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.CopyFS(dir, os.DirFS(WorkloadDir(s.Root, s.workload(workload)))); err != nil {
		return "", err
	}
	if s.Mode != "mirror" {
		return dir, nil
	}
	lock, err := os.ReadFile(filepath.Join(dir, "composer.lock"))
	if errors.Is(err, os.ErrNotExist) {
		return dir, nil // a generated workload resolves from scratch
	}
	if err != nil {
		return "", err
	}
	rewritten, err := RewriteLock(lock, s.mirror.URL)
	if err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "composer.lock"), rewritten, 0o644) // #nosec G703 -- dir is the suite's own work directory.
}

// home creates an isolated tool home. In mirror mode its global config replaces Packagist with the mirror.
func (s *Suite) home(name string) (string, error) {
	if s.Mode != "mirror" {
		return s.homeWith(name, "")
	}
	return s.homeWith(name, s.mirror.URL)
}

// homeWith creates an isolated tool home whose global config, when repository is set, replaces Packagist with it.
func (s *Suite) homeWith(name, repository string) (string, error) {
	dir := filepath.Join(s.WorkDir, "homes", name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, "composer"), 0o755); err != nil {
		return "", err
	}
	if repository == "" {
		return dir, nil
	}
	config := map[string]any{
		"config":       map[string]any{"secure-http": false},
		"repositories": []any{map[string]any{"type": "composer", "url": repository}, map[string]any{"packagist.org": false}},
	}
	data, err := json.Marshal(config)
	if err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, "composer", "config.json"), data, 0o644)
}

func (s *Suite) env(home string) []string {
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"COMPOSER_HOME=" + filepath.Join(home, "composer"),
		"COMPOSER_CACHE_DIR=" + filepath.Join(home, "cache"),
		"COMPOSER_NO_INTERACTION=1",
		"PICO_STORE_DIR=" + filepath.Join(home, "store"),
	}
	// PICO_STORE_MODE, such as copy, is passed through to compare a mode with the default.
	if mode := os.Getenv("PICO_STORE_MODE"); mode != "" {
		env = append(env, "PICO_STORE_MODE="+mode)
	}
	if s.Mode == "mirror" {
		// Advisory checks would reach Packagist, so mirror runs skip them for every tool.
		// Flex's legacy endpoint mode reads the mirror's copy of its GitHub recipe index.
		env = append(env, "COMPOSER_NO_AUDIT=1", "SYMFONY_ENDPOINT="+s.mirror.URL+"/flex",
			"http_proxy="+deadProxy, "https_proxy="+deadProxy, "HTTP_PROXY="+deadProxy, "HTTPS_PROXY="+deadProxy,
			"no_proxy=127.0.0.1", "NO_PROXY=127.0.0.1")
	}
	if auth := os.Getenv("COMPOSER_AUTH"); auth != "" && s.Mode == "live" {
		env = append(env, "COMPOSER_AUTH="+auth)
	}
	return env
}

func (s *Suite) exec(ctx context.Context, dir, home string, args ...string) (Run, error) {
	run, _, err := s.execAllowing(ctx, dir, home, nil, args...)
	return run, err
}

// execAllowing runs the tool and returns its stdout. An exit code in allowed counts as success, as an audit
// that finds advisories does; the code is in the run.
func (s *Suite) execAllowing(ctx context.Context, dir, home string, allowed []int, args ...string) (Run, []byte, error) {
	argv, launcher, largest, cleanup, err := launch(append(slices.Clone(s.Tool.Argv), args...))
	if err != nil {
		return Run{}, nil, err
	}
	defer cleanup()
	// #nosec G204 -- the tool command comes from the benchmark configuration.
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = s.env(home)
	if s.mirror != nil {
		s.mirror.ResetBytes()
	}
	var stdout, output bytes.Buffer
	cmd.Stdout, cmd.Stderr = io.MultiWriter(&stdout, &output), &output
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return Run{}, nil, err
	}
	stopSampling := sampleTree(cmd.Process.Pid, launcher)
	err = cmd.Wait()
	wall := time.Since(started)
	treeKB := stopSampling()
	code := cmd.ProcessState.ExitCode()
	if err != nil && (code <= 0 || !slices.Contains(allowed, code)) {
		return Run{}, nil, fmt.Errorf("%s %v in %s: %w\n%s", s.Tool.Name, args, dir, err, tail(output.Bytes()))
	}
	largestKB := maxRSSKB(cmd.ProcessState)
	if launcher {
		if largestKB, err = largest(); err != nil {
			return Run{}, nil, err
		}
	}
	run := Run{
		WallMS:   float64(wall.Microseconds()) / 1000,
		UserMS:   float64(cmd.ProcessState.UserTime().Microseconds()) / 1000,
		SystemMS: float64(cmd.ProcessState.SystemTime().Microseconds()) / 1000,
		MaxRSSKB: largestKB,
		// Sampling can miss a short peak that wait4 recorded, so the tree is never reported below the largest process.
		TreeRSSKB: max(treeKB, largestKB),
		ExitCode:  code,
	}
	if s.mirror != nil {
		run.BytesServed = s.mirror.BytesServed()
	}
	return run, stdout.Bytes(), nil
}

func tail(output []byte) []byte {
	if len(output) > 4000 {
		return output[len(output)-4000:]
	}
	return output
}

func (s *Suite) repeat(ctx context.Context, before func() error, dir string, home func() string, args []string) ([]Run, error) {
	runs, _, err := s.repeatChecked(ctx, before, dir, home, args, nil, nil)
	return runs, err
}

// repeatChecked runs the command s.Runs times like repeat, allowing the exit codes in allowed. outcome, when set,
// describes what each run produced; every run must produce the same, which is returned.
func (s *Suite) repeatChecked(ctx context.Context, before func() error, dir string, home func() string, args []string,
	allowed []int, outcome func(Run, []byte) (string, error)) ([]Run, string, error) {
	var runs []Run
	first := ""
	for range s.Runs {
		if err := before(); err != nil {
			return nil, "", err
		}
		run, stdout, err := s.execAllowing(ctx, dir, home(), allowed, args...)
		if err != nil {
			return nil, "", err
		}
		runs = append(runs, run)
		s.handOver()
		if outcome == nil {
			continue
		}
		got, err := outcome(run, stdout)
		if err != nil {
			return nil, "", err
		}
		if len(runs) > 1 && got != first {
			return nil, "", fmt.Errorf("%s %v gave %s, then %s on run %d, in %s", s.Tool.Name, args, first, got, len(runs), dir)
		}
		first = got
	}
	return runs, first, nil
}

func (s *Suite) installed(ctx context.Context, workload string, variant Variant) (string, string, error) {
	name := workload + "-" + variant.Name
	dir, err := s.project(workload, name)
	if err != nil {
		return "", "", err
	}
	home, err := s.home(name)
	if err != nil {
		return "", "", err
	}
	if _, err = s.exec(ctx, dir, home, append([]string{"install"}, variant.Args...)...); err != nil {
		return "", "", err
	}
	return dir, home, s.checkInstalled(workload, dir)
}

// checkInstalled fails the run unless vendor/ holds exactly the workload's locked packages, so a tool that
// installs something else is never timed as if it did the same work.
func (s *Suite) checkInstalled(workload, dir string) error {
	data, err := s.file(workload, "composer.lock")
	if err != nil {
		return err
	}
	lock, err := readLock(data)
	if err != nil {
		return err
	}
	var want []string
	outside := s.workload(workload).OutsideVendor
	for _, p := range append(lock.Packages, lock.PackagesDev...) {
		name := fmt.Sprint(p["name"])
		// The custom installer moves it there, but with --no-plugins it installs in vendor/ like any package.
		if folder, ok := outside[name]; ok {
			if _, err := os.Stat(filepath.Join(dir, "vendor", filepath.FromSlash(name))); err != nil {
				if _, err := os.Stat(filepath.Join(dir, folder, "composer.json")); err != nil {
					return fmt.Errorf("%s did not install %s in %s: %w", s.Tool.Name, name, folder, err)
				}
				continue
			}
		}
		if p["type"] != "metapackage" {
			want = append(want, name)
		}
	}
	// A package is a non-empty folder two levels under vendor/; some dists have no composer.json of their own.
	folders, err := filepath.Glob(filepath.Join(dir, "vendor", "*", "*"))
	if err != nil {
		return err
	}
	var got []string
	for _, folder := range folders {
		entries, err := os.ReadDir(folder)
		if err != nil || len(entries) == 0 {
			continue // a file such as vendor/composer/installed.json, or an empty folder
		}
		rel, err := filepath.Rel(filepath.Join(dir, "vendor"), folder)
		if err != nil {
			return err
		}
		got = append(got, filepath.ToSlash(rel))
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		return fmt.Errorf("%s installed a different package set in %s\n got %v\nwant %v", s.Tool.Name, dir, got, want)
	}
	return nil
}

func (s *Suite) result(workload string, variant Variant, scenario string, runs []Run) Result {
	return Result{Workload: workload, Variant: variant.Name, Scenario: scenario, Mode: s.Mode, Runs: runs,
		PicoOwned: variant.Name == "no-plugins" || variant.Name == "no-scripts" && !s.hasPlugins(workload)}
}

// hasPlugins reports whether the workload's lock installs any Composer plugin.
func (s *Suite) hasPlugins(workload string) bool {
	if s.workload(workload).NoDists {
		return false // a generated graph of plain libraries
	}
	data, err := s.file(workload, "composer.lock")
	if err != nil {
		return true
	}
	lock, err := readLock(data)
	if err != nil {
		return true
	}
	for _, p := range append(lock.Packages, lock.PackagesDev...) {
		if p["type"] == "composer-plugin" {
			return true
		}
	}
	return false
}

// restoreManifest copies the workload's composer.json back over the project's, undoing a bump-after-update.
func (s *Suite) restoreManifest(workload, dir string) error {
	data, err := s.file(workload, "composer.json")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "composer.json"), data, 0o644) // #nosec G306 G703 -- a benchmark project.
}
