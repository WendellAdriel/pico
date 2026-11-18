package cli

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// atomLayout is PHP's DATE_ATOM, which writes UTC as +00:00.
const atomLayout = "2006-01-02T15:04:05-07:00"

// showLinkTitles are the link sections of a package's details, as printPackageInfo prints them.
var showLinkTitles = []struct{ linkType, title string }{
	{packages.Provide, "provides"}, {packages.Conflict, "conflicts"}, {packages.Replace, "replaces"},
}

// writeSinglePath prints the package's name and the path it is installed at, as show --path does for one
// package. A path realpath cannot resolve prints as nothing.
func (s *show) writeSinglePath(pkg packages.Interface) error {
	path, ok, resolved := s.installPath(pkg)
	switch {
	case !ok:
		s.c.IO.Write(pkg.Name() + " null")
	case resolved:
		s.c.IO.Write(pkg.Name() + " " + strtok(path))
	default:
		s.c.IO.Write(pkg.Name() + " ")
	}
	return nil
}

// isInstalledPackage is whether show prints where pkg is installed: it is in the repository and not a
// platform package.
func (s *show) isInstalledPackage(pkg packages.Interface) (bool, error) {
	if packages.IsPlatformPackage(pkg.Name()) {
		return false, nil
	}
	return s.repo.HasPackage(pkg)
}

// writePackageInfo is ShowCommand::printPackageInfo without the latest version.
func (s *show) writePackageInfo(pkg packages.Interface, versions []showVersion) error {
	io, data := s.c.IO, pkg.Data()
	installed, err := s.isInstalledPackage(pkg)
	if err != nil {
		return err
	}
	io.Write("<info>name</info>     : " + pkg.PrettyName())
	io.Write("<info>descrip.</info> : " + deref(data.Description))
	io.Write("<info>keywords</info> : " + strings.Join(phpStrings(data.Keywords), ", "))
	if err := s.writeVersions(pkg, versions); err != nil {
		return err
	}
	if installed && data.ReleaseDate != nil {
		io.Write("<info>released</info> : " + data.ReleaseDate.Format("2006-01-02") + ", " + relativeTime(*data.ReleaseDate, time.Now()))
	}
	io.Write("<info>type</info>     : " + data.PackageType())
	for _, license := range phpStrings(data.License) {
		io.Write("<info>license</info>  : " + describeLicense(license))
	}
	io.Write("<info>homepage</info> : " + deref(data.Homepage))
	io.Write("<info>source</info>   : " + fmt.Sprintf("[%s] <comment>%s</comment> %s", deref(data.SourceType), deref(data.SourceURL), deref(data.SourceReference)))
	io.Write("<info>dist</info>     : " + fmt.Sprintf("[%s] <comment>%s</comment> %s", deref(data.DistType), deref(data.DistURL), deref(data.DistReference)))
	if installed {
		path, ok, resolved := s.installPath(pkg)
		switch {
		case !ok:
			io.Write("<info>path</info>     : null")
		case resolved:
			io.Write("<info>path</info>     : " + path)
		default:
			io.Write("<info>path</info>     : ")
		}
	}
	io.Write("<info>names</info>    : " + strings.Join(pkg.Names(true), ", "))
	if data.IsAbandoned() {
		suggestion := ""
		if replacement, ok := data.ReplacementPackage(); ok {
			suggestion = " The author suggests using the " + replacement + " package instead."
		}
		io.WriteError("<warning>Attention: This package is abandoned and no longer maintained." + suggestion + "</warning>")
	}
	if data.Support != nil && data.Support.Len() > 0 {
		io.Write("\n<info>support</info>")
		for _, key := range data.Support.Keys() {
			value, _ := data.Support.Get(key)
			io.Write("<comment>" + key.String() + "</comment> : " + phpjson.ToString(value))
		}
	}
	s.writeAutoload(pkg)

	s.writeLinks(pkg, packages.Require, "requires")
	s.writeLinks(pkg, packages.DevRequire, "requires (dev)")
	if data.Suggests != nil && data.Suggests.Len() > 0 {
		io.Write("\n<info>suggests</info>")
		for _, key := range data.Suggests.Keys() {
			reason, _ := data.Suggests.Get(key)
			io.Write(key.String() + " <comment>" + phpjson.ToString(reason) + "</comment>")
		}
	}
	for _, section := range showLinkTitles {
		s.writeLinks(pkg, section.linkType, section.title)
	}
	return nil
}

