package cli

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/globalconfig"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// configCommand runs pico config, following Composer's ConfigCommand and BaseConfigCommand.
type configCommand struct {
	c            *Context
	config       *composerconfig.Config
	configFile   *jsonfile.File
	configSource *jsonfile.ConfigSource
	authFile     *jsonfile.File
	authSource   authSource
	authYAML     bool
}

// authSource is where pico config writes credentials: auth.json, or pico.auth.yaml in a YAML project.
type authSource interface {
	AddConfigSetting(name string, value any) error
	RemoveConfigSetting(name string) error
}

func runConfig(c *Context) error {
	cmd := &configCommand{c: c}
	if _, err := c.tryProject(); err != nil {
		return err
	}
	if c.Input.OptionBool("convert") {
		return cmd.convert()
	}
	if err := cmd.initialize(); err != nil {
		return err
	}
	return cmd.execute()
}

func (cmd *configCommand) global() bool {
	return cmd.c.Input.OptionBool("global")
}

func (cmd *configCommand) home() string {
	home, _ := cmd.config.Get("home", 0)
	return phpjson.ToString(home)
}

// shownFile is the file a header names: pico.yaml in a pico.yaml project, the global file from home.
func (cmd *configCommand) shownFile() string {
	if cmd.global() {
		return shortPath(cmd.c, cmd.configFile.Path)
	}
	return strings.TrimPrefix(shownManifest(cmd.c.Env, cmd.configFile.Path), "./")
}

// initializeConfigFile is BaseConfigCommand::initialize: the composer.json or config.json to change.
func (cmd *configCommand) initializeConfigFile() error {
	in, env := cmd.c.Input, cmd.c.Env
	file, hasFile := in.Option("file").(string)
	if cmd.global() && hasFile {
		return ui.Failure("--file and --global can not be combined", "--file and --global conflict", "Pass one of them.").Err()
	}
	cwd := getwd(env)
	config, err := cmd.c.App.factory(cmd.c.IO, env).CreateConfig(cwd)
	if err != nil {
		return err
	}
	cmd.config = config
	if cmd.global() {
		config.SetBaseDir(cmd.home())
	}
	configPath, err := cmd.composerConfigFile(file, hasFile)
	if err != nil {
		return err
	}
	if (configPath == "composer.json" || configPath == "./composer.json") && !fsutil.Exists(configPath) && sameRealpath(cwd, cmd.home()) {
		if err := os.WriteFile(configPath, []byte("{\n}\n"), 0o666); err != nil { // #nosec G306 -- Composer's mode; the umask applies.
			return err
		}
	}
	cmd.configFile = jsonfile.New(configPath)
	cmd.configSource = jsonfile.NewConfigSource(cmd.configFile, false)
	if cmd.global() && !cmd.configFile.Exists() {
		settings := phpjson.NewArray()
		settings.SetString("config", phpjson.NewObject())
		if err := createPrivateFile(cmd.configFile, settings); err != nil {
			return err
		}
	}
	if !cmd.configFile.Exists() {
		return ui.Failure(fmt.Sprintf(`File "%s" cannot be found in the current directory`, configPath), ui.Escape(strings.TrimPrefix(configPath, "./")+" not found"), "Pico looked in the current folder.").Err()
	}
	return nil
}

// initialize is ConfigCommand::initialize: the config file, then auth.json, pico.auth.yaml or the global auth.yaml.
func (cmd *configCommand) initialize() error {
	if err := cmd.initializeConfigFile(); err != nil {
		return err
	}
	configPath := cmd.configFile.Path
	authPath := cmd.home() + "/auth.json"
	if yamlPath := filepath.Join(cmd.home(), globalconfig.AuthFileName); cmd.global() && fsutil.Exists(yamlPath) {
		// Pico writes auth.json from auth.yaml once the command ends.
		cmd.authFile, cmd.authSource, cmd.authYAML = jsonfile.New(yamlPath), authfile.Source{Path: yamlPath, Global: true}, true
		return nil
	}
	if !cmd.global() {
		authPath = filepath.Dir(configPath) + "/auth.json"
		if yamlPath := filepath.Join(filepath.Dir(configPath), authfile.FileName); usesPicoAuth(yamlPath, authPath) {
			cmd.authFile, cmd.authSource, cmd.authYAML = jsonfile.New(yamlPath), authfile.Source{Path: yamlPath}, true
			return nil
		}
	}
	cmd.authFile = jsonfile.New(authPath)
	cmd.authSource = jsonfile.NewConfigSource(cmd.authFile, true)
	if cmd.global() && !cmd.authFile.Exists() {
		auth := phpjson.NewArray()
		for _, key := range []string{"bitbucket-oauth", "github-oauth", "gitlab-oauth", "gitlab-token", "http-basic", "bearer", "forgejo-token"} {
			auth.SetString(key, phpjson.NewObject())
		}
		if err := createPrivateFile(cmd.authFile, auth); err != nil {
			return err
		}
	}
	return nil
}

