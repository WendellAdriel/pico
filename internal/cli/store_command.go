package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// storeActions are the actions of pico store, in the order help lists them.
var storeActions = []string{"path", "status", "verify", "repair", "prune", "delete", "export", "import"}

var storeCommand = Command{Name: "store", Description: "Shows and manages Pico's package store",
	Help: "The <info>store</info> command manages the package store all your projects install from:\n\n" +
		"  <info>%command.full_name% path</info>                    prints where the store is\n" +
		"  <info>%command.full_name% status [--entries]</info>      shows what it holds and the disk it saves\n" +
		"  <info>%command.full_name% verify</info>                  checks every stored file\n" +
		"  <info>%command.full_name% repair</info>                  removes what verify reports\n" +
		"  <info>%command.full_name% prune [--keep=7d]</info>       removes packages no project used lately\n" +
		"  <info>%command.full_name% delete vendor/package[:version]...</info> removes packages\n" +
		"  <info>%command.full_name% export <file|-> [--all]</info> writes this project's packages to a file\n" +
		"  <info>%command.full_name% import <file|-></info>         adds the packages of an export",
	Definition: Definition{
		Arguments: []Argument{
			{Name: "action", Required: true, Description: "path, status, verify, repair, prune, delete, export or import"},
			{Name: "args", Array: true, Description: "The packages to delete, or the file to export to or import from", Default: []string{}},
		},
		Options: []Option{
			{Name: "entries", Description: "status: list every package", Default: false},
			{Name: "keep", AcceptValue: true, ValueRequired: true, Description: "prune: keep packages used within this time, such as 7d or 36h", Default: "7d"},
			{Name: "force", Description: "delete: delete packages that projects use", Default: false},
			{Name: "all", Description: "export: every package in the store, not only this project's", Default: false},
			{Name: "format", Shortcut: "f", AcceptValue: true, ValueRequired: true, Description: "status, verify and prune: text or json", Default: "text"},
		},
	},
	Run: runStore}

// storeRun is one pico store run: the command context, the store directory and its report view.
type storeRun struct {
	c    *Context
	dir  string
	args []string
	view *reportView
	json bool
}

func runStore(c *Context) error {
	c.IO.Wording = PicoWording
	action := strings.ToLower(c.Input.Argument("action").(string))
	if !slices.Contains(storeActions, action) {
		return consoleErrorf("Unknown store action %q. Use one of: %s.", action, strings.Join(storeActions, ", ")).
			titled("Unknown store action "+ui.Escape(action), "Use one of: <pico-name>"+strings.Join(storeActions, "</pico-name>, <pico-name>")+"</pico-name>.")
	}
	dir, err := store.DefaultDir(c.Env.Getenv)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(getwd(c.Env), dir)
	}
	args, _ := c.Input.Argument("args").([]string)
	r := &storeRun{c: c, dir: dir, args: args}
	switch format := c.Input.OptionString("format"); format {
	case "text":
	case "json":
		if action != "status" && action != "verify" && action != "prune" {
			return consoleErrorf("--format json works with status, verify and prune.").titled("--format json works with status, verify and prune")
		}
		r.json = true
	default:
		return consoleErrorf("Unsupported format %q. Use text or json.", format).titled("Unsupported format "+ui.Escape(format), "Use text or json.")
	}
	if action == "path" {
		c.IO.Write(ui.Escape(dir))
		return nil
	}
	// A report on stdout would mix with an export written there.
	toStdout := action == "export" && len(args) > 0 && args[0] == "-"
	if drawsReports(c.IO) && !r.json && !toStdout {
		r.view = startReport(c, "store", r.headerDetail(action))
	}
	switch action {
	case "status":
		return r.status()
	case "verify":
		return r.verify()
	case "repair":
		return r.repair()
	case "prune":
		return r.prune()
	case "delete":
		return r.delete()
	case "export":
		return r.export()
	}
	return r.importExport()
}

func (r *storeRun) headerDetail(action string) string {
	switch action {
	case "prune":
		return "prune  keep " + r.c.Input.OptionString("keep")
	case "delete":
		return "delete  " + strings.Join(r.args, " ")
	case "export":
		target := "store export"
		if len(r.args) > 0 {
			target = r.args[0]
		}
		if r.c.Input.OptionBool("all") {
			return "export  all → " + target
		}
		return "export  " + ui.LockName() + " → " + target
	case "import":
		if len(r.args) > 0 {
			return "import  " + r.args[0]
		}
	}
	return action + "  " + tildePath(r.c.Env, r.dir)
}

