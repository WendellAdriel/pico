package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/binary"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// execBinary is a binary exec can run: one from bin-dir, or one of the root package's bin entries.
type execBinary struct {
	name  string
	local bool
}

// runExec is ExecCommand: pick a binary when none is named, list them, or run one through the script
// dispatcher with bin-dir on PATH, in the directory Pico started in.
func runExec(c *Context) error {
	c.IO.Wording = PicoWording
	p, err := c.scriptProject()
	if err != nil {
		return err
	}
	binDir, err := p.Config.Get("bin-dir", 0)
	if err != nil {
		return err
	}
	bins := execBinaries(phpjson.ToString(binDir), p)
	name, _ := c.Input.Argument("binary").(string)
	list := c.Input.OptionBool("list")
	if c.IO.Interactive && c.Input.Argument("binary") == nil && !list && len(bins) > 0 {
		if name, err = c.selectBinary(bins, phpjson.ToString(binDir)); err != nil || name == "" {
			return err
		}
	}
	if list || name == "" {
		return c.listBinaries(bins, phpjson.ToString(binDir))
	}
	d, err := p.Scripts()
	if err != nil {
		return err
	}
	// Under global, the binary runs where the user ran Pico, not in the global home.
	if initial := c.App.initialDir; initial != "" && initial != getwd(c.Env) {
		if err := c.Env.Chdir(initial); err != nil {
			return fmt.Errorf(`Could not switch back to working directory "%s"`, initial)
		}
		d.Dir = initial
	}
	return scriptResult(d.Exec(name, inputList(c.Input.Argument("args"))))
}

// execBinaries is getBinaries: bin-dir's files in order, skipping .bat copies, then the root package's bins.
func execBinaries(binDir string, p *project.Project) []execBinary {
	found, _ := filepath.Glob(filepath.Join(globEscape(binDir), "*"))
	slices.Sort(found)
	var bins []execBinary
	previous := ""
	add := func(path string, local bool) {
		if previous != "" && path == previous+".bat" {
			return
		}
		previous = path
		bins = append(bins, execBinary{name: filepath.Base(path), local: local})
	}
	for _, path := range found {
		add(path, false)
	}
	for _, path := range binary.Binaries(p.Root) {
		add(path, true)
	}
	return bins
}

// selectBinary is ExecCommand::interact: Composer's numbered select, or Pico's picker on a color terminal.
func (c *Context) selectBinary(bins []execBinary, binDir string) (string, error) {
	if c.IO.PicksLive() {
		items := make([]ui.PickItem, len(bins))
		for i, bin := range bins {
			items[i] = ui.PickItem{Name: bin.name, Note: binaryOrigin(c, bin, binDir)}
		}
		c.IO.WriteHeader(ui.Header("pico", "exec", ui.ManifestName()))
		picked, err := c.IO.PickFrom(c.Ctx, ui.Question{Title: "Binary to run", Body: "Type to filter. ↑↓ pick, enter runs it."},
			items, "run", [2]string{"binary", "binaries"})
		return picked, err
	}
	lead := []string{"Binary to run: "}
	width := len(fmt.Sprint(len(bins) - 1))
	for i, bin := range bins {
		lead = append(lead, fmt.Sprintf("  [<info>%-*d</info>] %s", width, i, bin.name))
	}
	answer, err := c.IO.Choose(c.Ctx, ui.Question{Lead: strings.Join(lead, "\n"), Composer: " > "}, "")
	if err != nil {
		return "", err
	}
	answer = strings.TrimSpace(answer)
	for i, bin := range bins {
		if answer == bin.name || answer == fmt.Sprint(i) {
			return bin.name, nil
		}
	}
	return "", consoleErrorf(`Invalid binary name "%s"`, answer).titled("No binary named "+ui.Escape(answer), "Type one of the numbers in brackets.")
}

// listBinaries prints the binaries, as ExecCommand does without one to run.
func (c *Context) listBinaries(bins []execBinary, binDir string) error {
	if len(bins) == 0 {
		if drawsReports(c.IO) {
			c.IO.WriteHeader(ui.Header("pico", "exec", ui.ManifestName()))
		}
		return ui.Failure("No binaries found in composer.json or in bin-dir ("+binDir+")", "No binaries to run",
			ui.Escape(ui.ManifestName())+" lists no bin entries and "+ui.Escape(shortPath(c, binDir))+" is empty.").
			WithTry("pico require --dev <package>").Err()
	}
	if !drawsReports(c.IO) {
		c.IO.Write("<comment>Available binaries:</comment>")
		for _, bin := range bins {
			name := bin.name
			if bin.local {
				name += " (local)"
			}
			c.IO.Write("<info>- " + name + "</info>")
		}
		return nil
	}
	rows := make([]reportRow, len(bins))
	local := 0
	for i, bin := range bins {
		if bin.local {
			local++
		}
		rows[i] = reportRow{cells: []string{"<pico-name>" + ui.Escape(bin.name) + "</pico-name>", badge("pico-muted", binaryOrigin(c, bin, binDir))}}
	}
	view := startReport(c, "exec", ui.ManifestName()+" · --list")
	view.section("Binaries", rows)
	view.addSummary(binaryCount(len(bins)), badge("pico-muted", fmt.Sprintf("%s, %d from %s", ui.Count(local, "project bin"), len(bins)-local, shortPath(c, binDir))))
	view.card(ui.Card{Tone: ui.ToneNote, Title: "Run a binary", Try: []string{"pico exec " + ui.Escape(bins[0].name+" -- <args>")}})
	view.flush()
	return nil
}

// binaryOrigin says where a binary comes from: the root package's bins, or the bin-dir.
func binaryOrigin(c *Context, bin execBinary, binDir string) string {
	if bin.local {
		return "project bin"
	}
	return shortPath(c, binDir)
}

func binaryCount(n int) string {
	if n == 1 {
		return "1 binary"
	}
	return fmt.Sprintf("%d binaries", n)
}
