package cli

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// showRow is one listed package, with the lengths the text columns pad to.
type showRow struct {
	data *phpjson.Array
	name string
	// version, description and path are set when the row has them; path is nil, false or a string.
	version, description *string
	path                 any
	hasPath              bool
	link                 string
}

// writeList lists the packages of the repository whose names match pattern, as ShowCommand does
// without a package name or with a wildcard.
func (s *show) writeList(pattern *regexp.Regexp) error {
	in := s.c.Input
	var direct []string
	if in.OptionBool("direct") {
		direct = s.rootRequires()
	}
	listed, err := s.listedPackages(pattern, direct)
	if err != nil {
		return err
	}

	nameOnly, withPath := in.OptionBool("name-only"), in.OptionBool("path")
	writePath := !nameOnly && withPath
	writeVersion := !nameOnly && !withPath
	writeDescription := !nameOnly && !withPath
	exitCode := 0
	rootRequires := s.rootRequires()
	var rows []showRow
	nameLength, versionLength := 0, 0
	for _, pkg := range listed {
		row := showRow{data: phpjson.NewArray(), name: pkg.PrettyName()}
		row.data.SetString("name", row.name)
		row.data.SetString("direct-dependency", slices.Contains(rootRequires, pkg.Name()))
		if s.format != "json" || !nameOnly {
			homepage, source := showHomepage(pkg), showSourceURL(pkg)
			row.data.SetString("homepage", phpString(homepage))
			row.data.SetString("source", phpString(source))
			// The link is the source, then the homepage, as PHP's ?? picks the first that is not null.
			if source != nil {
				row.link = *source
			} else if homepage != nil {
				row.link = *homepage
			}
		}
		nameLength = max(nameLength, len(row.name))
		if writeVersion {
			v := resolve.FullPrettyVersion(pkg, true, resolve.DisplaySourceRefIfDev)
			if s.format == "text" {
				v = strings.TrimLeft(v, "v")
			}
			row.version = &v
			row.data.SetString("version", v)
			versionLength = max(versionLength, len(v))
		}
		if writeDescription && isComplete(pkg) {
			row.description = pkg.Data().Description
			row.data.SetString("description", phpString(row.description))
		}
		if writePath {
			row.hasPath = true
			if path, ok, resolved := s.installPath(pkg); ok {
				// strtok turns the false of a path realpath cannot resolve into false again.
				row.path = false
				if resolved {
					row.path = path
				}
			}
			row.data.SetString("path", row.path)
		}
		row.data.SetString("abandoned", false)
		rows = append(rows, row)
		// Without a latest version every package counts as outdated, unless --major-only says otherwise.
		if in.OptionBool("strict") && !in.OptionBool("major-only") {
			exitCode = 1
		}
	}

	if s.format == "json" {
		view := phpjson.NewArray()
		if len(listed) > 0 {
			list := phpjson.NewArray()
			for _, row := range rows {
				list.Append(row.data)
			}
			view.SetString(s.listType, list)
		}
		if err := s.writeJSON(view); err != nil {
			return err
		}
	} else if drawsReports(s.c.IO) && writeVersion && writeDescription {
		s.drawRows(rows, s.terminalWidth(), nameLength, versionLength)
	} else {
		width := s.terminalWidth()
		versionFits := nameLength+versionLength+3 <= width
		descriptionFits := nameLength+versionLength+24 <= width
		s.printRows(rows, writeVersion && versionFits, writeDescription && descriptionFits, width, nameLength, versionLength)
	}
	if exitCode != 0 {
		return &ExitError{Code: exitCode}
	}
	return nil
}