// usesPicoAuth reports whether the project keeps its credentials in pico.auth.yaml: the file exists, or
// the project's manifest is pico.yaml and it has no auth.json.
func usesPicoAuth(yamlPath, authPath string) bool {
	if fsutil.Exists(yamlPath) {
		return true
	}
	return fsutil.Exists(filepath.Join(filepath.Dir(yamlPath), manifest.FileName)) && !fsutil.Exists(authPath)
}

// composerConfigFile is the file the command edits: the global config.json, --file, or the project's.
func (cmd *configCommand) composerConfigFile(file string, hasFile bool) (string, error) {
	if cmd.global() {
		return cmd.home() + "/config.json", nil
	}
	if hasFile {
		return file, nil
	}
	return composerconfig.ComposerFile(composerconfig.Env(cmd.c.Env.Getenv))
}

// createPrivateFile writes a new global config or auth file readable only by its owner, as Composer's
// touch, write and chmod 0600 do.
func createPrivateFile(file *jsonfile.File, data any) error {
	handle, err := os.OpenFile(file.Path, os.O_CREATE|os.O_WRONLY, 0o600) // #nosec G304 -- the user's own config path.
	if err != nil {
		return fmt.Errorf("could not create %s: %w", file.Path, err)
	}
	_ = handle.Close()
	if err := file.Write(data); err != nil {
		return err
	}
	return os.Chmod(file.Path, 0o600)
}

// sameRealpath compares fsutil.Realpath($a) === fsutil.Realpath($b), where a missing path is false.
func sameRealpath(a, b string) bool {
	ra, aok := fsutil.Realpath(a)
	rb, bok := fsutil.Realpath(b)
	return aok == bok && ra == rb
}

// readAuth reads the project's credentials, empty when the file does not exist.
func (cmd *configCommand) readAuth() (any, error) {
	if !cmd.authFile.Exists() {
		return phpjson.NewArray(), nil
	}
	if !cmd.authYAML {
		return cmd.authFile.Read()
	}
	data, err := os.ReadFile(cmd.authFile.Path)
	if err != nil {
		return nil, err
	}
	auth, err := authfile.ReadAs(filepath.Base(cmd.authFile.Path), data)
	if err != nil {
		return nil, err
	}
	return phpjson.Decode([]byte(phpjson.MustEncode(auth, 0)), true)
}

func (cmd *configCommand) write(text string) {
	cmd.c.IO.WriteAt(ui.Quiet, text)
}

func (cmd *configCommand) execute() error {
	in := cmd.c.Input
	if in.OptionBool("editor") {
		return cmd.openEditor()
	}
	if !cmd.global() {
		data, err := cmd.configFile.Read()
		if err != nil {
			return err
		}
		if err := cmd.config.Merge(data, cmd.configFile.Path); err != nil {
			return err
		}
		auth, err := cmd.readAuth()
		if err != nil {
			return err
		}
		if err := cmd.config.Merge(phpjson.Pair("config", auth), cmd.authFile.Path); err != nil {
			return err
		}
	}
	if _, err := composerconfig.LoadAuthentications(cmd.config, cmd.c.IO); err != nil {
		return err
	}
	if in.OptionBool("list") {
		all, err := cmd.config.All(0)
		if err != nil {
			return err
		}
		var entries []configEntry
		if err := cmd.collectConfiguration(all, cmd.config.Raw(), "", true, &entries); err != nil {
			return err
		}
		if cmd.c.IO.OutDecorated {
			cmd.listPanels(entries, all)
			return nil
		}
		return cmd.listLines(entries, in.OptionBool("source"))
	}
	key, ok := in.Argument("setting-key").(string)
	if !ok {
		return nil
	}
	values, _ := in.Argument("setting-value").([]string)
	unset := in.OptionBool("unset")
	if len(values) > 0 && unset {
		return ui.Failure("You can not combine a setting value with --unset", "A value and --unset conflict", "Pass a value to set it, or --unset to remove it.").Err()
	}
	if len(values) == 0 && !unset {
		return cmd.show(key)
	}
	if err := cmd.set(key, values); err != nil {
		return err
	}
	if setting, _, nested := strings.Cut(key, "."); cmd.global() && cmd.authYAML && nested && slices.Contains(authSettings, setting) {
		// Write auth.json now rather than after the command, so a failure is reported, not confirmed.
		if _, err := globalconfig.SyncAuth(cmd.home(), recordDir(cmd.config)); err != nil {
			// The warning before the command named the problem already.
			return ui.Failure(err.Error(), "Changed auth.yaml, but not auth.json",
				"auth.json keeps its credentials as they were until the problem above is fixed.").Err()
		}
	}
	cmd.confirm(key, values, unset)
	return nil
}

