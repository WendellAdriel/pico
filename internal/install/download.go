package install

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
)

// downloadJobs is how many packages are fetched and unpacked at once. The transport keeps HTTP requests to
// COMPOSER_MAX_PARALLEL_HTTP, so this only bounds the unpacking, which is disk and CPU work. Past 16, more
// jobs on a many-core machine add memory and no speed.
var downloadJobs = min(max(12, 2*runtime.GOMAXPROCS(0)), 16)

// downloadAll fetches every operation's package before any changes, as Composer queues all downloads
// first. Downloads run in parallel, and the first failure in operation order is returned.
func (m *Manager) downloadAll(local resolve.LocalRepository, operations []resolve.Operation) error {
	// A plugin's installer answers install paths in the plugin host, which takes one call at a time, so
	// they are cached here before the downloads run in parallel.
	for _, operation := range operations {
		if operation.Type() != "install" && operation.Type() != "update" {
			continue
		}
		target, _ := targetOf(operation)
		if _, err := m.InstallPath(target); err != nil {
			return err
		}
	}
	operations = m.fetchStored(operations)
	errs := make([]error, len(operations))
	slots := make(chan struct{}, downloadJobs)
	var wg sync.WaitGroup
	// Each download announces itself after the one before it, as Composer's loop does.
	var previous <-chan struct{}
	for i, operation := range operations {
		announced := make(chan struct{})
		done := sync.OnceFunc(func() { close(announced) })
		wait := previous
		ctx := download.WithTurn(m.context(), wait, done)
		previous = announced
		wg.Go(func() {
			defer done()
			// Waiting before taking a slot keeps a slot from going to a download that cannot announce yet.
			if wait != nil {
				select {
				case <-wait:
				case <-ctx.Done():
				}
			}
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = m.download(ctx, local, operation)
		})
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) prepare() error {
	m.prepareDownloads()
	if m.DownloadOnly {
		return nil
	}
	if err := os.MkdirAll(m.VendorDir, 0o777); err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(m.VendorDir)
	if err != nil {
		return err
	}
	m.VendorDir = real
	m.tx, err = openTransaction(filepath.Join(m.VendorDir, "composer"))
	if err != nil || len(m.held) > 0 {
		return err
	}
	// Files an interrupted reinstall held are no longer needed.
	return os.RemoveAll(m.heldDir())
}

// prepareDownloads sets up what fetching packages needs, without touching vendor/.
func (m *Manager) prepareDownloads() {
	if m.Getenv == nil {
		m.Getenv = os.LookupEnv
	}
	if m.Workers < 1 {
		m.Workers = 1
	}
	m.path = &pathDownloader{io: m.IO, cwd: m.Cwd, getenv: m.Getenv}
	m.Entries = map[string]*store.Entry{}
	m.prepared = map[string]string{}
}

// download is the download half of downloadAndExecuteBatch for one install or update.
func (m *Manager) download(ctx context.Context, local resolve.LocalRepository, operation resolve.Operation) error {
	pkg, sources, err := m.sourcesOf(operation)
	if pkg == nil || err != nil {
		return err
	}
	return download.WithFallback(sources, pkg.PrettyName(), m.IO, func(source string) error {
		pkg.Data().InstallationSource = &source
		return m.fetch(ctx, pkg)
	})
}

// sourcesOf is the package an operation downloads and the sources to try in order, or a nil package
// when it downloads nothing.
func (m *Manager) sourcesOf(operation resolve.Operation) (packages.Interface, []string, error) {
	if operation.Type() != "install" && operation.Type() != "update" {
		return nil, nil, nil
	}
	pkg, initial := targetOf(operation)
	if pkg.Data().PackageType() == "metapackage" {
		return nil, nil, nil
	}
	var previous *download.Previous
	if initial != nil {
		previous = &download.Previous{Source: phpjson.Deref(initial.Data().InstallationSource), Dev: initial.IsDev()}
	}
	data := pkg.Data()
	candidate := download.Candidate{Name: pkg.Name(), Version: pkg.Version(), SourceType: phpjson.Deref(data.SourceType), DistType: phpjson.Deref(data.DistType), Dev: pkg.IsDev()}
	sources, err := download.InstallSources(candidate, previous, m.PreferredInstall)
	return pkg, sources, err
}

// fetchStored takes the archives the store already holds, in parallel, and returns the operations left
// to download. A store hit announces nothing, so it needn't wait for the downloads before it.
func (m *Manager) fetchStored(operations []resolve.Operation) []resolve.Operation {
	stored := make([]bool, len(operations))
	slots := make(chan struct{}, downloadJobs)
	ctx := download.StoreOnly(m.context())
	var wg sync.WaitGroup
	for i, operation := range operations {
		pkg, sources, err := m.sourcesOf(operation)
		if pkg == nil || err != nil || sources[0] != "dist" || m.Store == nil || m.Dists == nil {
			continue
		}
		dist := "dist"
		pkg.Data().InstallationSource = &dist
		if kindOf(pkg) == "path" || isSource(pkg) {
			continue
		}
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			stored[i] = m.fetch(ctx, pkg) == nil
		})
	}
	wg.Wait()
	var rest []resolve.Operation
	for i, operation := range operations {
		if !stored[i] {
			rest = append(rest, operation)
		}
	}
	return rest
}

