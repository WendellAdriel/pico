package project

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

// recordVersion changes whenever installRecord's format or meaning does.
const recordVersion = "1"

// installRecord lets an install that changed nothing be repeated without running: its inputs' hash, the
// state of each path it wrote or checked, the memo key vouching for vendor files, and its output.
type installRecord struct {
	Inputs  string            `json:"inputs"`
	Memo    string            `json:"memo"`
	Outputs map[string]string `json:"outputs"`
	Printed []printed         `json:"printed"`
}

type printed struct {
	Err  bool   `json:"err,omitempty"`
	Data []byte `json:"data"`
}

// installRecordPath is next to the autoload cache, which vouches for the same vendor folder.
func (p *Project) installRecordPath(installers *Installers) string {
	return filepath.Join(p.autoloadDir(installers.Store.Root()), "install")
}

// replayInstall prints the last no-op install's output again when its inputs, recorded paths and the
// vendor files its autoload dump read are unchanged. It reports whether it did.
func (p *Project) replayInstall(installers *Installers, inputs string) bool {
	if inputs == "" {
		return false
	}
	data, err := os.ReadFile(p.installRecordPath(installers))
	if err != nil {
		return false
	}
	var record installRecord
	if json.Unmarshal(data, &record) != nil || record.Inputs != inputs {
		return false
	}
	for path, sig := range record.Outputs {
		if pathSig(path) != sig {
			return false
		}
	}
	if !p.autoloadCache(installers.Store).Unchanged(record.Memo) {
		return false
	}
	view, drawn := p.IO.View.(interface{ Replay(text string) })
	for _, chunk := range record.Printed {
		switch {
		case chunk.Err && drawn:
			view.Replay(string(chunk.Data))
		case chunk.Err:
			_, _ = p.IO.Err.Write(chunk.Data)
		default:
			_, _ = p.IO.Out.Write(chunk.Data)
		}
	}
	return true
}

// saveInstallRecord keeps what replayInstall needs, for an install from the lock that ran no operation
// and whose autoload dump has a memo.
func (p *Project) saveInstallRecord(installers *Installers, installer *resolve.Installer, inputs string, rec *recorder) error {
	if inputs == "" || installer.Update || installer.Operations != 0 || p.autoloadMemo.Key() == "" {
		return nil
	}
	installed, err := p.Local.Packages()
	if err != nil {
		return err
	}
	// Patches can come from files or URLs no stamp covers.
	if p.patchesEnabled(installed) {
		return nil
	}
	outputs, err := p.installOutputs(installers, installed)
	if err != nil {
		return err
	}
	data, err := json.Marshal(installRecord{Inputs: inputs, Memo: p.autoloadMemo.Key(), Outputs: outputs, Printed: rec.chunks})
	if err != nil {
		return err
	}
	path := p.installRecordPath(installers)
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil { // #nosec G301 -- the umask applies.
		return err
	}
	return fsutil.SafeFilePutContents(path, data, 0o666)
}