// readable opens the store for an action that only reads it, under the shared lock, writing nothing.
func (r *storeRun) readable() (*store.Store, store.Unlock, error) {
	s := store.OpenExisting(r.dir)
	unlock, err := s.Shared(r.c.Ctx)
	return s, unlock, err
}

// writable opens the store for an action that changes it, or explains that it cannot be changed.
func (r *storeRun) writable() (*store.Store, error) {
	s, err := store.Open(r.dir)
	if err != nil {
		return nil, r.readOnly(err)
	}
	return s, nil
}

// readOnly turns a failure to write the store into a card, and passes other errors on.
func (r *storeRun) readOnly(err error) error {
	if !isReadOnly(err) {
		return err
	}
	shown := tildePath(r.c.Env, r.dir)
	ui.Report(r.c.IO, ui.Normal, ui.Failure("<error>The store at "+ui.Escape(shown)+" is read-only, nothing was changed.</error>",
		"The store is read-only", ui.Escape("Pico can read "+shown+" but not change it. Nothing was changed."),
	).WithTry("<pico-name>pico store status</pico-name> <pico-muted>and</pico-muted> <pico-name>pico store verify</pico-name> <pico-muted>still work</pico-muted>"))
	return &ExitError{Code: 1}
}

func isReadOnly(err error) bool {
	return errors.Is(err, fs.ErrPermission) || errors.Is(err, unix.EROFS)
}

// fail reports a notice and ends the command with exit code 1.
func (r *storeRun) fail(n ui.Notice) error {
	ui.Report(r.c.IO, ui.Normal, n)
	return &ExitError{Code: 1}
}

// storedName is a stored package as the lock files of the projects that use it name it.
type storedName struct{ name, version string }

// storeNames maps package index IDs to names, from the pico.lock of each live project and the current
// directory (decision 13.2 A). The store records no names itself.
func (r *storeRun) storeNames(leases []store.ProjectLease) map[string]storedName {
	byIntegrity := map[string]storedName{}
	dirs := []string{getwd(r.c.Env)}
	for _, lease := range leases {
		if lease.Live {
			dirs = append(dirs, lease.Project)
		}
	}
	for _, dir := range dirs {
		data, err := os.ReadFile(filepath.Join(dir, manifestname.PicoLock)) // #nosec G304 -- a project's own lock file.
		if err != nil {
			continue
		}
		pl, err := lock.ParsePicoLock(data)
		if err != nil {
			r.c.IO.WriteErrorAt(ui.Verbose, "<pico-muted>Skipped "+ui.Escape(filepath.Join(dir, manifestname.PicoLock))+": "+ui.Escape(err.Error())+"</pico-muted>")
			continue
		}
		for _, p := range pl.Packages {
			if _, seen := byIntegrity[p.Integrity]; p.Integrity != "" && !seen {
				byIntegrity[p.Integrity] = storedName{p.Name, p.Version}
			}
		}
	}
	return byIntegrity
}

// nameOf is the package an ID holds, from the names map keyed by integrity.
func nameOf(names map[string]storedName, id string) (storedName, bool) {
	name, ok := names[store.IntegrityOf(id)]
	return name, ok
}

// shortID is an index ID cut for people, enough to tell entries apart.
func shortID(id string) string {
	if len(id) > 16 {
		return id[:15] + "…"
	}
	return id
}