// writeVersions is printVersions: every version found, newest first, with the installed ones starred.
func (s *show) writeVersions(pkg packages.Interface, versions []showVersion) error {
	pretty := make([]string, len(versions))
	for i, v := range versions {
		pretty[i] = v.pretty
	}
	sorted, err := version.Rsort(pretty)
	if err != nil {
		return err
	}
	installed, err := s.repo.FindPackages(pkg.Name(), nil)
	if err != nil {
		return err
	}
	for _, candidate := range installed {
		if i := slices.Index(sorted, candidate.PrettyVersion()); i >= 0 {
			sorted[i] = "<info>* " + candidate.PrettyVersion() + "</info>"
		}
	}
	s.c.IO.Write("<info>versions</info> : " + strings.Join(sorted, ", "))
	return nil
}

// writeAutoload prints the autoload rules: the PSR prefixes and the classmap, and the include paths.
func (s *show) writeAutoload(pkg packages.Interface) {
	autoload, ok := pkg.Data().Autoload.(*phpjson.Array)
	if !ok || autoload.Len() == 0 {
		return
	}
	io := s.c.IO
	io.Write("\n<info>autoload</info>")
	for _, kind := range autoload.Keys() {
		rules, _ := autoload.Get(kind)
		io.Write("<comment>" + kind.String() + "</comment>")
		switch kind.String() {
		case "psr-0", "psr-4":
			prefixes, _ := rules.(*phpjson.Array)
			for _, prefix := range arrayKeys(prefixes) {
				path, _ := prefixes.Get(prefix)
				text := "."
				if list, ok := path.(*phpjson.Array); ok {
					text = strings.Join(phpStrings(list), ", ")
				} else if phpjson.Truthy(path) {
					text = phpjson.ToString(path)
				}
				io.Write(psrPrefix(prefix) + " => " + text)
			}
		case "classmap":
			list, _ := rules.(*phpjson.Array)
			io.Write(strings.Join(phpStrings(list), ", "))
		}
	}
	if include, ok := pkg.Data().IncludePaths.(*phpjson.Array); ok && include.Len() > 0 {
		io.Write("<comment>include-path</comment>")
		io.Write(strings.Join(phpStrings(include), ", "))
	}
}

// psrPrefix is a PSR prefix as show prints it: an empty prefix, or "0", is "*".
func psrPrefix(key phpjson.Key) string {
	if !phpjson.Truthy(key.String()) {
		return "*"
	}
	return key.String()
}

// writeLinks prints one kind of link with its constraint as written.
func (s *show) writeLinks(pkg packages.Interface, linkType, title string) {
	links := pkg.Links(linkType)
	if len(links) == 0 {
		return
	}
	s.c.IO.Write("\n<info>" + title + "</info>")
	for _, link := range links {
		s.c.IO.Write(link.Target + " <comment>" + link.PrettyConstraint + "</comment>")
	}
}

// writePackageJSON is ShowCommand::printPackageInfoAsJson without the latest version.
func (s *show) writePackageJSON(pkg packages.Interface, versions []showVersion) error {
	data := pkg.Data()
	out := phpjson.NewArray()
	out.SetString("name", pkg.PrettyName())
	out.SetString("description", phpString(data.Description))
	if data.Keywords != nil && data.Keywords.Len() > 0 {
		out.SetString("keywords", data.Keywords)
	} else {
		out.SetString("keywords", phpjson.NewArray())
	}
	out.SetString("type", data.PackageType())
	out.SetString("homepage", phpString(data.Homepage))
	names := phpjson.NewArray()
	for _, name := range pkg.Names(true) {
		names.Append(name)
	}
	out.SetString("names", names)

	// uasort by version_compare, then the keys newest first.
	ordered := slices.Clone(versions)
	slices.SortStableFunc(ordered, func(a, b showVersion) int { return version.CompareVersions(a.normalized, b.normalized) })
	slices.Reverse(ordered)
	list := phpjson.NewArray()
	for _, v := range ordered {
		list.Append(v.pretty)
	}
	out.SetString("versions", list)

	if licenses := phpStrings(data.License); len(licenses) > 0 {
		list := phpjson.NewArray()
		for _, id := range licenses {
			spdx, ok := packages.SPDXLicenseByIdentifier(id)
			if !ok {
				list.Append(id)
				continue
			}
			license := phpjson.NewArray()
			license.SetString("name", spdx.Name)
			license.SetString("osi", id)
			license.SetString("url", spdxURL(spdx))
			list.Append(license)
		}
		out.SetString("licenses", list)
	}
	for _, ref := range []struct {
		key             string
		kind, url, hash *string
	}{
		{"source", data.SourceType, data.SourceURL, data.SourceReference},
		{"dist", data.DistType, data.DistURL, data.DistReference},
	} {
		if ref.kind == nil {
			continue
		}
		entry := phpjson.NewArray()
		entry.SetString("type", *ref.kind)
		entry.SetString("url", phpString(ref.url))
		entry.SetString("reference", phpString(ref.hash))
		out.SetString(ref.key, entry)
	}

	installed, err := s.isInstalledPackage(pkg)
	if err != nil {
		return err
	}
	if installed {
		if path, ok, resolved := s.installPath(pkg); !ok {
			out.SetString("path", nil)
		} else if resolved {
			out.SetString("path", path)
		}
		if data.ReleaseDate != nil {
			out.SetString("released", data.ReleaseDate.Format(atomLayout))
		}
	}
	if data.IsAbandoned() {
		var replacement any
		if name, ok := data.ReplacementPackage(); ok {
			replacement = name
		}
		out.SetString("replacement", replacement)
	}
	if data.Suggests != nil && data.Suggests.Len() > 0 {
		out.SetString("suggests", data.Suggests)
	}
	if data.Support != nil && data.Support.Len() > 0 {
		out.SetString("support", data.Support)
	}
	if autoload, ok := data.Autoload.(*phpjson.Array); ok && autoload.Len() > 0 {
		out.SetString("autoload", autoloadJSON(autoload))
	}
	if include, ok := data.IncludePaths.(*phpjson.Array); ok && include.Len() > 0 {
		out.SetString("include_path", include)
	}
	for _, linkType := range []string{packages.Require, packages.DevRequire, packages.Provide, packages.Conflict, packages.Replace} {
		links := pkg.Links(linkType)
		if len(links) == 0 {
			continue
		}
		section := phpjson.NewArray()
		for _, link := range links {
			section.SetString(link.Target, link.PrettyConstraint)
		}
		out.SetString(linkType, section)
	}
	return s.writeJSON(out)
}

