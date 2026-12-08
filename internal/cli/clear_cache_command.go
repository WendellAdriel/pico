package cli

import (
	"io/fs"
	"path/filepath"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/cache"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// cacheKeys are the caches clear-cache empties, in Composer's order, with the name Pico's panel shows.
var cacheKeys = []struct{ key, label string }{
	{"cache-vcs-dir", "vcs"}, {"cache-repo-dir", "repo"}, {"cache-files-dir", "files"}, {"cache-dir", "other"},
}

// runClearCache is ClearCacheCommand::execute: it empties Composer's caches, or with --gc only removes
// what is expired or over the size limit. Pico's store is not a cache and stays (kickoff decision 4).
func runClearCache(c *Context) error {
	c.IO.Wording = PicoWording
	config, err := clearCacheConfig(c)
	if err != nil {
		return err
	}
	gc := phpjson.Truthy(c.Input.Option("gc"))
	readOnly, err := config.Get("cache-read-only", 0)
	if err != nil {
		return err
	}
	var view *reportView
	if drawsReports(c.IO) {
		root, _ := config.Get("cache-dir", 0)
		detail := shortPath(c, phpjson.ToString(root))
		if gc {
			detail += " · garbage collection"
		}
		view = startReport(c, "clear-cache", detail)
	}
	var rows []reportRow
	var freed int64
	done := 0
	for _, entry := range cacheKeys {
		if entry.key == "cache-dir" && gc {
			continue
		}
		value, err := config.Get(entry.key, 0)
		if err != nil {
			return err
		}
		path := phpjson.ToString(value)
		state := ""
		switch real, exists := fsutil.Realpath(path); {
		case !cache.IsUsable(path):
			c.cacheLine(view, "<info>Cache is not enabled ("+entry.key+"): "+path+"</info>")
			state = "<pico-warning>disabled</pico-warning>"
		case !exists:
			// Composer prints realpath()'s false here, so the path is empty.
			c.cacheLine(view, "<info>Cache directory does not exist ("+entry.key+"): </info>")
			state = "<pico-muted>not created</pico-muted>"
		default:
			path = real
			dir := cache.New(c.IO, path, cache.DefaultAllowlist, phpjson.Truthy(readOnly))
			if !dir.Enabled() {
				c.cacheLine(view, "<info>Cache is not enabled ("+entry.key+"): "+path+"</info>")
				state = "<pico-warning>disabled</pico-warning>"
				break
			}
			before := dirSize(path)
			if gc {
				c.cacheLine(view, "<info>Garbage-collecting cache ("+entry.key+"): "+path+"</info>")
				collect(config, entry.key, dir)
			} else {
				c.cacheLine(view, "<info>Clearing cache ("+entry.key+"): "+path+"</info>")
				dir.Clear()
			}
			size := max(0, before-dirSize(path))
			freed += size
			done++
			state = humanBytes(uint64(size))
		}
		mark, where := " ", "<pico-muted>"+ui.Escape(shortPath(c, path))+"</pico-muted>"
		if !strings.HasPrefix(state, "<") {
			mark = "<pico-success>" + checkMark(c.IO) + "</pico-success>"
			if gc {
				where = "<pico-muted>" + gcRule(config, entry.key) + "</pico-muted>"
			}
		}
		rows = append(rows, reportRow{cells: []string{mark, "<pico-name>" + entry.label + "</pico-name>", state, where}})
	}
	if view == nil {
		if gc {
			c.IO.WriteError("<info>All caches garbage-collected.</info>")
		} else {
			c.IO.WriteError("<info>All caches cleared.</info>")
		}
		return nil
	}
	view.section("Caches", rows)
	verb := "cleared"
	if gc {
		verb = "garbage-collected"
	}
	view.addSummary("<pico-success>"+checkMark(c.IO)+" "+ui.Count(done, "cache")+" "+verb+"</pico-success>", "<pico-muted>"+humanBytes(uint64(freed))+" freed</pico-muted>")
	if !gc {
		body := "Pico's store is separate from Composer's caches. Installs keep using it."
		if dir, err := store.DefaultDir(c.Env.Getenv); err == nil {
			body = "Pico's store in " + shortPath(c, dir) + " is separate from Composer's caches. Installs keep using it."
		}
		view.card(ui.Card{Tone: ui.ToneNote, Title: "The package store was kept", Body: []string{ui.Escape(body)}})
	}
	view.flush()
	return nil
}

// cacheLine prints Composer's line for a cache, which the drawn panel replaces.
func (c *Context) cacheLine(view *reportView, line string) {
	if view == nil {
		c.IO.WriteError(line)
	}
}

// clearCacheConfig is tryComposer's config, or Factory::createConfig outside a project.
func clearCacheConfig(c *Context) (*composerconfig.Config, error) {
	p, err := c.loadProject("clear-cache", false, nil)
	if err != nil && !projectOptional(c, err) {
		return nil, err
	}
	if p != nil {
		if err := c.commandEvent(p); err != nil {
			return nil, err
		}
		return p.Config, nil
	}
	return c.createConfig(getwd(c.Env))
}

// collect is the --gc branch for one cache, with the limits Composer uses for it.
func collect(config *composerconfig.Config, key string, dir *cache.Cache) {
	ttl, _ := config.Get("cache-ttl", 0)
	switch key {
	case "cache-files-dir":
		filesTTL, _ := config.Get("cache-files-ttl", 0)
		maxSize, _ := config.Get("cache-files-maxsize", 0)
		dir.GC(seconds(filesTTL), int64(phpjson.ToInt(maxSize)))
	case "cache-repo-dir":
		dir.GC(seconds(ttl), 1024*1024*1024)
	case "cache-vcs-dir":
		dir.GCVCS(seconds(ttl))
	}
}

// gcRule says what --gc removes from the cache key, as collect applies it.
func gcRule(config *composerconfig.Config, key string) string {
	ttl, _ := config.Get("cache-ttl", 0)
	switch key {
	case "cache-files-dir":
		filesTTL, _ := config.Get("cache-files-ttl", 0)
		maxSize, _ := config.Get("cache-files-maxsize", 0)
		return "older than " + ageText(seconds(filesTTL)) + ", or over the " + strings.Replace(humanBytes(uint64(max(0, phpjson.ToInt(maxSize)))), ".0 ", " ", 1) + " limit"
	case "cache-vcs-dir":
		return "unused for " + ageText(seconds(ttl))
	}
	return "entries older than " + ageText(seconds(ttl))
}

// ageText is a cache lifetime in the largest whole unit, such as "6 months" for the default cache-ttl.
func ageText(d time.Duration) string {
	day := 24 * time.Hour
	for _, unit := range []struct {
		size time.Duration
		name string
	}{{30 * day, "month"}, {day, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}} {
		if d >= unit.size && d%unit.size == 0 {
			return ui.Count(int(d/unit.size), unit.name)
		}
	}
	return ui.Count(int(d/time.Second), "second")
}

func seconds(value any) time.Duration { return time.Duration(phpjson.ToInt(value)) * time.Second }

// dirSize is the bytes of the regular files under path.
func dirSize(path string) int64 {
	var total int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, infoErr := d.Info(); infoErr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