func (r *storeRun) status() error {
	s, unlock, err := r.readable()
	if err != nil {
		return err
	}
	status, err := s.Status()
	leases, leasesErr := s.Leases()
	_ = unlock()
	if err := errors.Join(err, leasesErr); err != nil {
		return err
	}
	names := r.storeNames(leases)
	entries := r.c.Input.OptionBool("entries")
	modes := projectModes(status.Projects)
	live := modes.linked + modes.cloned + modes.copied + modes.older
	switch {
	case r.json:
		return r.writeJSON(statusJSON(r.dir, status, modes, names, entries))
	case r.view == nil && entries:
		for _, e := range sortedEntries(status.Entries, names) {
			name, ok := nameOf(names, e.ID)
			if !ok {
				name = storedName{"-", "-"}
			}
			r.c.IO.Write(ui.Escape(fmt.Sprintf("%s %s %s %d %d", name.name, name.version, e.ID, e.DiskBytes, e.Projects)))
		}
		return nil
	case r.view == nil:
		for _, line := range []string{
			"store: " + r.dir,
			"packages: " + strconv.Itoa(status.Packages),
			"unused packages: " + strconv.Itoa(status.Unused),
			"files: " + strconv.Itoa(status.Files),
			"disk bytes: " + strconv.FormatInt(status.DiskBytes, 10),
			"projects: " + strconv.Itoa(live),
			"stale leases: " + strconv.Itoa(status.StaleLeases),
			"linked projects: " + strconv.Itoa(modes.linked),
			"reused bytes: " + strconv.FormatInt(status.ReusedBytes, 10),
			"cloned projects: " + strconv.Itoa(modes.cloned),
			"copied projects: " + strconv.Itoa(modes.copied),
		} {
			r.c.IO.Write(ui.Escape(line))
		}
		return nil
	}
	if entries {
		var rows []reportRow
		var total int64
		unused := 0
		for _, e := range sortedEntries(status.Entries, names) {
			total += e.DiskBytes
			users := "<pico-muted>" + ui.Count(e.Projects, "project") + "</pico-muted>"
			if e.Projects == 0 {
				users, unused = "<pico-muted>no project uses it</pico-muted>", unused+1
			}
			if name, ok := nameOf(names, e.ID); ok {
				rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(name.name) + "</pico-name>", ui.Escape(name.version), diskSize(e.DiskBytes), users}})
			} else {
				rows = append(rows, reportRow{cells: []string{ui.Escape(shortID(e.ID)), "", diskSize(e.DiskBytes), users}})
			}
		}
		r.view.section("Packages · "+strconv.Itoa(len(rows)), rows)
		r.view.addSummary("<pico-success>"+ui.Count(len(rows), "package")+"</pico-success>", diskSize(total))
		if unused > 0 {
			r.view.addSummary(strconv.Itoa(unused) + " unused")
		}
		r.view.flush()
		return nil
	}
	gone := ""
	if status.StaleLeases > 0 {
		gone = strconv.Itoa(status.StaleLeases) + " leases from deleted projects"
		if status.StaleLeases == 1 {
			gone = "1 lease from a deleted project"
		}
	}
	r.view.section("Store", []reportRow{
		{cells: []string{"Packages", grouped(status.Packages), "<pico-muted>" + grouped(status.Packages-status.Unused) + " in use · " + grouped(status.Unused) + " unused</pico-muted>"}},
		{cells: []string{"Files", grouped(status.Files), "<pico-muted>" + diskSize(status.DiskBytes) + " on disk</pico-muted>"}},
		{cells: []string{"Projects", grouped(live), "<pico-muted>" + gone + "</pico-muted>"}},
	})
	reuse := []reportRow{
		{cells: []string{"Linked", ui.Count(modes.linked, "project"), "<pico-muted>" + diskSize(status.ReusedBytes) + " not stored twice</pico-muted>"}},
		{cells: []string{"Cloned", ui.Count(modes.cloned, "project"), "<pico-muted>shared blocks, not counted</pico-muted>"}},
		{cells: []string{"Copied", ui.Count(modes.copied, "project"), "<pico-muted>no reuse, or clones on btrfs and XFS</pico-muted>"}},
	}
	if modes.older > 0 {
		reuse = append(reuse, reportRow{cells: []string{"Earlier", ui.Count(modes.older, "project"), "<pico-muted>installed before Pico recorded how</pico-muted>"}})
	}
	r.view.section("Disk reuse", reuse)
	r.view.addSummary("<pico-success>"+ui.Count(status.Packages, "package")+"</pico-success>", diskSize(status.DiskBytes), diskSize(status.ReusedBytes)+" reused")
	if status.Unused > 0 {
		body := "No project uses " + itThem(status.Unused) + "."
		switch {
		case status.StaleLeases == 1:
			body += " 1 lease is left from a deleted project."
		case status.StaleLeases > 1:
			body += " " + strconv.Itoa(status.StaleLeases) + " leases are left from deleted projects."
		}
		r.view.card(ui.Card{Tone: ui.ToneNote, Title: ui.Count(status.Unused, "package") + " " + isAre(status.Unused) + " unused", Body: []string{body},
			Try: []string{"<pico-name>pico store prune</pico-name> <pico-muted>removes what no project used in the last 7 days</pico-muted>"}})
	}
	r.view.flush()
	return nil
}

func isAre(n int) string {
	if n == 1 {
		return "is"
	}
	return "are"
}

