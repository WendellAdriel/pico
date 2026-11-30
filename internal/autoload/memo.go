package autoload

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/classmap"
	"github.com/WendellAdriel/pico/internal/filesig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// memoKey names everything a dump reads besides the filesystem: this Pico build, the options and every
// package with its install path. installed is installed.json as this run read or wrote it, which holds
// every installed package's data, so only the root is encoded again; "" encodes them all. The key is
// empty when the dump would not be repeatable, such as a random APCu prefix or a dry run.
func memoKey(opts Options, packageMap []entry, devNames []string, devMode bool, installed, carried string) (string, error) {
	if opts.DryRun || opts.Apcu && opts.ApcuPrefix == nil {
		return "", nil
	}
	h := sha256.New()
	// Any rebuild of Pico may generate other files, so the executable's identity is part of the key.
	_, _ = fmt.Fprintf(h, "%s\x00", filesig.Executable())
	_, _ = fmt.Fprintf(h, "%q %q %v %v %v %v %v %v %q %v %q %v %v %v\x00", opts.VendorDir, opts.Cwd, devMode, opts.Optimize,
		opts.ClassMapAuthoritative, opts.Apcu, optional(opts.ApcuPrefix), opts.UseIncludePath, opts.Suffix, opts.PrependAutoloader,
		optional(opts.ConfigSuffix), opts.LockHash, opts.PlatformCheck, opts.StrictAmbiguous)
	_, _ = fmt.Fprintf(h, "%v\x00%q\x00%q\x00%d\x00", opts.PlatformFilter, devNames, carried, len(installed))
	_, _ = io.WriteString(h, installed)
	// The map comes in install order or installed.json order; the dump sorts it with ties broken by name.
	sorted := slices.SortedFunc(slices.Values(packageMap), func(a, b entry) int {
		return strings.Compare(a.pkg.Name(), b.pkg.Name())
	})
	for _, e := range sorted {
		_, _ = fmt.Fprintf(h, "%q %q %v %v\x00", e.pkg.Name(), e.path, e.hasPath, e.root)
		if installed != "" && !e.root {
			continue
		}
		dumped, err := phpjson.Encode(packages.Dump(e.pkg), 0)
		if err != nil {
			return "", err
		}
		_, _ = io.WriteString(h, dumped)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func optional(value *string) string {
	if value == nil {
		return "\x00nil"
	}
	return *value
}

// recorder keeps the messages a dump prints, so a reused dump can print them again.
type recorder struct {
	Writer
	messages []string
}

func (r *recorder) WriteError(message string) {
	r.messages = append(r.messages, message)
	r.Writer.WriteError(message)
}

// put writes a generated file when its content changed, and records its digest as an output.
func (g *generator) put(path, content string) error {
	sum := sha256.Sum256([]byte(content))
	g.outputs[path] = sum
	g.contents[sum] = content
	return fsutil.FilePutContentsIfModified(path, []byte(content))
}

// putOrRemove is put for non-empty content, and otherwise removes the file and records its absence.
func (g *generator) putOrRemove(path, content string) error {
	if content != "" {
		return g.put(path, content)
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	g.facts.Exists(path)
	return nil
}

// replay prints a reused dump's messages and returns its PSR violations as a class map.
func replay(io Writer, result *classmap.Result) *classmap.ClassMap {
	for _, message := range result.Messages {
		io.WriteError(message)
	}
	return classmap.Replayed(result)
}