// autoloadJSON is appendAutoload: the PSR rules with "*" for the empty prefix and "." for an empty path,
// and the classmap.
func autoloadJSON(autoload *phpjson.Array) *phpjson.Array {
	out := phpjson.NewArray()
	for _, kind := range autoload.Keys() {
		rules, _ := autoload.Get(kind)
		switch kind.String() {
		case "psr-0", "psr-4":
			prefixes, _ := rules.(*phpjson.Array)
			psr := phpjson.NewArray()
			for _, prefix := range arrayKeys(prefixes) {
				path, _ := prefixes.Get(prefix)
				if !phpjson.Truthy(path) {
					path = "."
				}
				psr.SetString(psrPrefix(prefix), path)
			}
			out.SetString(kind.String(), psr)
		case "classmap":
			out.SetString("classmap", rules)
		}
	}
	return out
}

// describeLicense is a license line: its SPDX name, whether OSI approved it and its page, or the
// identifier alone when SPDX does not list it.
func describeLicense(id string) string {
	spdx, ok := packages.SPDXLicenseByIdentifier(id)
	if !ok {
		return id
	}
	if spdx.OSIApproved {
		return fmt.Sprintf("%s (%s) (OSI approved) %s", spdx.Name, id, spdxURL(spdx))
	}
	return fmt.Sprintf("%s (%s) %s", spdx.Name, id, spdxURL(spdx))
}

func spdxURL(license packages.SPDXLicense) string {
	return "https://spdx.org/licenses/" + license.Identifier + ".html#licenseText"
}

// relativeTime is ShowCommand::getRelativeTime, in UTC as PHP's default timezone.
func relativeTime(release, now time.Time) string {
	release, now = release.UTC(), now.UTC()
	if release.Format("20060102") == now.Format("20060102") {
		return "today"
	}
	days := int(now.Sub(release).Hours() / 24)
	if days < 0 {
		days = -days
	}
	switch {
	case days < 7:
		return "this week"
	case days < 14:
		return "last week"
	}
	years, months := calendarDiff(release, now)
	switch {
	case months < 1 && years < 1 && days < 31:
		return fmt.Sprintf("%d weeks ago", int(math.Floor(float64(days)/7)))
	case years < 1:
		return fmt.Sprintf("%d month%s ago", months, plural(months))
	}
	return fmt.Sprintf("%d year%s ago", years, plural(years))
}

// calendarDiff is the years and months of DateTime::diff between two times, from to to.
func calendarDiff(from, to time.Time) (years, months int) {
	if to.Before(from) {
		from, to = to, from
	}
	total := (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
	if clock(to) < clock(from) {
		total--
	}
	return total / 12, total % 12
}

// clock orders the day of the month and the time of day, for comparing two dates within their months.
func clock(t time.Time) string { return t.Format("02 15:04:05.000000000") }

func plural(n int) string {
	if n > 1 {
		return "s"
	}
	return ""
}

// phpStrings is the values of a PHP array as strings.
func phpStrings(list *phpjson.Array) []string {
	if list == nil {
		return nil
	}
	var out []string
	for _, value := range list.Values() {
		out = append(out, phpjson.ToString(value))
	}
	return out
}

func arrayKeys(a *phpjson.Array) []phpjson.Key {
	if a == nil {
		return nil
	}
	return a.Keys()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