// listedPackages collects the newest package of each name, with aliases unwrapped, sorted by name, then
// by release date with --sort-by-age. The platform's disabled packages are always listed.
func (s *show) listedPackages(pattern *regexp.Regexp, direct []string) ([]packages.Interface, error) {
	byName := map[string]packages.Interface{}
	for _, repo := range s.repo.Repositories() {
		pkgs, err := repo.Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range pkgs {
			if existing, ok := byName[pkg.Name()]; ok && !version.VersionCompare(existing.Version(), pkg.Version(), "<") {
				continue
			}
			for {
				alias, ok := pkg.(*packages.Alias)
				if !ok {
					break
				}
				pkg = alias.AliasOf()
			}
			if (pattern == nil || pattern.MatchString(pkg.Name())) && (direct == nil || slices.Contains(direct, pkg.Name())) {
				byName[pkg.Name()] = pkg
			}
		}
	}
	if s.platform != nil {
		for _, pkg := range s.platform.Platform().Disabled {
			byName[pkg.Name()] = pkg
		}
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	listed := make([]packages.Interface, len(names))
	for i, name := range names {
		listed[i] = byName[name]
	}
	if s.c.Input.OptionBool("sort-by-age") {
		slices.SortStableFunc(listed, func(a, b packages.Interface) int {
			ra, rb := a.Data().ReleaseDate, b.Data().ReleaseDate
			switch {
			case ra == nil && rb == nil:
				return 0
			case ra == nil:
				return -1
			case rb == nil:
				return 1
			}
			return ra.Compare(*rb)
		})
	}
	return listed, nil
}

// printRows is ShowCommand::printPackages without the latest versions.
func (s *show) printRows(rows []showRow, writeVersion, writeDescription bool, width, nameLength, versionLength int) {
	padName := writeVersion || writeDescription
	padVersion := writeDescription
	for _, row := range rows {
		var line strings.Builder
		padding := 0
		if padName {
			padding = nameLength - len(row.name)
		}
		if row.link != "" {
			line.WriteString("<href=" + ui.Escape(row.link) + ">" + row.name + "</>" + strings.Repeat(" ", max(0, padding)))
		} else {
			line.WriteString(row.name + strings.Repeat(" ", max(0, padding)))
		}
		if row.version != nil && writeVersion {
			line.WriteString(" " + *row.version)
			if padVersion {
				line.WriteString(strings.Repeat(" ", max(0, versionLength-len(*row.version))))
			}
		}
		if row.description != nil && writeDescription {
			description := strtok(*row.description)
			if remaining := width - nameLength - versionLength - 4; remaining <= 0 {
				description = ""
			} else if ui.MBStrWidth(description) > remaining {
				description = ui.MBStrimWidth(description, remaining, "...")
			}
			line.WriteString(" " + ui.Escape(description))
		}
		if row.hasPath {
			if path, ok := row.path.(string); ok {
				line.WriteString(" " + path)
			} else {
				line.WriteString(" null")
			}
		}
		s.c.IO.Write(line.String())
	}
}

// drawRows lists the packages in Pico's design: a heading with the count, then aligned names, versions
// and descriptions cut to the terminal width.
func (s *show) drawRows(rows []showRow, width, nameLength, versionLength int) {
	io := s.c.IO
	io.Write("")
	io.Write(" <pico-heading>" + strings.ToUpper(s.listType[:1]) + s.listType[1:] + " packages</pico-heading>  <pico-muted>" + strconv.Itoa(len(rows)) + "</pico-muted>")
	for _, row := range rows {
		name := "<pico-name>" + ui.Escape(row.name) + "</pico-name>"
		if row.link != "" {
			name = "<href=" + ui.Escape(row.link) + ">" + name + "</>"
		}
		line := "  " + name + strings.Repeat(" ", nameLength-len(row.name))
		if row.version != nil {
			line += "  " + ui.Escape(*row.version) + strings.Repeat(" ", versionLength-len(*row.version))
		}
		if row.description != nil {
			description := strtok(*row.description)
			if remaining := width - nameLength - versionLength - 7; remaining <= 0 {
				description = ""
			} else if ui.MBStrWidth(description) > remaining {
				description = ui.MBStrimWidth(description, remaining, "...")
			}
			line += "  <pico-muted>" + ui.Escape(description) + "</pico-muted>"
		}
		io.Write(strings.TrimRight(line, " "))
	}
}

// showHomepage is a complete package's homepage, or nil.
func showHomepage(pkg packages.Interface) *string {
	if !isComplete(pkg) {
		return nil
	}
	return pkg.Data().Homepage
}

// showSourceURL is PackageInfo::getViewSourceUrl: the support source of a complete package when set, or
// else the source URL.
func showSourceURL(pkg packages.Interface) *string {
	if isComplete(pkg) && pkg.Data().Support != nil {
		if source, ok := pkg.Data().Support.GetString("source"); ok && source != nil && source != "" {
			url := phpjson.ToString(source)
			return &url
		}
	}
	return pkg.Data().SourceURL
}

// phpString is a string pointer as a PHP value: the string, or null.
func phpString(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}