// installInputs hashes everything an install from the lock reads besides the paths installOutputs
// stamps, or returns "" when the install cannot be replayed.
func (p *Project) installInputs(o InstallOptions) (string, error) {
	if o.DryRun || o.DownloadOnly || !o.DumpAutoloader || p.IO.Verbosity > ui.Normal {
		return "", nil
	}
	facts, err := p.platformFacts()
	if err != nil {
		return "", nil //nolint:nilerr // The install reports the probe's error.
	}
	h := sha256.New()
	write := func(parts ...string) {
		for _, part := range parts {
			_, _ = io.WriteString(h, part)
			_, _ = h.Write([]byte{0})
		}
	}
	write(recordVersion, filesig.Executable(), p.Dir, p.VendorDir, strconv.FormatBool(p.Frozen), o.PlatformFilter.String())
	options, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	out := p.IO
	write(string(options), fmt.Sprint(out.Verbosity, out.OutDecorated, out.ErrDecorated, out.Interactive, out.Terminal,
		out.ASCII, out.ErrTerminal, out.Width, out.Headed()))
	write(stableEnviron(p.Environ)...)
	for _, value := range []any{p.Config.Raw(), p.Manifest, packages.Dump(p.Root)} {
		encoded, err := phpjson.Encode(value, 0)
		if err != nil {
			return "", err
		}
		write(encoded)
	}
	if facts != nil {
		probed := *facts
		constants, err := phpjson.Encode(probed.Constants, 0)
		if err != nil {
			return "", err
		}
		probed.Constants = nil
		encoded, err := json.Marshal(probed)
		if err != nil {
			return "", err
		}
		write(constants, string(encoded))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// stableEnviron sorts the environment and drops the variables a shell changes between commands.
func stableEnviron(environ []string) []string {
	if environ == nil {
		environ = os.Environ()
	}
	stable := slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return name == "_" || name == "OLDPWD" || name == "SHLVL"
	})
	slices.Sort(stable)
	return stable
}

// installOutputs stamps the paths an install from the lock writes or checks: the autoloader, the vendor
// folder's state, the bin folder, every installed package's folder, the lock files and the store lease.
func (p *Project) installOutputs(installers *Installers, installed []packages.Interface) (map[string]string, error) {
	m := installers.Manager
	// The patches file and pico.config.yaml are stamped too, so creating either runs the install in full.
	paths := []string{filepath.Join(p.VendorDir, "autoload.php"), p.Paths.ComposerLock, p.Paths.PicoLock, p.Paths.PicoConfig, p.patchesFile()}
	lease, err := installers.Store.LeasePath(p.Dir)
	if err != nil {
		return nil, err
	}
	paths = append(paths, lease)
	for _, dir := range []string{filepath.Join(p.VendorDir, "composer"), filepath.Join(p.VendorDir, install.PicoDir), m.Binaries.BinDir} {
		paths = append(paths, dir)
		entries, _ := os.ReadDir(dir)
		for _, entry := range entries {
			// The project lock is opened by every install, even one this record replays.
			if entry.Name() != "project.lock" {
				paths = append(paths, filepath.Join(dir, entry.Name()))
			}
		}
	}
	for _, pkg := range installed {
		if path, err := m.InstallPath(pkg); err == nil && path != "" {
			paths = append(paths, path)
		}
	}
	outputs := make(map[string]string, len(paths))
	for _, path := range paths {
		if path != "" {
			outputs[path] = pathSig(path)
		}
	}
	return outputs, nil
}

func pathSig(path string) string {
	info, err := os.Lstat(path)
	if err != nil {
		return filesig.Missing.String()
	}
	return filesig.Of(info).String()
}

// recorder keeps what an install prints to stdout and stderr, in order, while passing it through.
type recorder struct {
	mu     sync.Mutex
	chunks []printed
}

// record makes p.IO print through the recorder until the returned function restores it. A View
// that draws on a live terminal hands over its lines instead, without the redraws.
func (r *recorder) record(o *ui.IO) func() {
	out, err := o.Out, o.Err
	o.Out, o.Err = &teeWriter{r, out, false}, &teeWriter{r, err, true}
	stopLines := func() {}
	if view, ok := o.View.(interface{ RecordLines(func(string)) func() }); ok {
		o.Err = err
		stopLines = view.RecordLines(func(text string) { r.add(true, []byte(text)) })
	}
	return func() {
		stopLines()
		o.Out, o.Err = out, err
	}
}

func (r *recorder) add(isErr bool, data []byte) {
	r.mu.Lock()
	r.chunks = append(r.chunks, printed{Err: isErr, Data: slices.Clone(data)})
	r.mu.Unlock()
}

type teeWriter struct {
	r     *recorder
	w     io.Writer
	isErr bool
}

func (t *teeWriter) Write(data []byte) (int, error) {
	t.r.add(t.isErr, data)
	return t.w.Write(data)
}