func itThem(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

// modeCounts groups live projects by how they got their files.
type modeCounts struct{ linked, cloned, copied, older int }

func projectModes(projects map[store.Mode]int) modeCounts {
	var m modeCounts
	for mode, n := range projects {
		switch mode {
		case store.Hardlink:
			m.linked += n
		case store.Clone:
			m.cloned += n
		case "":
			m.older += n
		default:
			m.copied += n
		}
	}
	return m
}

// sortedEntries puts named packages first by name and version, then the unnamed ones by ID.
func sortedEntries(entries []store.EntryStatus, names map[string]storedName) []store.EntryStatus {
	sorted := slices.Clone(entries)
	slices.SortStableFunc(sorted, func(a, b store.EntryStatus) int {
		na, okA := nameOf(names, a.ID)
		nb, okB := nameOf(names, b.ID)
		switch {
		case okA != okB:
			if okA {
				return -1
			}
			return 1
		case !okA:
			return strings.Compare(a.ID, b.ID)
		case na.name != nb.name:
			return strings.Compare(na.name, nb.name)
		}
		return -strings.Compare(na.version, nb.version)
	})
	return sorted
}

func statusJSON(dir string, status store.Status, modes modeCounts, names map[string]storedName, entries bool) map[string]any {
	out := map[string]any{
		"store": dir, "packages": status.Packages, "unused_packages": status.Unused, "files": status.Files,
		"disk_bytes": status.DiskBytes, "projects": modes.linked + modes.cloned + modes.copied + modes.older,
		"stale_leases": status.StaleLeases, "linked_projects": modes.linked, "reused_bytes": status.ReusedBytes,
		"cloned_projects": modes.cloned, "copied_projects": modes.copied,
	}
	if entries {
		list := []map[string]any{}
		for _, e := range sortedEntries(status.Entries, names) {
			item := map[string]any{"id": e.ID, "disk_bytes": e.DiskBytes, "projects": e.Projects, "name": nil, "version": nil}
			if name, ok := nameOf(names, e.ID); ok {
				item["name"], item["version"] = name.name, name.version
			}
			list = append(list, item)
		}
		out["entries"] = list
	}
	return out
}

func (r *storeRun) writeJSON(value any) error {
	data, err := json.MarshalIndent(value, "", "    ")
	if err != nil {
		return err
	}
	r.c.IO.WriteRaw(string(data) + "\n")
	return nil
}

// plainProblem is a problem on one plain line: the package's name and version when known, its short ID,
// and what is wrong.
func plainProblem(p store.Problem, names map[string]storedName) string {
	_, _, what := problemText(p, names)
	if p.ID == "" {
		return "key " + p.Host + ": " + what
	}
	label := shortID(p.ID)
	if name, ok := nameOf(names, p.ID); ok {
		label = name.name + " " + name.version + " " + label
	}
	return label + ": " + what
}

// problemText is a verify problem for people, naming the package when a project's lock does.
func problemText(p store.Problem, names map[string]storedName) (who, version, what string) {
	switch {
	case p.ID == "":
		return "key", p.Host, p.Reason
	case p.Path != "":
		what = p.Path + " is " + p.Reason
	default:
		what = p.Reason
	}
	if name, ok := nameOf(names, p.ID); ok {
		return name.name, name.version, what
	}
	return shortID(p.ID), "", what
}

func (r *storeRun) verify() error {
	started := time.Now()
	s, unlock, err := r.readable()
	if err != nil {
		return err
	}
	problems, err := s.Verify()
	status, statusErr := s.Status()
	leases, leasesErr := s.Leases()
	_ = unlock()
	if err := errors.Join(err, statusErr, leasesErr); err != nil {
		return err
	}
	names := r.storeNames(leases)
	if r.json {
		list := []map[string]any{}
		for _, p := range problems {
			kind, name, version, host := "package", any(nil), any(nil), any(nil)
			if p.ID == "" {
				kind, host = "key", p.Host
			} else if n, ok := nameOf(names, p.ID); ok {
				name, version = n.name, n.version
			}
			_, _, what := problemText(p, names)
			list = append(list, map[string]any{"kind": kind, "id": p.ID, "name": name, "version": version, "host": host, "problem": what})
		}
		if err := r.writeJSON(map[string]any{"packages": status.Packages, "files": status.Files, "problems": list}); err != nil {
			return err
		}
	} else if r.view == nil {
		for _, p := range problems {
			r.c.IO.WriteError(ui.Escape(plainProblem(p, names)))
		}
		if len(problems) == 0 {
			r.c.IO.Write(ui.Escape(fmt.Sprintf("%s verified, %d files", ui.Count(status.Packages, "package"), status.Files)))
		} else {
			r.c.IO.WriteError(ui.Escape(ui.Count(len(problems), "problem") + `; run "pico store repair" to remove them`))
		}
	} else if len(problems) == 0 {
		r.view.addSummary("<pico-success>"+checkMark(r.c.IO)+" "+ui.Count(status.Packages, "package")+" verified</pico-success>",
			grouped(status.Files)+" files", ui.FormatElapsed(time.Since(started)))
		r.view.flush()
	} else {
		var rows []reportRow
		for _, p := range problems {
			who, version, what := problemText(p, names)
			rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(who) + "</pico-name>", ui.Escape(version), "<pico-muted>" + ui.Escape(what) + "</pico-muted>"}, wrap: true})
		}
		r.view.section("Problems · "+strconv.Itoa(len(problems)), rows)
		r.view.card(ui.Card{Tone: ui.ToneError, Title: ui.Count(len(problems), "problem") + " in the store", Body: []string{"Verify changed nothing."},
			Try: []string{"<pico-name>pico store repair</pico-name> <pico-muted>removes " + itThem(len(problems)) + "; the next install downloads " + itThem(len(problems)) + " again</pico-muted>"}})
		r.view.flush()
	}
	if len(problems) > 0 {
		return &ExitError{Code: 1}
	}
	return nil
}

