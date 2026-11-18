package transport

import (
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpurl"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

var ansiColor = lazyregexp.New("\x1b\\[[;\\d]*m")

// Decorated is implemented by an IO whose error output shows colors.
type Decorated interface {
	ErrorsDecorated() bool
}

// outputWarnings is ResponseWarnings::output: the warning and info messages a repository sends for
// the Composer version Pico reports. Each message is shown once per host.
func outputWarnings(d *Downloader, rawURL string, data any) bool {
	arr, ok := data.(*phpjson.Array)
	if !ok {
		return false
	}
	host := Host(rawURL)
	if host == "" {
		host = rawURL
	} else if u := phpurlPort(rawURL); u != "" {
		host += ":" + u
	}
	if host == "packagist.org" || host == "repo.packagist.org" {
		host = "packagist.org"
	}
	shown := phpjson.NewObject()
	for _, key := range arr.Keys() {
		switch key.String() {
		case "warning", "warning-versions", "info", "info-versions", "warnings", "infos":
			v, _ := arr.Get(key)
			shown.Set(key, v)
		}
	}
	shownKey := host + ":" + phpjson.MustEncode(shown, 0)
	d.mu.Lock()
	already := d.shownWarnings[shownKey]
	d.mu.Unlock()
	if already {
		return true
	}
	decorated := false
	if dec, ok := d.io.(Decorated); ok {
		decorated = dec.ErrorsDecorated()
	}
	clean := func(message any) string {
		text := phpjson.ToString(message)
		if !decorated {
			text = ansiColor.ReplaceAllString(text, "")
		}
		return text
	}
	wrote := false
	for _, kind := range []string{"warning", "info"} {
		message, _ := arr.GetString(kind)
		if !phpjson.Truthy(message) {
			continue
		}
		if versions, _ := arr.GetString(kind + "-versions"); phpjson.Truthy(versions) && !matchesComposer(phpjson.ToString(versions)) {
			continue
		}
		d.writeError(ui.Normal, "<"+kind+">"+strings.ToUpper(kind[:1])+kind[1:]+" from "+Sanitize(rawURL)+": "+clean(message)+"</"+kind+">")
		wrote = true
	}
	for _, key := range []string{"warnings", "infos"} {
		specs, _ := arr.GetString(key)
		list, ok := specs.(*phpjson.Array)
		if !ok || !phpjson.Truthy(specs) {
			continue
		}
		kind := key[:len(key)-1]
		for _, spec := range list.Values() {
			if !matchesComposer(phpjson.ToString(phpjson.Path(spec, "versions"))) {
				continue
			}
			d.writeError(ui.Normal, "<"+kind+">"+strings.ToUpper(kind[:1])+kind[1:]+" from "+Sanitize(rawURL)+": "+clean(phpjson.Path(spec, "message"))+"</"+kind+">")
			wrote = true
		}
	}
	if wrote {
		d.mu.Lock()
		d.shownWarnings[shownKey] = true
		d.mu.Unlock()
	}
	return wrote
}

func phpurlPort(rawURL string) string {
	u := phpurl.Parse(rawURL)
	if u == nil || !u.HasPort {
		return ""
	}
	return strconv.Itoa(u.Port)
}

// matchesComposer reports whether a versions constraint covers the Composer version Pico reports.
func matchesComposer(versions string) bool {
	constraint, err := version.ParseConstraints(versions)
	if err != nil {
		return false
	}
	normalized, err := version.Normalize(platform.ComposerVersion)
	if err != nil {
		return false
	}
	op, _ := version.ParseOp("==")
	return constraint.Matches(version.NewSingle(op, normalized))
}