func (m *Manager) fetch(ctx context.Context, pkg packages.Interface) error {
	path, _ := m.InstallPath(pkg)
	if isSource(pkg) {
		source := m.source(kindOf(pkg))
		if source == nil {
			return fmt.Errorf("Unknown downloader type: %s. Available types: git, svn, fossil, hg, perforce, zip, rar, tar, gzip, xz, phar, file, path.", phpjson.Deref(pkg.Data().SourceType))
		}
		// VCS commands share mirrors in the VCS cache, so they run one at a time.
		m.sourceMu.Lock()
		defer m.sourceMu.Unlock()
		return source.Download(ctx, sourceOf(pkg))
	}
	if kindOf(pkg) == "path" {
		return m.path.check(pkg, path)
	}
	if m.Store == nil || m.Dists == nil {
		return errors.New("dist installs are not configured")
	}
	entry, fetched, err := m.Dists.Fetch(ctx, m.Store, distOf(pkg), m.integrityOf(pkg))
	if err != nil {
		return err
	}
	m.entriesMu.Lock()
	fromStore := fetched.FromStore && !m.downloadedEarly[pkg.Name()]
	m.entriesMu.Unlock()
	m.IO.Emit(ui.Event{Kind: ui.EventFetched, Row: ui.PackageRow{Name: pkg.PrettyName()}, FromStore: fromStore})
	if m.modeFor(pkg) == store.Hardlink {
		if entry, err = m.linkable(pkg, entry); err != nil {
			return err
		}
	}
	if err := m.prestage(pkg, entry); err != nil {
		return err
	}
	m.entriesMu.Lock()
	defer m.entriesMu.Unlock()
	m.Entries[pkg.Name()] = entry
	return nil
}

// kindOf names the downloader for the package's installation source: the VCS type for a source
// install, or the dist type, such as path or an archive from the store.
func kindOf(pkg packages.Interface) string {
	data := pkg.Data()
	if isSource(pkg) {
		return phpjson.Deref(data.SourceType)
	}
	return phpjson.Deref(data.DistType)
}

// isSource reports a package installed from its VCS source.
func isSource(pkg packages.Interface) bool {
	return phpjson.Deref(pkg.Data().InstallationSource) == "source"
}

// source is the downloader for a VCS type, nil when Pico has none.
func (m *Manager) source(kind string) vcs.SourceDownloader {
	if kind == "git" {
		if m.Git == nil {
			return nil
		}
		return m.Git
	}
	return m.Sources[kind]
}