func (r *storeRun) repair() error {
	s, err := r.writable()
	if err != nil {
		return err
	}
	leases, err := s.Leases()
	if err != nil {
		return err
	}
	names := r.storeNames(leases)
	problems, err := s.Repair(r.c.Ctx)
	if err != nil {
		return r.readOnly(err)
	}
	if r.view == nil {
		for _, p := range problems {
			r.c.IO.Write(ui.Escape("removed " + plainProblem(p, names)))
		}
		r.c.IO.Write(ui.Escape(strconv.Itoa(len(problems)) + " removed"))
		return nil
	}
	if len(problems) == 0 {
		r.view.addSummary("<pico-success>" + checkMark(r.c.IO) + " Nothing to repair</pico-success>")
		r.view.flush()
		return nil
	}
	var rows []reportRow
	for _, p := range problems {
		who, version, what := problemText(p, names)
		rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(who) + "</pico-name>", ui.Escape(version), "<pico-muted>" + ui.Escape(what) + "</pico-muted>"}, wrap: true})
	}
	r.view.section("Removed", rows)
	r.view.addSummary("<pico-success>"+checkMark(r.c.IO)+" Store repaired</pico-success>", strconv.Itoa(len(problems))+" removed",
		"the next install downloads "+itThem(len(problems))+" again")
	r.view.flush()
	return nil
}

// parseKeep reads --keep: a Go duration, or a whole number of days such as 7d.
func parseKeep(value string) (time.Duration, error) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		if err == nil && n >= 0 {
			return time.Duration(n) * 24 * time.Hour, nil
		}
	}
	d, err := time.ParseDuration(value)
	if err != nil || d < 0 {
		return 0, consoleErrorf("--keep must be a duration such as 7d or 36h, got %q.", value).
			titled("--keep must be a duration", ui.Escape("Use a time such as 7d or 36h, not "+value+"."))
	}
	return d, nil
}

func (r *storeRun) prune() error {
	keep, err := parseKeep(r.c.Input.OptionString("keep"))
	if err != nil {
		return err
	}
	s, err := r.writable()
	if err != nil {
		return err
	}
	report, err := s.Prune(r.c.Ctx, time.Now(), keep)
	if err != nil {
		return r.readOnly(err)
	}
	switch {
	case r.json:
		return r.writeJSON(map[string]any{"pruned_packages": report.Packages, "pruned_files": report.Files,
			"freed_bytes": report.Bytes, "removed_leases": report.Leases, "kept_packages": report.Kept})
	case r.view == nil:
		for _, line := range []string{
			"pruned packages: " + strconv.Itoa(report.Packages), "pruned files: " + strconv.Itoa(report.Files),
			"freed bytes: " + strconv.FormatInt(report.Bytes, 10), "removed leases: " + strconv.Itoa(report.Leases),
			"kept packages: " + strconv.Itoa(report.Kept),
		} {
			r.c.IO.Write(line)
		}
		return nil
	}
	r.view.section("Pruned", []reportRow{
		{cells: []string{"Packages", grouped(report.Packages), "<pico-muted>unused for " + ui.Escape(r.c.Input.OptionString("keep")) + "</pico-muted>"}},
		{cells: []string{"Files", grouped(report.Files), "<pico-muted>" + diskSize(report.Bytes) + " freed</pico-muted>"}},
		{cells: []string{"Leases", grouped(report.Leases), "<pico-muted>projects that no longer exist</pico-muted>"}},
	})
	r.view.addSummary("<pico-success>"+checkMark(r.c.IO)+" "+diskSize(report.Bytes)+" freed</pico-success>", ui.Count(report.Kept, "package")+" kept")
	r.view.flush()
	return nil
}

