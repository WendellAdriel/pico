package patches

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// pluginPackages are never patched, as the plugin skips itself and its library.
var pluginPackages = []string{"cweagans/composer-patches", "cweagans/composer-configurable-plugin"}

// Options are what preparing the patches needs from the project.
type Options struct {
	Ctx     context.Context
	Out     Output
	Getenv  func(string) (string, bool)
	Sources Sources
	// ComposerFile is the absolute path of composer.json, which patches.lock.json sits beside.
	ComposerFile string
	HTTP         *transport.Downloader
	// CacheDir is the cache-dir setting; downloaded patches are kept in its patches folder.
	CacheDir string
	Git      *gitutil.Git
	// Frozen fails instead of writing patches.lock.json, as a frozen install writes no lock file.
	Frozen bool
	// Offline never downloads a patch: one whose checksum is unknown stays without it, and Missing names it.
	Offline bool
	// Check prepares the plan without writing patches.lock.json, for the offline check before any change.
	Check bool
}

// Plan is the project's patches, checked against patches.lock.json and ready to apply.
type Plan struct {
	patches *Collection
	fetcher *fetcher
	patcher *patcher
	out     Output
}

// Prepare resolves the project's patches and keeps patches.lock.json in step with them. Without a lock
// it creates one, as the plugin does before its first install. Unlike the plugin, which keeps using a lock
// until patches-relock, it also rewrites a lock that no longer matches the definitions or the local patch
// files, so a changed patch is applied again.
func Prepare(o Options) (*Plan, error) {
	config := ReadConfig(o.Sources.Extra, o.Getenv)
	cacheDir := o.CacheDir
	if !fsutil.IsDir(cacheDir) {
		cacheDir = os.TempDir()
	}
	plan := &Plan{
		fetcher: &fetcher{ctx: o.Ctx, out: o.Out, http: o.HTTP, dir: o.Sources.Dir, cacheDir: filepath.Join(cacheDir, "patches"), offline: o.Offline},
		patcher: &patcher{ctx: o.Ctx, out: o.Out, git: o.Git, disabled: config.DisablePatchers},
		out:     o.Out,
	}
	lockPath := LockPath(o.ComposerFile)
	existing, err := readLock(lockPath)
	if err != nil {
		return nil, err
	}
	var messages buffer
	collection, err := resolve(&messages, config, o.Sources)
	if err != nil {
		return nil, err
	}
	previous := NewCollection()
	if existing != nil {
		previous = collectionFromJSON(existing)
	}
	for _, name := range collection.Packages() {
		for _, p := range collection.For(name) {
			if err := plan.checksum(config, p, previous); err != nil {
				return nil, err
			}
			depth := config.depth(p)
			p.Depth = &depth
		}
	}
	plan.patches = collection

	data := lockData(collection)
	if existing != nil && phpjson.Equal(existing, data) {
		return plan, nil
	}
	if o.Check {
		return plan, nil
	}
	if o.Frozen {
		return nil, &lock.FrozenError{Reason: filepath.Base(lockPath) + " does not match the patches"}
	}
	event := ui.Event{Kind: ui.EventPatchesLock, Text: "<warning>The patches changed since " + filepath.Base(lockPath) + " was written. Updating it.</warning>", File: filepath.Base(lockPath)}
	if existing == nil {
		event.Text, event.Dev = "<warning>"+filepath.Base(lockPath)+" does not exist. Creating a new "+filepath.Base(lockPath)+".</warning>", true
	}
	emit(o.Out, event)
	messages.replay(o.Out)
	return plan, fsutil.SafeFilePutContents(lockPath, append([]byte(phpjson.MustEncode(data, phpjson.ComposerFlags)), '\n'), 0o666)
}

// checksum fills in a patch's SHA-256. A remote patch the lock already records for the same package and
// URL keeps the lock's checksum, so it is not downloaded again; the plugin downloads every patch it locks.
func (pl *Plan) checksum(config Config, p *Patch, previous *Collection) error {
	if p.SHA256 == "" && pl.fetcher.localFile(p.URL) == "" {
		for _, locked := range previous.For(p.Package) {
			if locked.URL == p.URL && locked.SHA256 != "" {
				p.SHA256 = locked.SHA256
				return nil
			}
		}
	}
	return pl.fetcher.checksum(p)
}

