package cli

import (
	"errors"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/globalconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// syncGlobalConfig writes the global config.json and auth.json from config.yaml and auth.yaml before a
// command, for the ones the home has, and says on a color terminal what it merged back from the JSON
// files. After the command, quiet carries the command's own changes, such as pico config --global, into
// the YAML files.
func (a *App) syncGlobalConfig(out *ui.IO, env *Env, quiet bool) {
	home, err := a.factory(out, env).HomeDir()
	if err != nil || !fsutil.Exists(filepath.Join(home, globalconfig.FileName)) && !fsutil.Exists(filepath.Join(home, globalconfig.AuthFileName)) {
		return // The command reports a home it cannot find.
	}
	// The command reports the config's own problems, so this read prints nothing.
	quietIO := &ui.IO{Out: io.Discard, Err: io.Discard, Verbosity: ui.Quiet}
	config, err := a.factory(quietIO, env).CreateConfig(getwd(env))
	if err != nil {
		return // The command reports a config it cannot read.
	}
	merged, err := globalconfig.Sync(home, recordDir(config))
	switch {
	case err != nil:
		// A broken config.yaml must not stop every command, the ones that fix it included.
		if !quiet {
			out.Notify(ui.Normal, syncWarning(globalconfig.FileName, err))
		}
	case len(merged) > 0 && !quiet && out.DrawsCards():
		out.Notify(ui.Normal, ui.Note("", "Merged config.json into config.yaml",
			ui.Escape("config.json changed outside Pico (composer config -g, or an edit): "+joinAnd(merged)+
				". config.yaml now has the same values, with its comments kept.")))
	}
	hosts, err := globalconfig.SyncAuth(home, recordDir(config))
	switch {
	case err != nil:
		// The error names a line and a field, never a credential.
		if !quiet {
			out.Notify(ui.Normal, syncWarning(globalconfig.AuthFileName, err))
		}
	case len(hosts) > 0 && !quiet && out.DrawsCards():
		out.Notify(ui.Normal, ui.Note("", "Merged auth.json into auth.yaml",
			ui.Escape("auth.json changed outside Pico (composer config -g, or a token Composer saved): the credentials for "+joinAnd(hosts)+
				". auth.yaml now has the same credentials, with its comments kept.")))
	}
}

// syncWarning reports a YAML file Pico could not write its JSON file from: the YAML file is broken, or
// the JSON file changed outside Pico into something the YAML file cannot hold.
func syncWarning(yamlName string, err error) ui.Notice {
	jsonName := strings.TrimSuffix(yamlName, ".yaml") + ".json"
	title, step := yamlName+" has an error", "Pico keeps using "+jsonName+" until "+yamlName+" is fixed."
	if jsonErr := (*globalconfig.JSONError)(nil); errors.As(err, &jsonErr) {
		title = jsonName + " holds what " + yamlName + " cannot"
		step = "Fix or remove it in " + jsonName + ". Until then Pico uses " + jsonName + " as is and leaves " + yamlName + " alone."
	}
	return ui.Warning("<warning>"+ui.Escape(err.Error())+"</warning>", title, ui.Escape(err.Error()), step)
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

// convert is pico config --global --convert: it writes the global config.yaml from config.json and
// auth.yaml from auth.json, each when it is missing.
func (cmd *configCommand) convert() error {
	c := cmd.c
	c.IO.Wording = PicoWording
	if !cmd.global() {
		return ui.Failure("--convert needs --global", "--convert needs --global",
			"Only the global config.json and auth.json have a YAML form. A project's settings go in pico.yaml.").WithTry("pico config --global --convert").Err()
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
	created, err := globalconfig.Convert(home, recordDir(config))
	if errors.Is(err, globalconfig.ErrNothingToConvert) {
		return cmd.nothingToConvert(home)
	}
	skipped := (*globalconfig.JSONError)(nil)
	if errors.As(err, &skipped) {
		err = nil
	}
	if err != nil {
		return err
	}
	if len(created) == 0 {
		return convertWarning(skipped, ui.ToneError).Err()
	}
	var names, from []string
	for _, file := range created {
		source := strings.TrimSuffix(file.Name, ".yaml") + ".json"
		names, from = append(names, file.Name), append(from, source)
		if view == nil {
			c.IO.WriteError("<info>Created " + home + "/" + file.Name + " from " + source + ".</info>")
			continue
		}
		lines := highlightedYAML(string(file.Data))
		if file.Name == globalconfig.AuthFileName {
			lines = highlightedYAML(maskedAuthYAML(file.Data))
		}
		view.textSection(file.Name, lines)
	}
	if view == nil {
		if skipped != nil {
			ui.Report(c.IO, ui.Normal, convertWarning(skipped, ui.ToneWarning))
		}
		return nil
	}
	body := "From now on Pico writes " + joinAnd(from) + " from " + joinAnd(names) + " before each command. Changes Composer makes to " +
		joinAnd(from) + " are merged back, with your comments kept."
	if slices.Contains(names, globalconfig.AuthFileName) {
		body += " Only you can read auth.yaml (mode 0600)."
	}
	view.card(ui.Card{Tone: ui.ToneSuccess, Title: "Created " + joinAnd(names), Body: []string{ui.Escape(body)}, Try: []string{"pico config --global --list"}})
	if skipped != nil {
		view.card(convertWarning(skipped, ui.ToneWarning).Card)
	}
	view.flush()
	return nil
}

// convertWarning reports a JSON file --convert left as the source because its YAML file cannot hold it:
// as a warning beside the file it created, or as the error when it created none.
func convertWarning(skipped *globalconfig.JSONError, tone ui.Tone) ui.Notice {
	yamlName := strings.TrimSuffix(skipped.File, ".json") + ".yaml"
	text := ui.Escape(skipped.Error())
	step := skipped.File + " holds what " + yamlName + " cannot, so Pico keeps using " + skipped.File + ". Fix it, then convert again."
	notice := ui.Warning("<warning>"+text+"</warning>", "Kept "+skipped.File+" as it is", text, step)
	if tone == ui.ToneError {
		notice = ui.Failure(skipped.Error(), "Cannot convert "+skipped.File, text, step)
	}
	return notice.WithTry("pico config --global --convert")
}

// nothingToConvert reports a home whose YAML files exist already, or that has no auth.json for auth.yaml.
func (cmd *configCommand) nothingToConvert(home string) error {
	composer := home + "/" + globalconfig.FileName + " already exists, and there is no auth.json to convert."
	body := "config.yaml already exists, and there is no auth.json to convert. Pico writes config.json from config.yaml."
	if fsutil.Exists(filepath.Join(home, globalconfig.AuthFileName)) {
		composer = home + "/" + globalconfig.FileName + " and " + home + "/" + globalconfig.AuthFileName + " already exist."
		body = "config.yaml and auth.yaml already exist. Pico writes config.json and auth.json from them."
	}
	ui.Report(cmd.c.IO, ui.Normal, ui.Failure("<error>"+ui.Escape(composer)+"</error>", "Nothing to convert", ui.Escape(body)).
		WithTry("pico config --global --list"))
	return &ExitError{Code: 1}
}

// maskedAuthYAML is auth.yaml written again with every credential masked: hosts, header names and public
// fields such as usernames stay, so the preview never shows a secret.
func maskedAuthYAML(yaml []byte) string {
	auth, err := authfile.ReadAs(globalconfig.AuthFileName, yaml)
	if err != nil {
		return "" // Convert wrote this file, so it reads.
	}
	masked := phpjson.NewArray()
	for _, setting := range auth.Keys() {
		value, _ := auth.Get(setting)
		hosts, _ := value.(*phpjson.Array)
		out := phpjson.NewArray()
		for _, host := range hosts.Keys() {
			credential, _ := hosts.Get(host)
			out.Set(host, maskedCredential(credential))
		}
		masked.Set(setting, out)
	}
	data, _ := authfile.WriteAs(masked, authfile.GlobalHeader)
	return string(data)
}

// maskedCredential is one host's credential with what describeCredential masks masked, and the
// access token expiration, a number, kept.
func maskedCredential(value any) any {
	const mask = "••••••"
	fields, ok := value.(*phpjson.Array)
	if !ok {
		return mask
	}
	out := phpjson.NewArray()
	for _, key := range fields.Keys() {
		field, _ := fields.Get(key)
		_, text := field.(string)
		switch {
		case key.IsInt():
			name, _, _ := strings.Cut(phpjson.ToString(field), ":")
			out.Append(name + ": " + mask)
		case !text || slices.Contains(publicAuthFields, key.String()):
			out.Set(key, field)
		default:
			out.Set(key, mask)
		}
	}
	return out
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