func (r *storeRun) delete() error {
	if len(r.args) == 0 {
		return consoleErrorf("Name the packages to delete, such as acme/lib:1.0.0.").
			titled("Name the packages to delete", "For example: <pico-name>pico store delete acme/lib:1.0.0</pico-name>")
	}
	s, err := r.writable()
	if err != nil {
		return err
	}
	status, err := s.Status()
	if err != nil {
		return err
	}
	leases, err := s.Leases()
	if err != nil {
		return err
	}
	names := r.storeNames(leases)
	var ids []string
	for _, arg := range r.args {
		matched := matchEntries(arg, status.Entries, names)
		if len(matched) == 0 {
			return r.fail(ui.Failure("<error>The store has no package "+ui.Escape(arg)+".</error>", "The store has no "+ui.Escape(arg),
				"No project's lock file names it, and it is not a package ID. Nothing was deleted.").
				WithTry("<pico-name>pico store status --entries</pico-name> <pico-muted>lists what the store holds</pico-muted>"))
		}
		ids = append(ids, matched...)
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	err = s.Delete(r.c.Ctx, ids, r.c.Input.OptionBool("force"))
	if inUse, ok := errors.AsType[*store.InUseError](err); ok {
		label := shortID(inUse.ID)
		if name, ok := nameOf(names, inUse.ID); ok {
			label = name.name + " " + name.version
		}
		var shown, plain []string
		for _, p := range inUse.Projects {
			shown = append(shown, "<pico-muted>"+ui.Escape(tildePath(r.c.Env, p))+"</pico-muted>")
			plain = append(plain, "  - "+p)
		}
		forced := "pico store delete " + strings.Join(r.args, " ") + " --force"
		composer := ui.Escape(label + " is in use by these projects, nothing was deleted:\n" + strings.Join(plain, "\n") + "\nRun \"" + forced + "\" to delete it anyway.")
		return r.fail(ui.Failure(composer, ui.Escape(label)+" is in use",
			append([]string{"Nothing was deleted. These projects use it, and their vendor/ stays as it is:", ui.Divider}, shown...)...).
			WithTry("<pico-name>" + ui.Escape(forced) + "</pico-name> <pico-muted>deletes it anyway</pico-muted>"))
	}
	if err != nil {
		return r.readOnly(err)
	}
	sizes := map[string]store.EntryStatus{}
	for _, e := range status.Entries {
		sizes[e.ID] = e
	}
	if r.view == nil {
		for _, id := range ids {
			name, _ := nameOf(names, id)
			r.c.IO.Write(ui.Escape(strings.TrimSpace("deleted " + strings.TrimSpace(name.name+" "+name.version) + " " + id)))
		}
		return nil
	}
	var rows []reportRow
	for _, id := range ids {
		e := sizes[id]
		users := "<pico-muted>no project used it</pico-muted>"
		if e.Projects > 0 {
			users = "<pico-muted>was used by " + ui.Count(e.Projects, "project") + "</pico-muted>"
		}
		if name, ok := nameOf(names, id); ok {
			rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(name.name) + "</pico-name>", ui.Escape(name.version), diskSize(e.DiskBytes), users}})
		} else {
			rows = append(rows, reportRow{cells: []string{ui.Escape(shortID(id)), "", diskSize(e.DiskBytes), users}})
		}
	}
	r.view.section("Deleted", rows)
	r.view.addSummary("<pico-success>"+checkMark(r.c.IO)+" "+ui.Count(len(ids), "package")+" deleted</pico-success>",
		"<pico-muted>files no other package uses go with the next prune</pico-muted>")
	r.view.flush()
	return nil
}

// matchEntries finds the entries an argument names: an index ID, vendor/package for every stored version,
// or vendor/package:version.
func matchEntries(arg string, entries []store.EntryStatus, names map[string]storedName) []string {
	var ids []string
	pkg, version, hasVersion := strings.Cut(arg, ":")
	for _, e := range entries {
		if e.ID == arg {
			return []string{e.ID}
		}
		name, ok := nameOf(names, e.ID)
		if ok && strings.EqualFold(name.name, pkg) && (!hasVersion || name.version == version) {
			ids = append(ids, e.ID)
		}
	}
	return ids
}