// Missing names the remote patches of the named packages that are not in the patches cache.
func (pl *Plan) Missing(names []string) []*Patch {
	var missing []*Patch
	if pl == nil {
		return nil
	}
	for _, name := range names {
		if pl.Digest(name) == "" {
			continue
		}
		for _, p := range pl.patches.For(name) {
			if !pl.fetcher.cached(p) {
				missing = append(missing, p)
			}
		}
	}
	return missing
}

// Prefetch puts the remote patches of the named packages in the patches cache, without applying them.
func (pl *Plan) Prefetch(names []string) error {
	if pl == nil {
		return nil
	}
	for _, name := range names {
		if pl.Digest(name) == "" {
			continue
		}
		for _, p := range pl.patches.For(name) {
			if err := pl.fetcher.fetch(p); err != nil {
				return err
			}
		}
	}
	return nil
}

// Digest identifies the patches a package gets, "" when it gets none.
func (pl *Plan) Digest(name string) string {
	if pl == nil || slices.Contains(pluginPackages, name) {
		return ""
	}
	return pl.patches.Digest(name)
}

// Apply is Patches::patchPackage for a package whose files are in dir. The first patch that no patcher
// can apply stops it, naming the patch and the package.
func (pl *Plan) Apply(name, dir string) error {
	if pl.Digest(name) == "" {
		return nil
	}
	emit(pl.out, ui.Event{Kind: ui.EventPatching, Text: "  - Patching <info>" + name + "</info>"})
	for _, p := range pl.patches.For(name) {
		pl.out.WriteAt(ui.Verbose, "    - Downloading and applying patch <info>"+p.URL+"</info> ("+p.Description+")")
		if err := pl.fetcher.fetch(p); err != nil {
			return err
		}
		pl.out.WriteAt(ui.Debug, "      - Applying patch <info>"+p.localPath+"</info> (depth: "+phpjson.ToString(*p.Depth)+")")
		if !pl.patcher.apply(p, dir) {
			return errors.New("No available patcher was able to apply patch " + p.URL + " to " + name)
		}
	}
	pl.out.WriteAt(ui.Debug, "  - All patches for <info>"+name+"</info> have been applied.")
	emit(pl.out, ui.Event{Kind: ui.EventPatched, Row: ui.PackageRow{Name: name}})
	return nil
}

// DependencyDefiners names the packages whose own definitions patch name, as patches.lock.json beside
// composerFile records them.
func DependencyDefiners(composerFile, name string) ([]string, error) {
	lock, err := readLock(LockPath(composerFile))
	if err != nil || lock == nil {
		return nil, err
	}
	var definers []string
	for _, p := range collectionFromJSON(lock).For(name) {
		provenance := phpjson.ToString(phpjson.Path(p.Extra, "provenance"))
		if definer, ok := strings.CutPrefix(provenance, "dependency:"); ok && !slices.Contains(definers, definer) {
			definers = append(definers, definer)
		}
	}
	return definers, nil
}

// readLock is the lock's data when Locker::isLocked would say it is locked: the file exists and has patches.
func readLock(path string) (*phpjson.Array, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- the project's patches.lock.json.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	decoded, err := phpjson.Decode(data, true)
	if err != nil {
		return nil, errors.New(`"` + path + `" does not contain valid JSON` + "\n" + err.Error())
	}
	lock, _ := decoded.(*phpjson.Array)
	if lock == nil || !lock.Isset("patches") {
		return nil, nil
	}
	return lock, nil
}

// lockData is what Locker::setLockData writes: the collection with its hash, keys sorted.
func lockData(c *Collection) *phpjson.Array {
	data := phpjson.NewArray()
	data.SetString("_hash", c.Hash())
	patches, _ := c.json().GetString("patches")
	data.SetString("patches", patches)
	return data
}

// buffer holds the resolvers' messages and events until it is known whether the lock is written.
type buffer []ui.Event

func (b *buffer) WriteAt(v ui.Verbosity, message string) {
	*b = append(*b, ui.Event{Verbosity: v, Text: message, Stdout: true})
}

func (b *buffer) Emit(e ui.Event) {
	*b = append(*b, e)
}

func (b *buffer) replay(out Output) {
	for _, e := range *b {
		if e.Kind != 0 {
			emit(out, e)
			continue
		}
		out.WriteAt(e.Verbosity, e.Text)
	}
}
