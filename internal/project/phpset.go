package project

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/ui"
)

// phpSetHint names the StaticPHP set that has every missing extension for the project's PHP line, as
// the Try line of the resolver's card. It reads the set lists from the index, so it adds nothing offline.
func (p *Project) phpSetHint(extensions []string) string {
	if offline, _ := p.Getenv("PICO_OFFLINE"); offline != "" && offline != "0" {
		return ""
	}
	m, err := phpinstall.Local(p.Getenv)
	if err != nil {
		return ""
	}
	m.HTTP, m.Index = p.HTTP, phpinstall.Index
	if testing, _ := p.Getenv("COMPOSER_TESTS_ARE_RUNNING"); testing != "" {
		if index, ok := p.Getenv("PICO_PHP_INDEX"); ok && index != "" {
			m.Index = index
		}
	}
	names := make([]string, len(extensions))
	for i, extension := range extensions {
		names[i] = strings.ToLower(strings.TrimPrefix(extension, "ext-"))
	}
	if m.Platform == "macos-x86_64" {
		return "<pico-muted>StaticPHP builds no full PHP for Intel Macs. Set</pico-muted> PHP_BINARY <pico-muted>to a PHP with " + ui.Escape(strings.Join(names, ", ")) + ".</pico-muted>"
	}
	r, err := m.Resolve(p.Dir, phpinstall.ShimDir(p.Getenv), p.Getenv)
	if err != nil {
		return ""
	}
	line := r.Line()
	if r.Version == "" {
		lines, err := m.Lines(p.Ctx, phpinstall.Sets[0])
		if err != nil || len(lines) == 0 {
			return ""
		}
		line = lines[len(lines)-1]
	}
	for _, set := range phpinstall.Sets {
		if r.Version != "" && set == r.Set {
			continue
		}
		b, err := m.LatestFor(p.Ctx, set, line)
		if err != nil {
			continue
		}
		if !slices.ContainsFunc(names, func(name string) bool { return !slices.Contains(b.Extensions, name) }) {
			return ui.Escape("pico php pin "+line+" --set "+set) + " <pico-muted>for a PHP with " + ui.Escape(strings.Join(names, ", ")) + "</pico-muted>"
		}
	}
	return "<pico-muted>No StaticPHP set has " + ui.Escape(strings.Join(names, ", ")) + ". Set</pico-muted> PHP_BINARY <pico-muted>to a PHP that does.</pico-muted>"
}