// projectIDs are the store entries the current directory's project leased at its last install.
func (r *storeRun) projectIDs(s *store.Store) ([]string, error) {
	cwd := getwd(r.c.Env)
	if _, err := os.Stat(filepath.Join(cwd, "composer.json")); err != nil {
		if _, err := os.Stat(filepath.Join(cwd, manifestname.DefaultYAML)); err != nil {
			return nil, r.fail(ui.Failure("<error>There is no project here; pass --all to export every package in the store.</error>",
				"No project here", "Export writes the packages of the project in this directory, and there is none.").
				WithTry("<pico-name>pico store export " + ui.Escape(r.args[0]) + " --all</pico-name> <pico-muted>exports every package</pico-muted>"))
		}
	}
	leases, err := s.Leases()
	if err != nil {
		return nil, err
	}
	here, err := os.Stat(cwd)
	if err != nil {
		return nil, err
	}
	// The lease holds the path the install ran in, which may reach this directory through a symlink.
	for _, lease := range leases {
		if there, err := os.Stat(lease.Project); err == nil && os.SameFile(here, there) {
			return lease.Indexes, nil
		}
	}
	return nil, r.fail(ui.Failure("<error>This project is not installed from the store yet; run pico install first.</error>",
		"This project is not installed yet", "Pico exports the packages a project installed, and this one has none in the store.").
		WithTry("<pico-name>pico install</pico-name> <pico-muted>first</pico-muted>"))
}

func (r *storeRun) export() error {
	if len(r.args) != 1 {
		return consoleErrorf("Name the file to export to, or - for stdout.").
			titled("Name the file to export to", "For example: <pico-name>pico store export store.tar</pico-name>, or <pico-name>-</pico-name> for stdout.")
	}
	s, unlock, err := r.readable()
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	var ids []string
	if r.c.Input.OptionBool("all") {
		status, err := s.Status()
		if err != nil {
			return err
		}
		for _, e := range status.Entries {
			ids = append(ids, e.ID)
		}
	} else if ids, err = r.projectIDs(s); err != nil {
		return err
	}
	target := r.args[0]
	if target != "-" {
		report, err := exportToFile(s, ids, target)
		if err != nil {
			return err
		}
		return r.exported(report, target)
	}
	report, err := s.Export(r.c.IO.Out, ids)
	if err != nil {
		return err
	}
	return r.exported(report, target)
}

// exportToFile writes the export beside target and renames it into place, so a failed export leaves an
// existing file as it was. A link is followed to the file it names. The export is written into target
// itself when a rename cannot replace it: target is not a regular file, such as /dev/null or a pipe, a
// link names a file that does not exist yet, or its folder takes no new files.
func exportToFile(s *store.Store, ids []string, target string) (store.ExportReport, error) {
	if resolved, err := filepath.EvalSymlinks(target); err == nil {
		target = resolved
	}
	existing, statErr := os.Stat(target)
	if statErr == nil && !existing.Mode().IsRegular() {
		return exportInPlace(s, ids, target, false)
	}
	if statErr == nil {
		// A file the user may not write stays refused, as writing into it refused it.
		probe, err := os.OpenFile(target, os.O_WRONLY, 0) // #nosec G304 -- the file the user named.
		if err != nil {
			return store.ExportReport{}, err
		}
		_ = probe.Close()
	} else if link, err := os.Lstat(target); err == nil && link.Mode()&fs.ModeSymlink != 0 {
		return exportInPlace(s, ids, target, true)
	}
	// The export gets the mode a new file gets, not CreateTemp's 0600.
	var f *os.File
	var err error
	for i := 0; ; i++ {
		name := filepath.Join(filepath.Dir(target), ".pico-export-"+strconv.Itoa(os.Getpid())+"-"+strconv.Itoa(i))
		f, err = os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666) // #nosec G302 G304 -- the user's umask applies.
		if !errors.Is(err, fs.ErrExist) {
			break
		}
	}
	if errors.Is(err, fs.ErrPermission) {
		return exportInPlace(s, ids, target, statErr != nil)
	}
	if err != nil {
		return store.ExportReport{}, onTarget(err, target)
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if statErr == nil {
		// Replacing a file keeps its permissions, as writing into it did.
		if err := f.Chmod(existing.Mode().Perm()); err != nil {
			_ = f.Close()
			return store.ExportReport{}, onTarget(err, target)
		}
	}
	report, err := s.Export(f, ids)
	if closeErr := f.Close(); err == nil {
		err = onTarget(closeErr, target)
	}
	if err != nil {
		return store.ExportReport{}, err
	}
	return report, onTarget(os.Rename(f.Name(), target), target)
}

