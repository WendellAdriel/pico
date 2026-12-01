package cli

import (
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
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

// infoField is one "label : value" line of a package's details. Values keep Composer's tags.
type infoField struct {
	label, value string
	// blank marks a value Pico's panel leaves out, such as an empty homepage.
	blank bool
}

// infoSection is a titled list after the fields, such as the requirements.
type infoSection struct {
	title string
	lines []string
}

// writePackageInfo is ShowCommand::printPackageInfo, with the latest version and the release the cooldown
// withholds when show looked them up.
func (s *show) writePackageInfo(pkg packages.Interface, versions []showVersion, latest packages.Interface, held *withheldRelease) error {
	io, data := s.c.IO, pkg.Data()
	installed, err := s.isInstalledPackage(pkg)
	if err != nil {
		return err
	}
	versionList, err := s.versionList(pkg, versions)
	if err != nil {
		return err
	}
	fields := []infoField{
		{"name", pkg.PrettyName(), false},
		{"descrip.", ui.Escape(deref(data.Description)), data.Description == nil || *data.Description == ""},
		{"keywords", ui.Escape(strings.Join(phpStrings(data.Keywords), ", ")), len(phpStrings(data.Keywords)) == 0},
		{"versions", versionList, false},
	}
	if installed && data.ReleaseDate != nil {
		fields = append(fields, infoField{"released", data.ReleaseDate.Format("2006-01-02") + ", " + relativeTime(*data.ReleaseDate, time.Now()), false})
	}
	installable := latest != nil && fullPrettyVersion(latest) != fullPrettyVersion(pkg)
	switch {
	case held != nil && !installable:
		fields = append(fields, infoField{"latest", ui.Escape(held.pkg.PrettyVersion()) + " (still in the cooldown period, " + held.availableIn + " left)", false})
		if latest == nil {
			latest = pkg
		}
	case latest != nil:
		style := statusStyle(updateStatus(latest, pkg))
		released := ""
		if date := latest.Data().ReleaseDate; date != nil {
			released = " released " + date.Format("2006-01-02") + ", " + relativeTime(*date, time.Now())
		}
		fields = append(fields, infoField{"latest", "<" + style + ">" + latest.PrettyVersion() + "</" + style + ">" + released, false})
		if held != nil {
			fields = append(fields, infoField{"cooldown", ui.Escape(held.pkg.PrettyVersion()) + " (still in the cooldown period, " + held.availableIn + " left)", false})
		}
	default:
		latest = pkg
	}
	fields = append(fields, infoField{"type", ui.Escape(data.PackageType()), false})
	for _, license := range phpStrings(data.License) {
		fields = append(fields, infoField{"license", ui.Escape(describeLicense(license)), false})
	}
	fields = append(fields,
		infoField{"homepage", ui.Escape(deref(data.Homepage)), data.Homepage == nil || *data.Homepage == ""},
		infoField{"source", sourceLine(data.SourceType, data.SourceURL, data.SourceReference), data.SourceType == nil},
		infoField{"dist", sourceLine(data.DistType, data.DistURL, data.DistReference), data.DistType == nil},
	)
	if installed {
		path, ok, resolved := s.installPath(pkg)
		switch {
		case !ok:
			fields = append(fields, infoField{"path", "null", true})
		case resolved:
			fields = append(fields, infoField{"path", path, false})
		default:
			fields = append(fields, infoField{"path", "", true})
		}
	}
	fields = append(fields, infoField{"names", ui.Escape(strings.Join(pkg.Names(true), ", ")), false})

	var sections []infoSection
	if data.Support != nil && data.Support.Len() > 0 {
		support := infoSection{title: "support"}
		for _, key := range data.Support.Keys() {
			value, _ := data.Support.Get(key)
			support.lines = append(support.lines, "<comment>"+ui.Escape(key.String())+"</comment> : "+ui.Escape(phpjson.ToString(value)))
		}
		sections = append(sections, support)
	}
	sections = append(sections, autoloadSection(pkg), linkSection(pkg, packages.Require, "requires"), linkSection(pkg, packages.DevRequire, "requires (dev)"))
	if data.Suggests != nil && data.Suggests.Len() > 0 {
		suggests := infoSection{title: "suggests"}
		for _, key := range data.Suggests.Keys() {
			reason, _ := data.Suggests.Get(key)
			suggests.lines = append(suggests.lines, ui.Escape(key.String())+" <comment>"+ui.Escape(phpjson.ToString(reason))+"</comment>")
		}
		sections = append(sections, suggests)
	}
	for _, section := range showLinkTitles {
		sections = append(sections, linkSection(pkg, section.linkType, section.title))
	}

	var abandoned *ui.Notice
	if latest.Data().IsAbandoned() {
		suggestion := ""
		replacement, replaced := latest.Data().ReplacementPackage()
		if replaced {
			suggestion = " The author suggests using the " + ui.Escape(replacement) + " package instead."
		}
		notice := ui.Warning("<warning>Attention: This package is abandoned and no longer maintained."+suggestion+"</warning>",
			ui.Escape(pkg.PrettyName()+" is abandoned"), "Its author no longer maintains it.")
		if replaced {
			notice = notice.WithTry(ui.Escape("pico require " + replacement))
		}
		abandoned = &notice
	}
	if s.view != nil {
		s.drawPackageInfo(pkg.PrettyName(), fields[1:], sections, abandoned)
		return nil
	}
	for _, field := range fields {
		io.Write("<info>" + field.label + "</info>" + strings.Repeat(" ", 8-len(field.label)) + " : " + field.value)
	}
	if abandoned != nil {
		io.Notify(ui.Normal, *abandoned)
	}
	for _, section := range sections {
		if len(section.lines) == 0 {
			continue
		}
		io.Write("\n<info>" + section.title + "</info>")
		for _, line := range section.lines {
			io.Write(line)
		}
	}
	return nil
}

// drawPackageInfo shows a package's details in Pico's design: a panel of fields, a panel per section and
// the abandoned card.
func (s *show) drawPackageInfo(name string, fields []infoField, sections []infoSection, abandoned *ui.Notice) {
	v := s.view
	labels := map[string]string{"descrip.": "description"}
	var rows []reportRow
	for _, field := range fields {
		if field.blank {
			continue
		}
		label := field.label
		if pretty, ok := labels[label]; ok {
			label = pretty
		}
		value := field.value
		if label == "path" {
			value = ui.Escape(displayPath(s.c, value))
		}
		rows = append(rows, reportRow{cells: []string{"<pico-muted>" + strings.ToUpper(label[:1]) + label[1:] + "</pico-muted>", value}, wrap: true})
	}
	v.section(name, rows)
	for _, section := range sections {
		if len(section.lines) == 0 {
			continue
		}
		var lines []string
		indent := ""
		for _, line := range section.lines {
			// Autoload kinds head the rules under them.
			if strings.HasPrefix(line, "<comment>") && strings.HasSuffix(line, "</comment>") {
				lines = append(lines, "<pico-accent>"+strings.TrimSuffix(strings.TrimPrefix(line, "<comment>"), "</comment>")+"</pico-accent>")
				indent = "  "
				continue
			}
			lines = append(lines, indent+line)
		}
		v.textSection(strings.ToUpper(section.title[:1])+section.title[1:], lines)
	}
	if abandoned != nil {
		v.card(abandoned.Card)
	}
	v.flush()
}

// versionList is printVersions: every version found, newest first, with the installed ones starred.
func (s *show) versionList(pkg packages.Interface, versions []showVersion) (string, error) {
	pretty := make([]string, len(versions))
	for i, v := range versions {
		pretty[i] = v.pretty
	}
	sorted, err := version.Rsort(pretty)
	if err != nil {
		return "", err
	}
	installed, err := s.repo.FindPackages(pkg.Name(), nil)
	if err != nil {
		return "", err
	}
	formatted := make([]string, len(sorted))
	for i, v := range sorted {
		formatted[i] = ui.Escape(v)
	}
	for _, candidate := range installed {
		if i := slices.Index(sorted, candidate.PrettyVersion()); i >= 0 {
			formatted[i] = "<info>* " + ui.Escape(candidate.PrettyVersion()) + "</info>"
		}
	}
	return strings.Join(formatted, ", "), nil
}

// autoloadSection lists the autoload rules: the PSR prefixes and the classmap, and the include paths.
func autoloadSection(pkg packages.Interface) infoSection {
	section := infoSection{title: "autoload"}
	autoload, ok := pkg.Data().Autoload.(*phpjson.Array)
	if !ok || autoload.Len() == 0 {
		return section
	}
	for _, kind := range autoload.Keys() {
		rules, _ := autoload.Get(kind)
		section.lines = append(section.lines, "<comment>"+kind.String()+"</comment>")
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
				section.lines = append(section.lines, ui.Escape(psrPrefix(prefix)+" => "+text))
			}
		case "classmap":
			list, _ := rules.(*phpjson.Array)
			section.lines = append(section.lines, ui.Escape(strings.Join(phpStrings(list), ", ")))
		}
	}
	if include, ok := pkg.Data().IncludePaths.(*phpjson.Array); ok && include.Len() > 0 {
		section.lines = append(section.lines, "<comment>include-path</comment>", ui.Escape(strings.Join(phpStrings(include), ", ")))
	}
	return section
}

