package cli

import (
	"errors"
	"io"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/globalconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// syncGlobalConfig writes the global config.json from config.yaml before a command, when the home has a
// config.yaml, and says on a color terminal which settings it merged back from config.json. After the
// command, quiet carries the command's own changes, such as pico config --global, into config.yaml.
func (a *App) syncGlobalConfig(out *ui.IO, env *Env, quiet bool) {
	home, err := a.factory(out, env).HomeDir()
	if err != nil || !fsutil.Exists(filepath.Join(home, globalconfig.FileName)) {
		return // The command reports a home it cannot find.
	}
	// The command reports the config's own problems, so this read prints nothing.
	quietIO := &ui.IO{Out: io.Discard, Err: io.Discard, Verbosity: ui.Quiet}
	config, err := a.factory(quietIO, env).CreateConfig(getwd(env))
	if err != nil {
		return // The command reports a config it cannot read.
	}
	merged, err := globalconfig.Sync(home, recordDir(config))
	if err != nil {
		// A broken config.yaml must not stop every command, the ones that fix it included.
		if !quiet {
			out.Notify(ui.Normal, ui.Warning("<warning>"+ui.Escape(err.Error())+"</warning>",
				"config.yaml has an error", ui.Escape(err.Error()), "Pico keeps using config.json until config.yaml is fixed."))
		}
		return
	}
	if len(merged) > 0 && !quiet && out.DrawsCards() {
		out.Notify(ui.Normal, ui.Note("", "Merged config.json into config.yaml",
			ui.Escape("config.json changed outside Pico (composer config -g, or an edit): "+joinAnd(merged)+
				". config.yaml now has the same values, with its comments kept.")))
	}
}

// recordDir is where Pico keeps the hash of the config.json it writes from config.yaml: Pico's folder in
// data-dir, which follows the data-dir setting, COMPOSER_DATA_DIR and its defaults. The store stays apart.
func recordDir(config *composerconfig.Config) string {
	dir, err := config.Get("data-dir", 0)
	if err != nil || phpjson.ToString(dir) == "" {
		return ""
	}
	return filepath.Join(phpjson.ToString(dir), "pico")
}

// joinAnd joins words as a sentence does: "a, b and c".
func joinAnd(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

// convert is pico config --global --convert: it writes the global config.yaml from config.json.
func (cmd *configCommand) convert() error {
	c := cmd.c
	c.IO.Wording = PicoWording
	if !cmd.global() {
		return ui.Failure("--convert needs --global", "--convert needs --global",
			"Only the global config.json has a config.yaml form. A project's settings go in pico.yaml.").WithTry("pico config --global --convert").Err()
	}
	config, err := c.App.factory(c.IO, c.Env).CreateConfig(getwd(c.Env))
	if err != nil {
		return err
	}
	cmd.config = config
	home := cmd.home()
	var view *reportView
	if drawsReports(c.IO) {
		view = startReport(c, "config", "--global --convert · "+shortPath(c, home))
	}
	yaml, err := globalconfig.Convert(home, recordDir(config))
	if errors.Is(err, globalconfig.ErrExists) {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>"+home+"/"+globalconfig.FileName+" already exists.</error>",
			globalconfig.FileName+" already exists", "Pico already writes config.json from it. Edit it, or change a setting with pico config --global.").
			WithTry("pico config --global --list"))
		return &ExitError{Code: 1}
	}
	if err != nil {
		return err
	}
	if view == nil {
		c.IO.WriteError("<info>Created " + home + "/" + globalconfig.FileName + " from config.json.</info>")
		return nil
	}
	view.textSection(globalconfig.FileName, highlightedYAML(string(yaml)))
	view.card(ui.Card{Tone: ui.ToneSuccess, Title: "Created " + globalconfig.FileName, Body: []string{
		"From now on Pico writes config.json from config.yaml before each command. Changes Composer makes to config.json are merged back into config.yaml.",
	}, Try: []string{"pico config --global --list"}})
	view.flush()
	return nil
}

// highlightedYAML mutes the comment lines of a YAML file shown in a panel.
func highlightedYAML(yaml string) []string {
	var lines []string
	for line := range strings.Lines(yaml) {
		line = ui.Escape(strings.TrimSuffix(line, "\n"))
		if strings.HasPrefix(line, "#") {
			line = "<pico-muted>" + line + "</pico-muted>"
		}
		lines = append(lines, line)
	}
	return lines
}
