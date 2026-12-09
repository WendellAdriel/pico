package benchmarks

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/lock"
)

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
		s.handOver()
	}
	return s.result(workload, variant, "offline frozen install", runs), s.checkInstalled(workload, dir)
}

// resolution removes the lock and resolves again with installed vendor, writing a new lock without installing.
// Mirror runs keep the metadata cache warm and revalidate it. Live runs start each run with an empty cache.
func (s *Suite) resolution(ctx context.Context, workload string, variant Variant) (Result, error) {
	return s.unlocked(ctx, workload, variant, "unlocked resolution", false)
}

// metadataFetch is the unlocked resolution with the tool's cache emptied before each run, so every run
// downloads the metadata it reads from the mirror.
func (s *Suite) metadataFetch(ctx context.Context, workload string, variant Variant) (Result, error) {
	if s.Mode != "mirror" {
		return Result{Workload: workload, Variant: variant.Name, Scenario: "metadata fetch", Mode: s.Mode, NotRun: "mirror mode only"}, nil
	}
	return s.unlocked(ctx, workload, variant, "metadata fetch", true)
}

func (s *Suite) unlocked(ctx context.Context, workload string, variant Variant, scenario string, emptyCache bool) (Result, error) {
	name := workload + "-" + variant.Name + "-" + strings.ReplaceAll(scenario, " ", "-")
	var dir, home string
	var err error
	switch {
	case s.Mode == "mirror" && !s.workload(workload).NoDists:
		dir, home, err = s.installed(ctx, workload, variant)
	case s.Mode == "mirror":
		// Nothing to install: warm the metadata cache with one resolution that isn't measured.
		if dir, err = s.project(workload, name); err == nil {
			if home, err = s.home(name); err == nil {
				_, err = s.exec(ctx, dir, home, append([]string{"update", "--no-install"}, variant.Args...)...)
			}
		}
	default:
		dir, err = s.project(workload, name)
	}
	if err != nil {
		return Result{}, err
	}
	before := func() error {
		if s.Mode == "live" {
			if home, err = s.home(name); err != nil {
				return err
			}
		}
		if emptyCache {
			if err := os.RemoveAll(filepath.Join(home, "cache")); err != nil {
				return err
			}
		}
		// A live project reaches Pico without composer.lock, so Pico doesn't write one.
		for _, name := range []string{"pico.lock", "composer.lock"} {
			if err := os.Remove(filepath.Join(dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
		// bump-after-update rewrites the manifest, so every run starts from the workload's own constraints.
		return s.restoreManifest(workload, dir)
	}
	return s.resolve(ctx, workload, variant, scenario, before, dir, func() string { return home }, append([]string{"update", "--no-install"}, variant.Args...))
}

// selectedUpdate updates one package with its dependencies in the installed, locked project, without
// installing. Each run starts from the installed manifest and locks.
func (s *Suite) selectedUpdate(ctx context.Context, workload string, variant Variant) (Result, error) {
	pkg := s.workload(workload).Update
	if pkg == "" {
		return Result{Workload: workload, Variant: variant.Name, Scenario: "selected update", Mode: s.Mode, NotRun: "the workload names no package to update"}, nil
	}
	dir, home, err := s.installed(ctx, workload, variant)
	if err != nil {
		return Result{}, err
	}
	saved := map[string][]byte{}
	for _, name := range []string{"composer.json", "composer.lock", "pico.lock"} {
		data, err := os.ReadFile(filepath.Join(dir, name)) // #nosec G304 -- a benchmark project.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return Result{}, err
		}
		saved[name] = data
	}
	before := func() error {
		for name, data := range saved {
			path := filepath.Join(dir, name)
			if data == nil {
				if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				continue
			}
			if err := os.WriteFile(path, data, 0o644); err != nil { // #nosec G306 G703 -- a benchmark project.
				return err
			}
		}
		return nil
	}
	args := append([]string{"update", pkg, "--with-dependencies", "--no-install"}, variant.Args...)
	return s.resolve(ctx, workload, variant, "selected update", before, dir, func() string { return home }, args)
}

// audit runs audit --locked --format=json against the mirror's recorded advisories. Only this scenario's
// repository advertises them. Exit codes 1 to 3 (advisories or abandoned packages found) count as success;
// the outcome digest covers the code and stdout, which must match across tools.
func (s *Suite) audit(ctx context.Context, workload string) (Result, error) {
	name := workload + "-audit"
	dir, err := s.project(workload, name)
	if err != nil {
		return Result{}, err
	}
	home, err := s.homeWith(name, s.mirror.URL+"/audit")
	if err != nil {
		return Result{}, err
	}
	digest := func(run Run, stdout []byte) (string, error) {
		sum := sha256.Sum256(stdout)
		return fmt.Sprintf("exit %d, output %x", run.ExitCode, sum[:6]), nil
	}
	runs, outcome, err := s.repeatChecked(ctx, func() error { return nil }, dir, func() string { return home },
		[]string{"audit", "--locked", "--format=json"}, []int{1, 2, 3}, digest)
	if err != nil {
		return Result{}, err
	}
	result := s.result(workload, Variant{Name: "no-scripts"}, "audit", runs)
	result.Outcome = outcome
	return result, nil
}

// resolve runs a resolving command like repeat, and records the digest of the set each run locked. Runs that
// lock different sets fail the scenario, and reports compare the digest across tools and builds.
func (s *Suite) resolve(ctx context.Context, workload string, variant Variant, name string, before func() error, dir string, home func() string, args []string) (Result, error) {
	digest := func(Run, []byte) (string, error) { return ResolvedDigest(dir) }
	runs, outcome, err := s.repeatChecked(ctx, before, dir, home, args, nil, digest)
	if err != nil {
		return Result{}, err
	}
	result := s.result(workload, variant, name, runs)
	result.Outcome = outcome
	return result, nil
}

// ResolvedDigest hashes the sorted name and version of every locked package, from composer.lock or, in a
// Pico project that writes only pico.lock, from pico.lock, so two resolutions can be checked for the same
// result. A project without either has no digest.
func ResolvedDigest(dir string) (string, error) {
	var lines []string
	data, err := os.ReadFile(filepath.Join(dir, "composer.lock")) // #nosec G304 -- a benchmark project.
	switch {
	case err == nil:
		lock, err := readLock(data)
		if err != nil {
			return "", err
		}
		for _, p := range append(lock.Packages, lock.PackagesDev...) {
			lines = append(lines, fmt.Sprint(p["name"], " ", p["version"]))
		}
	case errors.Is(err, os.ErrNotExist):
		data, err = os.ReadFile(filepath.Join(dir, "pico.lock")) // #nosec G304 -- a benchmark project.
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		picoLock, err := lock.ParsePicoLock(data)
		if err != nil {
			return "", err
		}
		for _, p := range picoLock.Packages {
			lines = append(lines, p.Name+" "+p.Version)
		}
	default:
		return "", err
	}
	slices.Sort(lines)
	sum := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return fmt.Sprintf("%x (%d packages)", sum[:6], len(lines)), nil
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
// its side is the warm installs of the workloads one after another. The no-op row then installs again with
// every member up to date.
func (s *Suite) workspaceInstall(ctx context.Context) (Result, Result, error) {
	home, err := s.home("workspace")
	if err != nil {
		return Result{}, Result{}, err
	}
	root := filepath.Join(s.WorkDir, "projects", "workspace")
	var members []string
	for _, workload := range workloadNames() {
		dir, err := s.project(workload, filepath.Join("workspace", "apps", workload))
		if err != nil {
			return Result{}, Result{}, err
		}
		members = append(members, dir)
	}
	if err := os.WriteFile(filepath.Join(root, "pico.config.yaml"), []byte("workspace: [apps/*]\n"), 0o644); err != nil { // #nosec G703 -- the suite's own work directory.
		return Result{}, Result{}, err
	}
	args := []string{"ws", "install", "--no-scripts"}
	if _, err := s.exec(ctx, root, home, args...); err != nil {
		return Result{}, Result{}, err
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
	for i, workload := range workloadNames() {
		if err == nil {
			err = s.checkInstalled(workload, members[i])
		}
	}
	result := s.result(strings.Join(workloadNames(), "+"), Variants[1], "workspace warm install", runs)
	result.PicoOwned = false
	if err != nil {
		return result, Result{}, err
	}
	runs, err = s.repeat(ctx, func() error { return nil }, root, func() string { return home }, args)
	noop := s.result(strings.Join(workloadNames(), "+"), Variants[1], "workspace no-op install", runs)
	noop.PicoOwned = false
	return result, noop, err
}

// disk installs ten copies of the workload with one shared home and measures physical disk use. The second
// result times those installs after the first, which fill vendor/ from a warm cache or store.
func (s *Suite) disk(ctx context.Context, workload string) (Result, Result, error) {
	home, err := s.home(workload + "-disk")
	if err != nil {
		return Result{}, Result{}, err
	}
	paths := []string{filepath.Join(home, "cache"), filepath.Join(home, "store")}
	args := append([]string{"install", "--no-scripts"}, s.workload(workload).Args...)
	var runs []Run
	for i := range 10 {
		dir, err := s.project(workload, fmt.Sprintf("%s-disk-%d", workload, i))
		if err != nil {
			return Result{}, Result{}, err
		}
		run, err := s.exec(ctx, dir, home, args...)
		if err != nil {
			return Result{}, Result{}, err
		}
		if i > 0 {
			runs = append(runs, run)
			s.handOver()
		}
		if err := s.checkInstalled(workload, dir); err != nil {
			return Result{}, Result{}, err
		}
		paths = append(paths, filepath.Join(dir, "vendor"))
	}
	size, err := physicalSize(paths)
	result := Result{Workload: workload, Variant: "no-scripts", Scenario: "disk, 10 projects", Mode: s.Mode, DiskBytes: size}
	return result, s.result(workload, Variant{Name: "no-scripts"}, "multi-project install", runs), err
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
