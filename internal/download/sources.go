package download

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Candidate is what the source or dist choice reads from a package.
type Candidate struct {
	Name string
	// Version is the normalized version, which Composer's messages print after the name.
	Version    string
	SourceType string
	DistType   string
	Dev        bool
}

// Previous is the installed package an update replaces.
type Previous struct {
	// Source is its installation source, "source" or "dist".
	Source string
	Dev    bool
}

// InstallSources is DownloadManager::getAvailableSources: the order in which to try "source" and "dist".
// preferred is the preferred-install setting: "auto", "source", "dist", or a map of name patterns.
func InstallSources(pkg Candidate, prev *Previous, preferred any) ([]string, error) {
	var sources []string
	if pkg.SourceType != "" {
		sources = append(sources, "source")
	}
	if pkg.DistType != "" {
		sources = append(sources, "dist")
	}
	if len(sources) == 0 {
		return nil, fmt.Errorf("Package %s-%s must have a source or dist specified", pkg.Name, pkg.Version)
	}
	if prev != nil && contains(sources, prev.Source) && (prev.Dev || prev.Source != "dist" || !pkg.Dev) {
		if sources[0] != prev.Source {
			sources[0], sources[1] = sources[1], sources[0]
		}
		return sources, nil
	}
	preferSource, preferDist := preferred == "source", preferred == "dist"
	if !preferSource && (preferDist || packagePreference(pkg, preferred) == "dist") && len(sources) == 2 {
		sources[0], sources[1] = sources[1], sources[0]
	}
	return sources, nil
}

func contains(values []string, value string) bool {
	for _, v := range values {
		if v == value {
			return true
		}
	}
	return false
}

// packagePreference is resolvePackageInstallPreference. The first matching pattern decides; "auto" means
// dist for stable packages and source for dev ones.
func packagePreference(pkg Candidate, preferred any) string {
	for _, rule := range preferenceRules(preferred) {
		pattern := "(?i)^" + strings.ReplaceAll(regexp.QuoteMeta(rule.pattern), `\*`, ".*") + "$"
		if regexp.MustCompile(pattern).MatchString(pkg.Name) {
			if rule.preference == "dist" || (!pkg.Dev && rule.preference == "auto") {
				return "dist"
			}
			return "source"
		}
	}
	if pkg.Dev {
		return "source"
	}
	return "dist"
}

type preferenceRule struct{ pattern, preference string }

// preferenceRules reads a preferred-install map in its declared order.
func preferenceRules(preferred any) []preferenceRule {
	rules, ok := preferred.(*phpjson.Array)
	if !ok {
		return nil
	}
	var out []preferenceRule
	for _, k := range rules.Keys() {
		value, _ := rules.Get(k)
		out = append(out, preferenceRule{k.String(), phpjson.ToString(value)})
	}
	return out
}

// WithFallback is DownloadManager::download's retry: when a source install fails, the dist is tried
// next. A failed dist never falls back to source, which could switch to less-trusted code.
func WithFallback(sources []string, prettyName string, out Output, download func(source string) error) error {
	for i, source := range sources {
		if i > 0 {
			ui.Report(out, ui.Normal, ui.Note("    <warning>Now trying to download from "+source+"</warning>", ui.Escape("Trying the "+source+" instead")))
		}
		err := download(source)
		if err == nil {
			return nil
		}
		var irrecoverable *IrrecoverableError
		if errors.As(err, &irrecoverable) {
			return err
		}
		composer := "    <warning>Failed to download " + prettyName + " from " + source + ": " + err.Error() + "</warning>"
		last := i+1 >= len(sources) || sources[i+1] != "dist"
		// An error with its own card ends the run with that card, so a terminal shows it once, in Pico's words.
		if _, carded := ui.CardOf(err); carded && last {
			if cards, ok := out.(interface{ DrawsCards() bool }); !ok || !cards.DrawsCards() {
				out.WriteErrorAt(ui.Normal, composer)
			}
			return err
		}
		ui.Report(out, ui.Normal, ui.Warning(composer, ui.Escape("Can't download "+prettyName+" from its "+source), ui.Escape(err.Error())))
		if last {
			return err
		}
	}
	return nil
}

// IrrecoverableError is IrrecoverableDownloadException: a failure no other source may cover up.
type IrrecoverableError struct{ Err error }

func (e *IrrecoverableError) Error() string { return e.Err.Error() }
func (e *IrrecoverableError) Unwrap() error { return e.Err }

var (
	// gcCollected is Cache::$cacheCollected: only the first downloader of a process may collect.
	gcCollected atomic.Bool
	gcRoll      = rollGC
)

func rollGC() bool { return rand.IntN(51) == 0 } // #nosec G404 -- a sampling decision, not a secret.

// CollectGarbage is the files-cache GC FileDownloader runs on about one run in 51 (Cache::gcIsNecessary),
// at most once per process and never under COMPOSER_TEST_SUITE.
func CollectGarbage(files *cache.Cache, out Output, ttl time.Duration, maxSize int64, getenv func(string) (string, bool)) bool {
	if files == nil || gcCollected.Swap(true) {
		return false
	}
	if v, ok := getenv("COMPOSER_TEST_SUITE"); ok && v != "" && v != "0" {
		return false
	}
	if !gcRoll() {
		return false
	}
	out.WriteErrorAt(ui.VeryVerbose, "Running cache garbage collection")
	return files.GC(ttl, maxSize)
}