// openEditor opens the config or auth file in $EDITOR or the first editor found, as Composer does.
func (cmd *configCommand) openEditor() error {
	editor, ok := cmd.c.Env.Getenv("EDITOR")
	switch {
	case ok && editor != "":
		editor = escapeShellArg(editor)
	default:
		editor = ""
		for _, candidate := range []string{"editor", "vim", "vi", "nano", "pico", "ed"} {
			if _, err := exec.LookPath(candidate); err == nil {
				editor = candidate
				break
			}
		}
	}
	file := cmd.configFile.Path
	if cmd.c.Input.OptionBool("auth") {
		file = cmd.authFile.Path
	}
	line := editor + " " + escapeShellArg(file)
	shell := editorCommand(cmd.c.Ctx, line)
	shell.Stdin, shell.Stdout, shell.Stderr = cmd.c.Env.Stdin, cmd.c.Env.Stdout, cmd.c.Env.Stderr
	_ = shell.Run()
	return nil
}

// escapeShellArg is PHP's escapeshellarg.
func escapeShellArg(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

var (
	repositoryKey = lazyregexp.New(`^repos?(?:itories)?(?:\.(.+))?`)
	nonAlnum      = lazyregexp.New(`(?i)[^a-z0-9]`)
	dashes        = lazyregexp.New(`-+`)
)

// configurableProperties are the composer.json properties pico config reads and writes.
var configurableProperties = []string{"name", "type", "description", "homepage", "version", "minimum-stability", "prefer-stable", "keywords", "license", "repositories", "suggest", "extra"}

func propertyDefault(key string) (any, bool) {
	switch key {
	case "type":
		return "library", true
	case "description", "homepage":
		return "", true
	case "minimum-stability":
		return "stable", true
	case "prefer-stable":
		return false, true
	case "keywords", "license", "suggest", "extra":
		return phpjson.NewArray(), true
	}
	return nil, false
}

// show prints one setting, as ConfigCommand does when it gets a key without a value.
func (cmd *configCommand) show(key string) error {
	rawData, err := cmd.configFile.Read()
	if err != nil {
		return err
	}
	raw, _ := rawData.(*phpjson.Array)
	data, err := cmd.config.All(0)
	if err != nil {
		return err
	}
	source, err := cmd.config.SourceOf(key)
	if err != nil {
		return err
	}
	var value any
	switch {
	case repositoryKey.MatchString(key):
		m := repositoryKey.FindStringSubmatchIndex(key)
		repositories, _ := data.GetString("repositories")
		if m[2] < 0 {
			value = repositories
			if value == nil {
				value = phpjson.NewArray()
			}
			break
		}
		name := key[m[2]:m[3]]
		repos, _ := repositories.(*phpjson.Array)
		if !repos.Isset(name) {
			return ui.Failure(fmt.Sprintf("There is no %s repository defined", name), ui.Escape("No repository named "+name)).Err()
		}
		value, _ = repos.GetString(name)
	case strings.Index(key, ".") > 0:
		bits := strings.Split(key, ".")
		current := phpjson.Path(data, "config")
		if bits[0] == "extra" || bits[0] == "suggest" {
			current = raw
		}
		// A key that is not found is retried joined with the next bit, so keys holding dots still match.
		match, pending, hasPending := false, "", false
		for _, bit := range bits {
			if hasPending {
				bit = pending + "." + bit
			}
			pending, hasPending, match = bit, true, false
			if a, ok := current.(*phpjson.Array); ok && a.Isset(bit) {
				match, hasPending = true, false
				current, _ = a.GetString(bit)
			}
		}
		if !match {
			return ui.Failure(key+" is not defined.", ui.Escape(key+" isn't set")).WithTry("pico config --list").Err()
		}
		value = current
	case phpjson.Path(data, "config", key) != nil:
		flags := composerconfig.RelativePaths
		if cmd.c.Input.OptionBool("absolute") {
			flags = 0
		}
		if value, err = cmd.config.Get(key, flags); err != nil {
			return err
		}
		if a, ok := value.(*phpjson.Array); ok && !a.Object && a.Len() == 0 && jsonschema.ConfigAllowsObject(key) {
			value = phpjson.NewObject()
		}
	case raw.Isset(key) && slices.Contains(configurableProperties, key):
		value, _ = raw.GetString(key)
		source = cmd.configFile.Path
	default:
		fallback, ok := propertyDefault(key)
		if !ok {
			return ui.Failure(key+" is not defined", ui.Escape(key+" isn't set")).WithTry("pico config --list").Err()
		}
		value, source = fallback, "defaults"
	}
	if cmd.c.IO.OutDecorated {
		return cmd.showValue(value, source)
	}
	text := phpjson.ToString(value)
	switch value.(type) {
	case *phpjson.Array, bool:
		encoded, err := phpjson.Encode(value, phpjson.UnescapedSlashes|phpjson.UnescapedUnicode)
		if err != nil {
			return err
		}
		text = encoded
	}
	if cmd.c.Input.OptionBool("source") {
		text += " (" + source + ")"
	}
	cmd.write(text)
	return nil
}

// collectConfiguration gathers every setting under config and repositories, as ConfigCommand's
// listConfiguration walks them. top is true for the outer call, where Composer's $k is null.
func (cmd *configCommand) collectConfiguration(contents *phpjson.Array, raw any, k string, top bool, entries *[]configEntry) error {
	rawContents, _ := raw.(*phpjson.Array)
	for i, name := range contents.Keys() {
		key := name.String()
		if top && key != "config" && key != "repositories" {
			continue
		}
		value := contents.Values()[i]
		rawVal, _ := rawContents.Get(name)
		if a, ok := value.(*phpjson.Array); ok && (!firstKeyNumeric(a) || (key == "repositories" && top)) {
			if err := cmd.collectConfiguration(a, rawVal, k+strings.TrimPrefix(key+".", "config."), false, entries); err != nil {
				return err
			}
			continue
		}
		text := phpjson.ToString(value)
		isString := true
		switch v := value.(type) {
		case *phpjson.Array:
			items := make([]string, v.Len())
			for j, item := range v.Values() {
				if _, nested := item.(*phpjson.Array); nested {
					items[j] = phpjson.MustEncode(item, 0)
				} else {
					items[j] = phpjson.ToString(item)
				}
			}
			text = "[" + strings.Join(items, ", ") + "]"
		case bool:
			text = map[bool]string{true: "true", false: "false"}[v]
		case string:
		default:
			isString = false
		}
		source, err := cmd.config.SourceOf(k + key)
		if err != nil {
			return err
		}
		link := "https://getcomposer.org/doc/05-repositories.md"
		if top || !strings.HasPrefix(k, "repositories") {
			id := k
			if k == "" {
				id = key
			}
			if dot := strings.Index(id, "."); dot >= 0 && !strings.Contains(id[dot:], "\n") {
				id = id[:dot]
			}
			id = nonAlnum.ReplaceAllString(strings.ToLower(strings.TrimSpace(id)), "-")
			link = "https://getcomposer.org/doc/06-config.md#" + dashes.ReplaceAllString(id, "-")
		}
		entry := configEntry{key: k + key, value: text, source: source, link: link}
		if rawString, ok := rawVal.(string); ok && (!isString || rawString != text) {
			entry.raw, entry.hasRaw = rawString, true
		}
		*entries = append(*entries, entry)
	}
	return nil
}

// listLines prints settings as Composer's [key] value lines, for scripts and piped output.
func (cmd *configCommand) listLines(entries []configEntry, showSource bool) error {
	for _, e := range entries {
		source := ""
		if showSource {
			source = " (" + e.source + ")"
		}
		label := "[<fg=yellow;href=" + e.link + ">" + e.key + "</>] "
		if e.hasRaw {
			cmd.write(label + "<info>" + e.raw + " (" + e.value + ")</info>" + source)
		} else {
			cmd.write(label + "<info>" + e.value + "</info>" + source)
		}
	}
	return nil
}

// firstKeyNumeric is is_numeric(key($value)): false for an empty array.
func firstKeyNumeric(a *phpjson.Array) bool {
	if a.Len() == 0 {
		return false
	}
	first := a.Keys()[0]
	return first.IsInt() || isNumeric(first.String())
}

var numericString = lazyregexp.New(`^[ \t\n\r\v\f]*[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?[ \t\n\r\v\f]*$`)

// isNumeric is PHP 8's is_numeric for a string.
func isNumeric(s string) bool {
	return numericString.MatchString(s)
}