// exportInPlace writes the export into target, removing it after a failure when the export created it.
func exportInPlace(s *store.Store, ids []string, target string, created bool) (store.ExportReport, error) {
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o666) // #nosec G302 G304 -- the file the user named; the umask applies.
	if err != nil {
		return store.ExportReport{}, err
	}
	report, err := s.Export(f, ids)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil && created {
		_ = os.Remove(target)
	}
	return report, err
}

// onTarget names target in an error about the export's temporary file, which the user never named.
func onTarget(err error, target string) error {
	var pathErr *fs.PathError
	var linkErr *os.LinkError
	switch {
	case errors.As(err, &pathErr):
		return &fs.PathError{Op: pathErr.Op, Path: target, Err: pathErr.Err}
	case errors.As(err, &linkErr):
		return &fs.PathError{Op: "rename", Path: target, Err: linkErr.Err}
	}
	return err
}

func (r *storeRun) exported(report store.ExportReport, target string) error {
	if r.view == nil {
		line := ui.Escape(fmt.Sprintf("exported %s, %d files, %d bytes to %s", ui.Count(report.Packages, "package"), report.Files, report.Bytes, target))
		if target == "-" {
			r.c.IO.WriteError(line)
		} else {
			r.c.IO.Write(line)
		}
		return nil
	}
	r.view.addSummary("<pico-success>"+checkMark(r.c.IO)+" "+ui.Count(report.Packages, "package")+" exported</pico-success>",
		grouped(report.Files)+" files", diskSize(report.Bytes), "<pico-muted>no leases, lock files or credentials</pico-muted>")
	r.view.flush()
	return nil
}

func (r *storeRun) importExport() error {
	if len(r.args) != 1 {
		return consoleErrorf("Name the export to import, or - for stdin.").
			titled("Name the export to import", "For example: <pico-name>pico store import store.tar</pico-name>, or <pico-name>-</pico-name> for stdin.")
	}
	source := r.args[0]
	in := r.c.IO.In
	if source != "-" {
		f, err := os.Open(source) // #nosec G304 -- the file the user named.
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		in = f
	}
	s, err := r.writable()
	if err != nil {
		return err
	}
	unlock, err := s.Shared(r.c.Ctx)
	if err != nil {
		return err
	}
	report, err := s.ImportExport(in)
	_ = unlock()
	if credential, ok := errors.AsType[*store.CredentialError](err); ok {
		return r.fail(ui.Failure(ui.Escape(source+" holds a credential in the key for "+credential.URL+", import stopped and no key was recorded"),
			ui.Escape(source)+" holds a credential",
			"The key for <pico-name>"+ui.Escape(credential.URL)+"</pico-name> carries "+ui.Escape(credential.Kind)+
				". Pico stopped and recorded no key from the export. Files and packages it already checked stay until the next prune.").
			WithTry("<pico-name>pico store export</pico-name> <pico-muted>again with this Pico, which leaves credentials out</pico-muted>"))
	}
	if err != nil {
		if isReadOnly(err) {
			return r.readOnly(err)
		}
		return r.fail(ui.Failure(ui.Escape(source+" was not imported: "+err.Error()), ui.Escape(source)+" was not imported",
			ui.Escape(err.Error()+". No key from the export was recorded.")))
	}
	if r.view == nil {
		r.c.IO.Write(ui.Escape(fmt.Sprintf("imported %s: %d new, %d already stored", ui.Count(report.Packages, "package"), report.New, report.Packages-report.New)))
		return nil
	}
	r.view.addSummary("<pico-success>"+checkMark(r.c.IO)+" "+ui.Count(report.Packages, "package")+" imported</pico-success>",
		strconv.Itoa(report.New)+" new", strconv.Itoa(report.Packages-report.New)+" already stored", "every file checked against its hash")
	r.view.flush()
	return nil
}

// diskSize is a byte count in decimal units, as disk tools show it.
func diskSize(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value, unit := float64(n), 0
	for value >= 1000 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	switch {
	case unit == 0:
		return strconv.FormatInt(n, 10) + " B"
	case value >= 100:
		return fmt.Sprintf("%.0f %s", value, units[unit])
	case value >= 10:
		return fmt.Sprintf("%.1f %s", value, units[unit])
	}
	return fmt.Sprintf("%.2f %s", value, units[unit])
}

// grouped writes n with commas between thousands.
func grouped(n int) string {
	digits := strconv.Itoa(n)
	var b strings.Builder
	for i, d := range digits {
		if i > 0 && (len(digits)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(d)
	}
	return b.String()
}
