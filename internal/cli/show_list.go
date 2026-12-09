package cli

import (
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// showTypes are the headings Composer lists packages under, in its order, and whether each shows versions.
var showTypes = []struct {
	name        string
	showVersion bool
}{{"platform", true}, {"locked", true}, {"available", false}, {"installed", true}}

// showEntry is one listed name: a package, or only a name when a Composer repository lists names.
type showEntry struct {
	name string
	pkg  packages.Interface
}

// showRow is one listed package, with the lengths the text columns pad to.
type showRow struct {
	data *phpjson.Array
	name string
	// version, latest, releaseAge and description are set when the row has them. Path is nil, false or
	// a string.
	version, latest, status, releaseAge, description *string
	path                                             any
	hasPath, direct                                  bool
	link, warning                                    string
}

// showColumns are one type's column widths and what it writes.
type showColumns struct {
	name, version, latest, releaseDate      int
	writeVersion, writeLatest, writeRelease bool
	writeDescription                        bool
}

// writeList lists the packages of the repositories whose names match pattern, as ShowCommand does
// without a package name or with a wildcard.
func (s *show) writeList(pattern *regexp.Regexp) error {
	in, io := s.c.Input, s.c.IO
	var direct []string
	if in.OptionBool("direct") {
		direct = s.rootRequires()
	}
	if in.OptionBool("path") && s.p == nil {
		io.WriteError(`No composer.json found in the current directory, disabling "path" option`)
	}
	listed, err := s.listedPackages(pattern, direct)
	if err != nil {
		return err
	}

	ignored := packages.NamesToRegexp(lowerAll(optionStrings(in, "ignore")))
	latest := map[string]packages.Interface{}
	withheld := map[string]*withheldRelease{}
	lookups := map[string][]packages.Interface{}
	if s.latest {
		var all []packages.Interface
		for _, typ := range []string{"platform", "locked", "installed"} {
			for _, entry := range listed[typ] {
				if entry.pkg != nil && !ignored.MatchString(entry.pkg.PrettyName()) {
					lookups[typ] = append(lookups[typ], entry.pkg)
					all = append(all, entry.pkg)
				}
			}
		}
		if err := s.preloadLatest(all); err != nil {
			return err
		}
	}

	nameOnly, withPath := in.OptionBool("name-only"), in.OptionBool("path") && s.p != nil
	outdated, strict := in.OptionBool("outdated"), in.OptionBool("strict")
	majorOnly := in.OptionBool("major-only")
	rootRequires := s.rootRequires()
	exitCode := 0
	var order []string
	views := map[string][]showRow{}
	columns := map[string]showColumns{}
	for _, typ := range showTypes {
		entries, ok := listed[typ.name]
		if !ok {
			continue
		}
		for _, pkg := range lookups[typ.name] {
			delete(withheld, pkg.PrettyName())
			found, held, err := s.findLatest(pkg)
			if err != nil {
				return err
			}
			if found != nil {
				latest[pkg.PrettyName()] = found
			}
			if held != nil {
				withheld[pkg.PrettyName()] = held
			}
		}

		col := showColumns{writeVersion: !nameOnly && !withPath && typ.showVersion, writeDescription: !nameOnly && !withPath}
		col.writeLatest = col.writeVersion && s.latest
		col.writeRelease = col.writeLatest && (in.OptionBool("sort-by-age") || s.format == "json")
		writePath := !nameOnly && withPath
		if in.OptionBool("sort-by-age") {
			sortByAge(entries)
		}

		hasOutdated := false
		rows := []showRow{}
		for _, entry := range entries {
			if entry.pkg == nil {
				row := showRow{data: phpjson.NewArray(), name: entry.name}
				row.data.SetString("name", entry.name)
				col.name = max(col.name, len(entry.name))
				rows = append(rows, row)
				continue
			}
			pkg := entry.pkg
			latestPkg := latest[pkg.PrettyName()]
			upToDate := latestPkg != nil && fullPrettyVersion(latestPkg) == fullPrettyVersion(pkg) && !latestPkg.Data().IsAbandoned()
			// With --major-only, a package without a newer major version is up to date.
			upToDate = upToDate || (latestPkg == nil && majorOnly)
			held := withheld[pkg.PrettyName()]
			if outdated && (ignored.MatchString(pkg.PrettyName()) || (upToDate && held == nil)) {
				continue
			}
			// A release still in the cooldown cannot be installed yet, so it does not make the package outdated.
			if (outdated || strict) && !upToDate {
				hasOutdated = true
			}

			rows = append(rows, s.packageRow(pkg, latestPkg, held, &col, rootRequires, nameOnly, writePath))
		}
		order = append(order, typ.name)
		views[typ.name], columns[typ.name] = rows, col
		if strict && hasOutdated {
			exitCode = 1
			break
		}
	}

	if s.format == "json" {
		view := phpjson.NewArray()
		for _, typ := range order {
			list := phpjson.NewArray()
			for _, row := range views[typ] {
				list.Append(row.data)
			}
			view.SetString(typ, list)
		}
		if err := s.writeJSON(view); err != nil {
			return err
		}
	} else {
		s.printTypes(order, views, columns)
	}
	if exitCode != 0 {
		return &ExitError{Code: exitCode}
	}
	return nil
}

// packageRow is one installed package's row of the list and its JSON object, widening col for its values.
func (s *show) packageRow(pkg, latestPkg packages.Interface, held *withheldRelease, col *showColumns, rootRequires []string, nameOnly, writePath bool) showRow {
	row := showRow{data: phpjson.NewArray(), name: pkg.PrettyName(), direct: slices.Contains(rootRequires, pkg.Name())}
	row.data.SetString("name", row.name)
	row.data.SetString("direct-dependency", row.direct)
	if s.format != "json" || !nameOnly {
		homepage, source := packages.Homepage(pkg), packages.ViewSourceURL(pkg)
		row.data.SetString("homepage", phpString(homepage))
		row.data.SetString("source", phpString(source))
		// The link is the source, then the homepage, as PHP's ?? picks the first that is not null.
		if source != nil {
			row.link = *source
		} else if homepage != nil {
			row.link = *homepage
		}
	}
	col.name = max(col.name, len(row.name))
	if col.writeVersion {
		v := fullPrettyVersion(pkg)
		if s.format == "text" {
			v = strings.TrimLeft(v, "v")
		}
		row.version = &v
		row.data.SetString("version", v)
		col.version = max(col.version, len(v))
	}
	if col.writeRelease {
		age, date := "", ""
		if released := pkg.Data().ReleaseDate; released != nil {
			age = strings.ReplaceAll(relativeTime(*released, time.Now()), " ago", " old")
			if !strings.Contains(age, " old") {
				age = "from " + age
			}
			col.releaseDate = max(col.releaseDate, len(age))
			date = released.Format(atomLayout)
		}
		row.releaseAge = &age
		row.data.SetString("release-age", age)
		row.data.SetString("release-date", date)
	}
	s.setLatest(&row, col, pkg, latestPkg, held)
	if col.writeDescription && isComplete(pkg) {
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
	var abandoned any = false
	if latestPkg != nil && latestPkg.Data().IsAbandoned() {
		replacement, replaced := latestPkg.Data().ReplacementPackage()
		suggestion := "No replacement was suggested"
		abandoned = true
		if replaced {
			suggestion, abandoned = "Use "+replacement+" instead", replacement
		}
		row.warning = "Package " + pkg.PrettyName() + " is abandoned, you should avoid using it. " + suggestion + "."
		row.data.SetString("warning", row.warning)
	}
	row.data.SetString("abandoned", abandoned)
	return row
}

// setLatest fills a row's latest version and update status: the installable update, else the release
// waiting for the cooldown to end, or "[none matched]" when nothing was found.
func (s *show) setLatest(row *showRow, col *showColumns, pkg, latestPkg packages.Interface, held *withheldRelease) {
	if !col.writeLatest {
		return
	}
	installable := latestPkg != nil && fullPrettyVersion(latestPkg) != fullPrettyVersion(pkg)
	shown := latestPkg
	if held != nil && !installable {
		shown = held.pkg
	}
	if shown == nil {
		none, status := "[none matched]", upToDate
		row.latest, row.status = &none, &status
		row.data.SetString("latest", none)
		row.data.SetString("latest-status", status)
		col.latest = max(col.latest, len(none))
		return
	}
	short := ""
	if held != nil && s.cooldown != nil {
		short = s.cooldown.TimeUntilAvailable(held.releaseDate, time.Now(), true)
	}
	text := fullPrettyVersion(shown)
	if s.format == "text" {
		text = strings.TrimLeft(text, "v")
	}
	row.data.SetString("latest", text)
	released := ""
	if date := shown.Data().ReleaseDate; date != nil {
		released = date.Format(atomLayout)
	}
	row.data.SetString("latest-release-date", released)
	var status string
	if held != nil && !installable {
		status = inCooldown
		row.data.SetString("latest-status", status)
		row.data.SetString("cooldown-available-in", held.availableIn)
		if s.format == "text" {
			text += " (" + short + " left)"
		}
	} else {
		status = updateStatus(shown, pkg)
		row.data.SetString("latest-status", status)
		if held != nil {
			waiting := fullPrettyVersion(held.pkg)
			row.data.SetString("cooldown-latest", waiting)
			row.data.SetString("cooldown-available-in", held.availableIn)
			if s.format == "text" {
				text += " (" + strings.TrimLeft(waiting, "v") + " in " + short + ")"
			}
		}
	}
	if s.format == "text" {
		row.data.SetString("latest", text)
	}
	row.latest, row.status = &text, &status
	col.latest = max(col.latest, len(text))
}

// printTypes prints each type's rows as ShowCommand does, or in Pico's design on a terminal.
func (s *show) printTypes(order []string, views map[string][]showRow, columns map[string]showColumns) {
	in, io := s.c.Input, s.c.IO
	anyRows := false
	for _, typ := range order {
		anyRows = anyRows || len(views[typ]) > 0
	}
	if s.view != nil {
		s.drawTypes(order, views, columns, anyRows)
		return
	}
	if s.latest && anyRows {
		s.writeLegend()
	}
	showAll := in.OptionBool("all")
	indent := ""
	if showAll {
		indent = "  "
	}
	width := terminalWidth(s.c)
	for _, typ := range order {
		rows, col := views[typ], columns[typ]
		versionFits := col.name+col.version+3 <= width
		latestFits := col.name+col.version+col.latest+3 <= width
		releaseFits := col.name+col.version+col.latest+col.releaseDate+3 <= width
		descriptionFits := col.name+col.version+col.latest+col.releaseDate+24 <= width
		if latestFits && !io.Decorated() {
			col.latest += 2
		}
		if showAll {
			tag := "info"
			if typ == "available" {
				tag = "comment"
			}
			io.Write("<" + tag + ">" + typ + "</" + tag + ">:")
		}
		layout := printLayout{
			indent: indent, writeVersion: col.writeVersion && versionFits, writeLatest: latestFits,
			writeDescription: col.writeDescription && descriptionFits, writeRelease: col.writeRelease && releaseFits,
			width: width, columns: col,
		}
		switch {
		case col.writeLatest && !in.OptionBool("direct"):
			var direct, transitive []showRow
			for _, row := range rows {
				if row.direct {
					direct = append(direct, row)
				} else {
					transitive = append(transitive, row)
				}
			}
			for _, group := range []struct {
				title string
				rows  []showRow
			}{{"<info>Direct dependencies required in composer.json:</>", direct}, {"<info>Transitive dependencies not required in composer.json:</>", transitive}} {
				io.WriteError("")
				io.WriteError(group.title)
				if len(group.rows) == 0 {
					io.WriteError("Everything up to date")
					continue
				}
				s.printRows(group.rows, layout)
			}
		case col.writeLatest && len(rows) == 0:
			io.WriteError("All your direct dependencies are up to date")
		default:
			layout.writeLatest = col.writeLatest && latestFits
			s.printRows(rows, layout)
		}
		if showAll {
			io.Write("")
		}
	}
}

// writeLegend explains the update status marks, or their colors on a decorated output.
func (s *show) writeLegend() {
	io, outdated := s.c.IO, s.c.Input.OptionBool("outdated")
	if !io.Decorated() {
		io.WriteError("Legend:")
		io.WriteError("! patch or minor release available - update recommended")
		io.WriteError("~ major release available - update possible")
		if s.cooldown != nil {
			io.WriteError("c newer release still in the cooldown period - not installable yet")
		}
		if !outdated {
			io.WriteError("= up to date version")
		}
		return
	}
	io.WriteError("<info>Color legend:</info>")
	io.WriteError("- <highlight>patch or minor</highlight> release available - update recommended")
	io.WriteError("- <comment>major</comment> release available - update possible")
	if s.cooldown != nil {
		io.WriteError("- release still in the cooldown period - not installable yet (shown without color)")
	}
	if !outdated {
		io.WriteError("- <info>up to date</info> version")
	}
}

// printLayout is what printPackages writes for one list.
type printLayout struct {
	indent                                                    string
	writeVersion, writeLatest, writeDescription, writeRelease bool
	width                                                     int
	columns                                                   showColumns
}

// printRows is ShowCommand::printPackages.
func (s *show) printRows(rows []showRow, l printLayout) {
	io, col := s.c.IO, l.columns
	padName := l.writeVersion || l.writeLatest || l.writeRelease || l.writeDescription
	padVersion := l.writeLatest || l.writeRelease || l.writeDescription
	padLatest := l.writeDescription || l.writeRelease
	for _, row := range rows {
		var line strings.Builder
		line.WriteString(l.indent)
		padding := 0
		if padName {
			padding = col.name - len(row.name)
		}
		if row.link != "" {
			line.WriteString("<href=" + ui.Escape(row.link) + ">" + row.name + "</>" + strings.Repeat(" ", max(0, padding)))
		} else {
			line.WriteString(row.name + strings.Repeat(" ", max(0, padding)))
		}
		if row.version != nil && l.writeVersion {
			line.WriteString(" " + padRight(*row.version, col.version, padVersion))
		}
		if row.latest != nil && row.status != nil && l.writeLatest {
			text := *row.latest
			if !io.Decorated() {
				text = statusMark(*row.status) + " " + text
			}
			text = padRight(text, col.latest, padLatest)
			if style := statusStyle(*row.status); style != "" {
				text = "<" + style + ">" + text + "</" + style + ">"
			}
			line.WriteString(" " + text)
			if l.writeRelease && row.releaseAge != nil {
				line.WriteString(" " + padRight(*row.releaseAge, col.releaseDate, l.writeDescription))
			}
		}
		if row.description != nil && l.writeDescription {
			description := strtok(*row.description)
			remaining := l.width - col.name - col.version - col.releaseDate - 4
			if l.writeLatest {
				remaining -= col.latest
			}
			if remaining <= 0 {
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
		io.Write(line.String())
		if row.warning != "" {
			io.Write(composerTagged("warning", ui.Escape(row.warning)))
		}
	}
}

// padRight is str_pad to length when pad is set.
func padRight(text string, length int, pad bool) string {
	if !pad {
		return text
	}
	return text + strings.Repeat(" ", max(0, length-len(text)))
}

// listedPackages collects, per type, the newest package of each name with aliases unwrapped, sorted by
// name. Composer repositories list names only, and the platform's disabled packages are always listed.
func (s *show) listedPackages(pattern *regexp.Regexp, direct []string) (map[string][]showEntry, error) {
	byType := map[string]map[string]showEntry{}
	add := func(typ string, entry showEntry) {
		if byType[typ] == nil {
			byType[typ] = map[string]showEntry{}
		}
		byType[typ][entry.name] = entry
	}
	installed := s.repo.Repositories()
	filter, _ := s.c.Input.Argument("package").(string)
	for _, repo := range flattenRepositories(s.repos) {
		typ := "available"
		switch {
		case s.platformRepo != nil && repo == repository.Repository(s.platformRepo):
			typ = "platform"
		case s.lockedRepo != nil && repo == s.lockedRepo:
			typ = "locked"
		case repo == repository.Repository(s.repo) || slices.Contains(installed, repo):
			typ = "installed"
		}
		if composer, ok := repo.(*repository.Composer); ok {
			names, err := composer.PackageNames(filter)
			if err != nil {
				return nil, err
			}
			for _, name := range names {
				add(typ, showEntry{name: name})
			}
			continue
		}
		pkgs, err := repo.Packages()
		if err != nil {
			return nil, err
		}
		for _, pkg := range pkgs {
			if existing, ok := byType[typ][pkg.Name()]; ok && existing.pkg != nil && !version.VersionCompare(existing.pkg.Version(), pkg.Version(), "<") {
				continue
			}
			pkg = unaliased(pkg)
			if (pattern == nil || pattern.MatchString(pkg.Name())) && (direct == nil || slices.Contains(direct, pkg.Name())) {
				add(typ, showEntry{name: pkg.Name(), pkg: pkg})
			}
		}
		if platform, ok := repo.(*repository.Platform); ok && platform == s.platformRepo {
			for _, pkg := range platform.Platform().Disabled {
				add(typ, showEntry{name: pkg.Name(), pkg: pkg})
			}
		}
	}
	listed := map[string][]showEntry{}
	for typ, entries := range byType {
		names := make([]string, 0, len(entries))
		for name := range entries {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			listed[typ] = append(listed[typ], entries[name])
		}
	}
	return listed, nil
}

// flattenRepositories is RepositoryUtils::flattenRepositories: composites unfolded and filters unwrapped.
func flattenRepositories(repo repository.Repository) []repository.Repository {
	switch r := repo.(type) {
	case *repository.Filter:
		return flattenRepositories(r.Repository())
	case *repository.Composite:
		var flat []repository.Repository
		for _, inner := range r.Repositories() {
			flat = append(flat, flattenRepositories(inner)...)
		}
		return flat
	case *repository.Installed:
		var flat []repository.Repository
		for _, inner := range r.Repositories() {
			flat = append(flat, flattenRepositories(inner)...)
		}
		return flat
	}
	return []repository.Repository{repo}
}

// sortByAge sorts the packages by release date, oldest first. Names without a package keep their place
// against each other, as the comparison calls them equal.
func sortByAge(entries []showEntry) {
	slices.SortStableFunc(entries, func(a, b showEntry) int {
		if a.pkg == nil || b.pkg == nil {
			return 0
		}
		ra, rb := a.pkg.Data().ReleaseDate, b.pkg.Data().ReleaseDate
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

// drawTypes lists the packages in Pico's design (decision 0016): a panel per type, or with latest
// versions a panel for the packages the project requires and one for the rest, then a summary and the
// update to run.
func (s *show) drawTypes(order []string, views map[string][]showRow, columns map[string]showColumns, anyRows bool) {
	v := s.view
	defer v.flush()
	var latestRows []showRow
	for _, typ := range order {
		rows, col := views[typ], columns[typ]
		if col.writeLatest && len(rows) == 0 {
			v.card(ui.Card{Tone: ui.ToneSuccess, Title: "Everything is up to date"})
			continue
		}
		title := strings.ToUpper(typ[:1]) + typ[1:] + " packages (" + strconv.Itoa(len(rows)) + ")"
		if !col.writeLatest {
			v.section(title, s.reportRows(rows, col))
			continue
		}
		latestRows = append(latestRows, rows...)
		if s.c.Input.OptionBool("direct") {
			v.section("Required by "+ui.ManifestName(), s.reportRows(rows, col))
			continue
		}
		var direct, transitive []showRow
		for _, row := range rows {
			if row.direct {
				direct = append(direct, row)
			} else {
				transitive = append(transitive, row)
			}
		}
		if len(direct) > 0 {
			v.section("Required by "+ui.ManifestName(), s.reportRows(direct, col))
		}
		if len(transitive) > 0 {
			v.section("Pulled in by other packages", s.reportRows(transitive, col))
		}
	}
	if s.latest && anyRows {
		s.updateSummary(latestRows)
	}
}

// reportRows are the list's rows as panel rows: the name, the version, the latest version with the size
// of the change, the release age and the description.
func (s *show) reportRows(rows []showRow, col showColumns) []reportRow {
	out := make([]reportRow, 0, len(rows))
	for _, row := range rows {
		name := "<pico-name>" + ui.Escape(row.name) + "</pico-name>"
		if row.link != "" {
			name = "<href=" + ui.Escape(row.link) + ">" + name + "</>"
		}
		cells := []string{name}
		if row.version != nil {
			cells = append(cells, ui.Escape(*row.version))
		}
		if row.latest != nil && row.status != nil {
			style, label := updateBadge(*row.status, row)
			cells = append(cells, "<pico-muted>"+arrow(s.c.IO)+"</pico-muted> <"+style+">"+ui.Escape(*row.latest)+"</"+style+">", badge(style, label))
		}
		if row.releaseAge != nil && col.writeRelease {
			cells = append(cells, "<pico-muted>"+ui.Escape(*row.releaseAge)+"</pico-muted>")
		}
		if row.description != nil {
			cells = append(cells, "<pico-muted>"+ui.Escape(strtok(*row.description))+"</pico-muted>")
		}
		r := reportRow{cells: cells}
		if row.warning != "" {
			note := "abandoned, with no replacement suggested"
			if replacement, ok := row.data.GetString("abandoned"); ok {
				if name, ok := replacement.(string); ok {
					note = "abandoned, use " + name + " instead"
				}
			}
			r.notes = append(r.notes, "<pico-warning>! "+ui.Escape(note)+"</pico-warning>")
		}
		out = append(out, r)
	}
	return out
}

// updateBadge is the style and label of a row's update: patch, minor, major, up to date or in cooldown.
func updateBadge(status string, row showRow) (style, label string) {
	switch status {
	case upToDate:
		return "pico-success", "up to date"
	case updatePossible:
		return "pico-danger", "major"
	case semverSafeUpdate:
		if row.version != nil && row.latest != nil && sameMinor(*row.version, *row.latest) {
			return "pico-success", "patch"
		}
		return "pico-warning", "minor"
	}
	return "pico-muted", "cooldown"
}

// sameMinor is whether two versions share their major and minor numbers.
func sameMinor(a, b string) bool {
	parts := func(v string) []string {
		fields := strings.SplitN(strings.TrimLeft(v, "vV"), ".", 3)
		return fields[:min(len(fields), 2)]
	}
	return slices.Equal(parts(a), parts(b))
}

// updateSummary counts the updates and names the command that applies the safe ones.
func (s *show) updateSummary(rows []showRow) {
	v := s.view
	var safe []string
	major, abandoned := 0, 0
	var firstMajor showRow
	for _, row := range rows {
		if row.status == nil {
			continue
		}
		switch *row.status {
		case semverSafeUpdate:
			if row.direct {
				safe = append(safe, row.name)
			}
		case updatePossible:
			if major == 0 {
				firstMajor = row
			}
			major++
		}
		if row.warning != "" {
			abandoned++
		}
	}
	safeCount := 0
	for _, row := range rows {
		if row.status != nil && *row.status == semverSafeUpdate {
			safeCount++
		}
	}
	v.addSummary(ui.Count(safeCount, "safe update"))
	if major > 0 {
		v.addSummary("<pico-danger>" + ui.Count(major, "major update") + "</pico-danger>")
	}
	if abandoned > 0 {
		v.addSummary("<pico-warning>" + strconv.Itoa(abandoned) + " abandoned</pico-warning>")
	}
	if safeCount == 0 && major == 0 {
		return
	}
	card := ui.Card{Tone: ui.ToneNote, Title: "Next steps"}
	if safeCount > 0 {
		command := "pico update"
		if len(safe) > 0 && len(safe) <= 4 && len(safe) == safeCount {
			command += " " + strings.Join(safe, " ")
		}
		card.Try = append(card.Try, "<pico-name>"+ui.Escape(command)+"</pico-name>  <pico-muted>installs the updates your constraints allow</pico-muted>")
	}
	if major > 0 && firstMajor.latest != nil {
		card.Try = append(card.Try, "<pico-name>"+ui.Escape("pico why-not "+firstMajor.name+" "+*firstMajor.latest)+"</pico-name>  <pico-muted>shows what holds a major update back</pico-muted>")
	}
	v.card(card)
}

// phpString is a string pointer as a PHP value: the string, or null.
func phpString(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

// optionStrings is an array option's values.
func optionStrings(in *Input, name string) []string {
	values, _ := in.Option(name).([]string)
	return values
}

func lowerAll(values []string) []string {
	lowered := make([]string, len(values))
	for i, v := range values {
		lowered[i] = strings.ToLower(v)
	}
	return lowered
}