// psrPrefix is a PSR prefix as show prints it: an empty prefix, or "0", is "*".
func psrPrefix(key phpjson.Key) string {
	if !phpjson.Truthy(key.String()) {
		return "*"
	}
	return key.String()
}

// linkSection lists one kind of link with its constraint as written.
func linkSection(pkg packages.Interface, linkType, title string) infoSection {
	section := infoSection{title: title}
	for _, link := range pkg.Links(linkType) {
		section.lines = append(section.lines, ui.Escape(link.Target)+" <comment>"+ui.Escape(link.PrettyConstraint)+"</comment>")
	}
	return section
}

// writePackageJSON is ShowCommand::printPackageInfoAsJson, with the latest version and the release the
// cooldown withholds when show looked them up.
func (s *show) writePackageJSON(pkg packages.Interface, versions []showVersion, latest packages.Interface, held *withheldRelease) error {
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
	installable := latest != nil && fullPrettyVersion(latest) != fullPrettyVersion(pkg)
	switch {
	case held != nil && !installable:
		out.SetString("latest", held.pkg.PrettyVersion())
		out.SetString("latest-status", inCooldown)
		out.SetString("cooldown-available-in", held.availableIn)
	case latest != nil:
		out.SetString("latest", latest.PrettyVersion())
		if held != nil {
			out.SetString("cooldown-latest", held.pkg.PrettyVersion())
			out.SetString("cooldown-available-in", held.availableIn)
		}
	}
	if latest == nil {
		latest = pkg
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
	if latest.Data().IsAbandoned() {
		var replacement any
		if name, ok := latest.Data().ReplacementPackage(); ok {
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

// sourceLine is a source or dist line of show: the type, the URL highlighted and the reference, each
// escaped.
func sourceLine(kind, url, reference *string) string {
	return ui.Escape("["+deref(kind)+"] ") + "<comment>" + ui.Escape(deref(url)) + "</comment> " + ui.Escape(deref(reference))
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
