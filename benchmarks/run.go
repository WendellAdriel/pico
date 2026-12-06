package benchmarks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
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
	mirror    *Mirror
}

var Workloads = []string{"laravel", "symfony"}

// scenario measures one command on a workload.
type scenario func(ctx context.Context, workload string, variant Variant) (Result, error)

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
	if s.Mode == "mirror" {
		stop, err := s.startMirror(ctx)
		if err != nil {
			return nil, err
		}
		defer stop()
	}

	var results []Result
	for _, workload := range Workloads {
		variants := Variants
		if s.hasPlugins(workload) {
			variants = append(slices.Clone(Variants), noPlugins)
		}
		for _, variant := range variants {
			if s.Mode == "live" && variant.Name == "default" {
				// Workload scripts need vendor/, and a live install needs GitHub API dist downloads.
				results = append(results, Result{Workload: workload, Variant: variant.Name, Scenario: "all", Mode: s.Mode,
					NotRun: "workload scripts need an installed vendor directory; live runs use the no-scripts variant"})
				continue
			}
			scenarios := []scenario{s.coldInstall}
			if s.Mode == "mirror" {
				scenarios = []scenario{s.noopInstall, s.warmInstall, s.coldInstall, s.prefetch}
			}
			if s.Tool.pico() && s.Mode == "mirror" {
				scenarios = append(scenarios, s.offlineFrozenInstall)
			}
			scenarios = append(scenarios, s.resolution)
			if s.Mode == "mirror" {
				scenarios = append(scenarios, s.dumpAutoload)
			}
			for _, scenario := range scenarios {
				result, err := scenario(ctx, workload, variant)
				if err != nil {
					return results, err
				}
				results = append(results, result)
			}
		}
		if s.Mode == "mirror" {
			result, err := s.disk(ctx, workload)
			if err != nil {
				return results, err
			}
			results = append(results, result)
		}
	}
	if s.Tool.pico() && s.Mode == "mirror" {
		result, err := s.workspaceInstall(ctx)
		if err != nil {
			return results, err
		}
		results = append(results, result)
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
	if err := os.CopyFS(dir, os.DirFS(filepath.Join(s.Root, "benchmarks", "workloads", workload))); err != nil {
		return "", err
	}
	if s.Mode != "mirror" {
		return dir, nil
	}
	lock, err := os.ReadFile(filepath.Join(dir, "composer.lock"))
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
	dir := filepath.Join(s.WorkDir, "homes", name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Join(dir, "composer"), 0o755); err != nil {
		return "", err
	}
	if s.Mode != "mirror" {
		return dir, nil
	}
	config := map[string]any{
		"config":       map[string]any{"secure-http": false},
		"repositories": []any{map[string]any{"type": "composer", "url": s.mirror.URL}, map[string]any{"packagist.org": false}},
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
	return s.execEnv(ctx, dir, home, nil, args...)
}

// execEnv runs the tool with extra environment variables.
func (s *Suite) execEnv(ctx context.Context, dir, home string, extraEnv []string, args ...string) (Run, error) {
	argv, launcher, largest, cleanup, err := launch(append(slices.Clone(s.Tool.Argv), args...))
	if err != nil {
		return Run{}, err
	}
	defer cleanup()
	// #nosec G204 -- the tool command comes from the benchmark configuration.
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Env = append(s.env(home), extraEnv...)
	if s.mirror != nil {
		s.mirror.ResetBytes()
	}
	var output bytes.Buffer
	cmd.Stdout, cmd.Stderr = &output, &output
	started := time.Now()
	if err := cmd.Start(); err != nil {
		return Run{}, err
	}
	stopSampling := sampleTree(cmd.Process.Pid, launcher)
	err = cmd.Wait()
	wall := time.Since(started)
	treeKB := stopSampling()
	if err != nil {
		return Run{}, fmt.Errorf("%s %v in %s: %w\n%s", s.Tool.Name, args, dir, err, tail(output.Bytes()))
	}
	largestKB := maxRSSKB(cmd.ProcessState)
	if launcher {
		if largestKB, err = largest(); err != nil {
			return Run{}, err
		}
	}
	run := Run{
		WallMS:   float64(wall.Microseconds()) / 1000,
		UserMS:   float64(cmd.ProcessState.UserTime().Microseconds()) / 1000,
		SystemMS: float64(cmd.ProcessState.SystemTime().Microseconds()) / 1000,
		MaxRSSKB: largestKB,
		// Sampling can miss a short peak that wait4 recorded, so the tree is never reported below the largest process.
		TreeRSSKB: max(treeKB, largestKB),
	}
	if s.mirror != nil {
		run.BytesServed = s.mirror.BytesServed()
	}
	return run, nil
}

func tail(output []byte) []byte {
	if len(output) > 4000 {
		return output[len(output)-4000:]
	}
	return output
}

func (s *Suite) repeat(ctx context.Context, before func() error, dir string, home func() string, args []string) ([]Run, error) {
	var runs []Run
	for range s.Runs {
		if err := before(); err != nil {
			return nil, err
		}
		run, err := s.exec(ctx, dir, home(), args...)
		if err != nil {
			return nil, err
		}
		runs = append(runs, run)
	}
	return runs, nil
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
	data, err := os.ReadFile(filepath.Join(s.Root, "benchmarks", "workloads", workload, "composer.lock"))
	if err != nil {
		return err
	}
	lock, err := readLock(data)
	if err != nil {
		return err
	}
	var want []string
	for _, p := range append(lock.Packages, lock.PackagesDev...) {
		if p["type"] != "metapackage" {
			want = append(want, fmt.Sprint(p["name"]))
		}
	}
	manifests, err := filepath.Glob(filepath.Join(dir, "vendor", "*", "*", "composer.json"))
	if err != nil {
		return err
	}
	var got []string
	for _, manifest := range manifests {
		rel, err := filepath.Rel(filepath.Join(dir, "vendor"), filepath.Dir(manifest))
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

func (s *Suite) noopInstall(ctx context.Context, workload string, variant Variant) (Result, error) {
	dir, home, err := s.installed(ctx, workload, variant)
	if err != nil {
		return Result{}, err
	}
	runs, err := s.repeat(ctx, func() error { return nil }, dir, func() string { return home }, append([]string{"install"}, variant.Args...))
	return s.result(workload, variant, "no-op install", runs), err
}

func (s *Suite) warmInstall(ctx context.Context, workload string, variant Variant) (Result, error) {
	dir, home, err := s.installed(ctx, workload, variant)
	if err != nil {
		return Result{}, err
	}
	removeVendor := func() error { return os.RemoveAll(filepath.Join(dir, "vendor")) }
	runs, err := s.repeat(ctx, removeVendor, dir, func() string { return home }, append([]string{"install"}, variant.Args...))
	if err == nil {
		err = s.checkInstalled(workload, dir)
	}
	return s.result(workload, variant, "warm install", runs), err
}

func (s *Suite) coldInstall(ctx context.Context, workload string, variant Variant) (Result, error) {
	if s.Mode == "live" && os.Getenv("COMPOSER_AUTH") == "" {
		return Result{Workload: workload, Variant: variant.Name, Scenario: "cold install", Mode: s.Mode,
			NotRun: "needs COMPOSER_AUTH with a GitHub token: locked dists use api.github.com, which allows 60 unauthenticated requests per hour"}, nil
	}
	name := workload + "-" + variant.Name + "-cold"
	dir := filepath.Join(s.WorkDir, "projects", name)
	var home string
	// Each run gets a new project copy too, so files written by earlier runs' scripts cannot carry over.
	fresh := func() error {
		if _, err := s.project(workload, name); err != nil {
			return err
		}
		var err error
		home, err = s.home(name)
		return err
	}
	runs, err := s.repeat(ctx, fresh, dir, func() string { return home }, append([]string{"install"}, variant.Args...))
	if err == nil {
		err = s.checkInstalled(workload, dir)
	}
	return s.result(workload, variant, "cold install", runs), err
}

// prefetch fills an empty home's cache or store from the lock without installing, as a CI cache step
// does. Pico runs it with --frozen, which needs the committed pico.lock, so each copy gets the one the
// installed project wrote.
func (s *Suite) prefetch(ctx context.Context, workload string, variant Variant) (Result, error) {
	args := []string{"install", "--download-only", "--no-scripts"}
	var picoLock []byte
	if s.Tool.pico() {
		installed, _, err := s.installed(ctx, workload, variant)
		if err != nil {
			return Result{}, err
		}
		if picoLock, err = os.ReadFile(filepath.Join(installed, "pico.lock")); err != nil { // #nosec G304 -- the benchmark's own project.
			return Result{}, err
		}
		args = []string{"install", "--frozen", "--download-only", "--no-scripts"}
	}
	name := workload + "-" + variant.Name + "-prefetch"
	dir := filepath.Join(s.WorkDir, "projects", name)
	var home string
	fresh := func() error {
		if _, err := s.project(workload, name); err != nil {
			return err
		}
		if picoLock != nil {
			if err := os.WriteFile(filepath.Join(dir, "pico.lock"), picoLock, 0o644); err != nil { // #nosec G306 G703 -- a benchmark project.
				return err
			}
		}
		var err error
		home, err = s.home(name)
		return err
	}
	runs, err := s.repeat(ctx, fresh, dir, func() string { return home }, append(args, variant.Args...))
	if err == nil {
		// A prefetch that installed packages did other work than the scenario measures.
		if _, statErr := os.Stat(filepath.Join(dir, "vendor", "composer", "installed.json")); statErr == nil {
			err = fmt.Errorf("%s installed packages during a prefetch in %s", s.Tool.Name, dir)
		}
	}
	return s.result(workload, variant, "prefetch", runs), err
}

// offlineFrozenInstall reinstalls vendor/ from Pico's store with --frozen --offline, as CI does after
// restoring its cache.
func (s *Suite) offlineFrozenInstall(ctx context.Context, workload string, variant Variant) (Result, error) {
	dir, home, err := s.installed(ctx, workload, variant)
	if err != nil {
		return Result{}, err
	}
	var runs []Run
	for range s.Runs {
		if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
			return Result{}, err
		}
		run, err := s.exec(ctx, dir, home, append([]string{"install", "--frozen", "--offline"}, variant.Args...)...)
		if err != nil {
			return Result{}, err
		}
		runs = append(runs, run)
	}
	return s.result(workload, variant, "offline frozen install", runs), s.checkInstalled(workload, dir)
}

// resolution removes the lock and resolves again with installed vendor, writing a new lock without installing.
// Mirror runs keep the metadata cache warm and revalidate it. Live runs start each run with an empty cache.
func (s *Suite) resolution(ctx context.Context, workload string, variant Variant) (Result, error) {
	if s.Tool.pico() && s.bumpsAfterUpdate(workload) {
		return Result{Workload: workload, Variant: variant.Name, Scenario: "unlocked resolution", Mode: s.Mode,
			NotRun: "the workload sets bump-after-update, which Pico cannot do yet"}, nil
	}
	var dir, home string
	var err error
	if s.Mode == "mirror" {
		dir, home, err = s.installed(ctx, workload, variant)
	} else {
		dir, err = s.project(workload, workload+"-"+variant.Name+"-resolution")
	}
	if err != nil {
		return Result{}, err
	}
	name := workload + "-" + variant.Name + "-resolution"
	before := func() error {
		if s.Mode == "live" {
			if home, err = s.home(name); err != nil {
				return err
			}
		}
		// A live project reaches Pico without composer.lock, so Pico doesn't write one.
		for _, name := range []string{"pico.lock", "composer.lock"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		return nil
	}
	runs, err := s.repeat(ctx, before, dir, func() string { return home }, append([]string{"update", "--no-install"}, variant.Args...))
	return s.result(workload, variant, "unlocked resolution", runs), err
}

func (s *Suite) dumpAutoload(ctx context.Context, workload string, variant Variant) (Result, error) {
	dir, home, err := s.installed(ctx, workload, variant)
	if err != nil {
		return Result{}, err
	}
	runs, err := s.repeat(ctx, func() error { return nil }, dir, func() string { return home }, append([]string{"dump-autoload", "--optimize"}, variant.Args...))
	return s.result(workload, variant, "dump-autoload --optimize", runs), err
}

// workspaceInstall times pico ws install on a workspace of every workload, each member with vendor/
// removed and its packages in the store, as the warm install times one project. Composer has no workspace;
// its side is the warm installs of the workloads one after another.
func (s *Suite) workspaceInstall(ctx context.Context) (Result, error) {
	home, err := s.home("workspace")
	if err != nil {
		return Result{}, err
	}
	root := filepath.Join(s.WorkDir, "projects", "workspace")
	var members []string
	for _, workload := range Workloads {
		dir, err := s.project(workload, filepath.Join("workspace", "apps", workload))
		if err != nil {
			return Result{}, err
		}
		members = append(members, dir)
	}
	if err := os.WriteFile(filepath.Join(root, "pico.config.yaml"), []byte("workspace: [apps/*]\n"), 0o644); err != nil { // #nosec G703 -- the suite's own work directory.
		return Result{}, err
	}
	args := []string{"ws", "install", "--no-scripts"}
	if _, err := s.exec(ctx, root, home, args...); err != nil {
		return Result{}, err
	}
	removeVendor := func() error {
		for _, dir := range members {
			if err := os.RemoveAll(filepath.Join(dir, "vendor")); err != nil {
				return err
			}
		}
		return nil
	}
	runs, err := s.repeat(ctx, removeVendor, root, func() string { return home }, args)
	for i, workload := range Workloads {
		if err == nil {
			err = s.checkInstalled(workload, members[i])
		}
	}
	result := s.result(strings.Join(Workloads, "+"), Variants[1], "workspace warm install", runs)
	result.PicoOwned = false
	return result, err
}

// disk installs ten copies of the workload with one shared home and measures physical disk use.
func (s *Suite) disk(ctx context.Context, workload string) (Result, error) {
	home, err := s.home(workload + "-disk")
	if err != nil {
		return Result{}, err
	}
	paths := []string{filepath.Join(home, "cache"), filepath.Join(home, "store")}
	args := []string{"install", "--no-scripts"}
	for i := range 10 {
		dir, err := s.project(workload, fmt.Sprintf("%s-disk-%d", workload, i))
		if err != nil {
			return Result{}, err
		}
		if _, err := s.exec(ctx, dir, home, args...); err != nil {
			return Result{}, err
		}
		if err := s.checkInstalled(workload, dir); err != nil {
			return Result{}, err
		}
		paths = append(paths, filepath.Join(dir, "vendor"))
	}
	size, err := physicalSize(paths)
	result := Result{Workload: workload, Variant: "no-scripts", Scenario: "disk, 10 projects", Mode: s.Mode, DiskBytes: size}
	return result, err
}

func (s *Suite) result(workload string, variant Variant, scenario string, runs []Run) Result {
	return Result{Workload: workload, Variant: variant.Name, Scenario: scenario, Mode: s.Mode, Runs: runs,
		PicoOwned: variant.Name == "no-plugins" || variant.Name == "no-scripts" && !s.hasPlugins(workload)}
}

// hasPlugins reports whether the workload's lock installs any Composer plugin.
func (s *Suite) hasPlugins(workload string) bool {
	data, err := os.ReadFile(filepath.Join(s.Root, "benchmarks", "workloads", workload, "composer.lock"))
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

// bumpsAfterUpdate reports whether the workload's composer.json turns on bump-after-update.
func (s *Suite) bumpsAfterUpdate(workload string) bool {
	data, err := os.ReadFile(filepath.Join(s.Root, "benchmarks", "workloads", workload, "composer.json"))
	if err != nil {
		return false
	}
	var manifest struct {
		Config struct {
			Bump any `json:"bump-after-update"`
		} `json:"config"`
	}
	if json.Unmarshal(data, &manifest) != nil {
		return false
	}
	return manifest.Config.Bump != nil && manifest.Config.Bump != false
}

// physicalSize sums allocated blocks under paths, counting each hard-linked file once.
func physicalSize(paths []string) (int64, error) {
	seen := map[fileID]bool{}
	var total int64
	for _, root := range paths {
		err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := os.Lstat(path)
			if err != nil {
				return err
			}
			id, blocks, err := allocation(path, info)
			if err != nil {
				return err
			}
			if !seen[id] {
				seen[id] = true
				total += blocks
			}
			return nil
		})
		if err != nil && !os.IsNotExist(err) {
			return 0, err
		}
	}
	return total, nil
}
