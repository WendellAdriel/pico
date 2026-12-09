package cli

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/manifest"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/picoconfig"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// initOptions are the options InitCommand writes into a new composer.json, in the order it reads them.
var initOptions = []string{"name", "description", "author", "type", "homepage", "require", "require-dev", "stability", "license", "autoload"}

var (
	packageName     = lazyregexp.New(`^[a-z0-9]([_.-]?[a-z0-9]+)*/[a-z0-9](([_.]|-{1,2})?[a-z0-9]+)*$`)
	authorString    = lazyregexp.New(`^([- .,\p{L}\p{N}\p{Mn}'’"()]+)(?:\s+<(.+?)>)?$`)
	emailAddress    = lazyregexp.New(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)
	notAlphanumeric = lazyregexp.New(`(?i)[^a-z0-9]`)
)

// runInit converts composer.json into pico.yaml, or builds a new project as Composer's init does, asking
// for its options when interactive.
func runInit(c *Context) error {
	cwd := getwd(c.Env)
	shown := initFiles(c.Env)
	files := manifest.Files{YAML: inDirectory(cwd, shown.YAML), JSON: inDirectory(cwd, shown.JSON)}
	force := c.Input.OptionBool("force")
	hasJSON, hasYAML := fsutil.Exists(files.JSON), fsutil.Exists(files.YAML)
	yamlName, jsonName := filepath.Base(files.YAML), filepath.Base(files.JSON)
	switch {
	case hasYAML && !force:
		n := ui.Failure(yamlName+" already exists. Run pico init --force to convert "+jsonName+" into it again.", ui.Escape(yamlName+" already exists"),
			ui.Escape("Pico generates "+jsonName+" from "+yamlName+", so there is nothing to convert."))
		if hasJSON {
			n = n.WithTry(ui.Escape("pico init --force, to convert " + jsonName + " into " + yamlName + " again"))
		}
		return n.Err()
	case hasJSON && initOptionsGiven(c.Input):
		return ui.Failure(jsonName+" already exists. pico init converts it as it is; its options only apply to a new project.", ui.Escape(jsonName+" already exists"),
			ui.Escape("pico init converts "+jsonName+" as it is. The options only apply to a new project.")).
			WithTry(ui.Escape("pico init, to convert "+jsonName), "pico require or pico config, to change the project after").Err()
	case hasJSON:
		return convertProject(c, files, shown)
	case force:
		return ui.Failure("There is no "+jsonName+" to convert.", ui.Escape("No "+jsonName+" to convert"), ui.Escape("pico init --force converts "+jsonName+" into "+yamlName+" again.")).Err()
	}
	c.IO.Wording = PicoWording
	if c.IO.Interactive {
		commandBanner(c)
		if err := askInit(c, cwd, shown.YAML); err != nil {
			return err
		}
	}
	return newProject(c, cwd, files, shown)
}

// initFiles names the files init writes: pico.yaml and composer.json, or the pair COMPOSER selects.
func initFiles(env *Env) manifest.Files {
	return manifestname.ForInit(composerValue(env))
}

func initOptionsGiven(in *Input) bool {
	for _, name := range append(slices.Clone(initOptions), "repository") {
		if in.hasParameterOption([]string{"--" + name}, false) {
			return true
		}
	}
	return in.hasParameterOption([]string{"-s", "-l", "-a"}, false)
}

// convertProject writes pico.yaml from composer.json, moves its credentials and the project's auth.json
// into pico.auth.yaml, and writes composer.json again in the form Pico generates.
func convertProject(c *Context, files, shown manifest.Files) error {
	original, err := os.ReadFile(files.JSON) // #nosec G304 -- the project's manifest.
	if err != nil {
		return err
	}
	// Objects stay objects, so an empty "require": {} is not converted to a list.
	decoded, err := phpjson.Decode(original, false)
	if err != nil {
		return err
	}
	root, ok := decoded.(*phpjson.Array)
	if !ok {
		return errors.New(shown.JSON + " must contain a JSON object")
	}
	credentials := takeCredentials(root)
	dir := filepath.Dir(files.JSON)
	authPath := filepath.Join(dir, authfile.FileName)
	authJSON := filepath.Join(dir, "auth.json")
	var auth []byte
	if credentials.Len() > 0 || fsutil.Exists(authJSON) {
		if auth, err = mergeCredentials(authPath, authJSON, credentials); err != nil {
			return err
		}
	}
	cleaned, err := jsonfile.Encode(root, jsonfile.DefaultIndent)
	if err != nil {
		return err
	}
	yaml, err := manifest.ToYAML([]byte(cleaned + "\n"))
	if err != nil {
		return err
	}
	generated, err := manifest.ToJSON(yaml)
	if err != nil {
		return err
	}
	before, errBefore := lock.ContentHash(original)
	after, errAfter := lock.ContentHash(generated)
	if errBefore != nil || errAfter != nil || before != after {
		return errors.New("converting " + shown.JSON + " would change its content hash")
	}
	// Written only now, so a conversion that fails leaves no copy of the credentials behind.
	if auth != nil {
		if _, err := authfile.Ignore(dir, authfile.FileName); err != nil {
			return err
		}
		if err := fsutil.SafeFilePutContents(authPath, auth, 0o600); err != nil {
			return err
		}
	}
	if err := writeManifests(c, files, yaml, generated); err != nil {
		return err
	}
	body := []string{ui.Escape(filepath.Base(files.JSON) + " is now generated from " + filepath.Base(files.YAML) + ". Edit " + filepath.Base(files.YAML) + " and commit both.")}
	if hosts := credentialHosts(credentials); len(hosts) > 0 {
		body = append(body, ui.Escape("Moved the credentials for "+strings.Join(hosts, ", ")+" into "+authfile.FileName+", which .gitignore lists."))
	}
	if fsutil.Exists(authJSON) {
		body = append(body, ui.Escape("Copied auth.json into "+authfile.FileName+". Pico now ignores auth.json: delete it once "+authfile.FileName+" looks right."))
	}
	ui.Report(c.IO, ui.Normal, ui.Notice{Composer: "Writing " + shown.YAML, Card: ui.Card{Tone: ui.ToneSuccess, Title: ui.Escape("Converted " + filepath.Base(files.JSON) + " into " + filepath.Base(files.YAML)), Body: body}})
	return nil
}

// takeCredentials removes the credential settings from composer.json's config and returns them in
// auth.json's shape. A config left empty is removed; Composer's content hash does not read config.
func takeCredentials(root *phpjson.Array) *phpjson.Array {
	moved := phpjson.NewArray()
	settings, ok := phpjson.Path(root, "config").(*phpjson.Array)
	if !ok {
		return moved
	}
	for _, key := range authfile.CredentialKeys {
		if value, ok := settings.GetString(key); ok {
			moved.SetString(key, value)
			settings.DeleteString(key)
		}
	}
	if moved.Len() > 0 && settings.Len() == 0 {
		root.DeleteString("config")
	}
	return moved
}

// mergeCredentials returns pico.auth.yaml with what it already holds, then composer.json's credentials,
// then the project's auth.json, which Composer reads after composer.json.
func mergeCredentials(authPath, authJSON string, credentials *phpjson.Array) ([]byte, error) {
	merged := phpjson.NewArray()
	if data, err := os.ReadFile(authPath); err == nil { // #nosec G304 -- the project's credentials file.
		if merged, err = authfile.Read(data); err != nil {
			return nil, err
		}
	}
	sources := []*phpjson.Array{credentials}
	if data, err := os.ReadFile(authJSON); err == nil { // #nosec G304 -- the project's auth.json.
		decoded, err := phpjson.Decode(data, true)
		if err != nil {
			return nil, err
		}
		if auth, ok := decoded.(*phpjson.Array); ok {
			sources = append(sources, auth)
		}
	}
	for _, source := range sources {
		for _, key := range authfile.CredentialKeys {
			hosts, ok := phpjson.Path(source, key).(*phpjson.Array)
			if !ok {
				continue
			}
			target, ok := phpjson.Path(merged, key).(*phpjson.Array)
			if !ok {
				target = phpjson.NewArray()
				merged.SetString(key, target)
			}
			for _, host := range hosts.Keys() {
				value, _ := hosts.Get(host)
				target.Set(host, value)
			}
		}
	}
	return authfile.Write(merged)
}

// credentialHosts lists the hosts credentials hold, each once.
func credentialHosts(credentials *phpjson.Array) []string {
	var hosts []string
	for _, key := range credentials.Keys() {
		value, _ := credentials.Get(key)
		if byHost, ok := value.(*phpjson.Array); ok {
			for _, host := range byHost.Keys() {
				if !slices.Contains(hosts, host.String()) {
					hosts = append(hosts, host.String())
				}
			}
		}
	}
	return hosts
}

// writeManifests writes pico.yaml, the composer.json Pico generates from it, and pico.config.yaml.
func writeManifests(c *Context, files manifest.Files, yaml, generated []byte) error {
	if err := fsutil.SafeFilePutContents(files.YAML, yaml, 0o666); err != nil {
		return err
	}
	dir := filepath.Dir(files.JSON)
	storeDir, _ := store.DefaultDir(c.Env.Getenv)
	if err := manifest.Write(files.JSON, generated, lock.ProjectPaths(files.JSON, composerValue(c.Env)).PicoLock, storeDir); err != nil {
		return err
	}
	return picoconfig.RecordComposerLock(dir, fsutil.Exists(filepath.Join(dir, "composer.lock")))
}

// newProject builds composer.json as InitCommand::execute does, from the options or the answers askInit
// set, then writes it as pico.yaml and the composer.json Pico generates from it.
func newProject(c *Context, cwd string, files, shown manifest.Files) error {
	in, asked := c.Input, c.IO.Interactive
	name, _ := in.Option("name").(string)
	author, hasAuthor := in.Option("author").(string)
	// InitCommand::initialize: without questions, the defaults fill in the name and the author.
	if !asked {
		git := gitConfig(c, cwd)
		if !in.hasParameterOption([]string{"--name"}, false) || name == "" {
			name = defaultPackageName(c.Env, cwd, git)
		}
		if !hasAuthor {
			author, hasAuthor = defaultAuthor(c.Env, git)
		}
	}
	if !packageName.MatchString(name) {
		return ui.Failure("The package name "+name+" is invalid, it should be lowercase and have a vendor name, a forward slash, and a package name, matching: [a-z0-9_.-]+/[a-z0-9_.-]+",
			ui.Escape("The package name "+name+" is invalid"), "Use lowercase vendor/name, such as acme/app.").Err()
	}
	autoloadPath, hasAutoload := in.Option("autoload").(string)
	options, err := initManifest(in, name, author, hasAuthor, autoloadPath, hasAutoload)
	if err != nil {
		return err
	}
	encoded, err := jsonfile.Encode(options, jsonfile.DefaultIndent)
	if err != nil {
		return err
	}
	composerJSON := []byte(encoded + "\n")
	decoded, _ := phpjson.Decode(composerJSON, false)
	if problems := jsonschema.Validate(decoded, jsonschema.Lax); len(problems) > 0 {
		details := ui.Escape(shown.JSON + " does not match the expected JSON schema:\n - " + strings.Join(problems, "\n - "))
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>Schema validation error, aborting</error>\n"+details, "The options make an invalid "+ui.Escape(ui.ManifestName()), escapeAll(problems)...))
		return &ExitError{Code: 1}
	}
	yaml, err := manifest.ToYAML(composerJSON)
	if err != nil {
		return err
	}
	generated, err := manifest.ToJSON(yaml)
	if err != nil {
		return err
	}
	drawn := drawsReports(c.IO)
	yamlName := filepath.Base(files.YAML)
	yamlPanel := func(view *reportView) {
		view.textSection(yamlName, escapeAll(strings.Split(strings.TrimRight(string(yaml), "\n"), "\n")))
	}
	// Pico's questions show pico.yaml before the confirmation, so the closing report leaves it out.
	panelShown := asked && c.IO.PicksLive()
	if asked {
		if panelShown {
			view := startReport(c, "init", strings.TrimPrefix(shown.YAML, "./"))
			yamlPanel(view)
			view.flush()
		} else {
			c.IO.WriteError("")
			c.IO.WriteError(encoded)
			c.IO.WriteError("")
		}
		write, err := c.IO.Confirm(c.Ctx, ui.Question{Composer: "Do you confirm generation [<comment>yes</comment>]? ", Title: "Write this " + ui.Escape(yamlName) + "?",
			Choices: []ui.Choice{{Key: "y", Label: "Yes"}, {Key: "n", Label: "No", Note: "nothing is written"}}}, true)
		if err != nil {
			return err
		}
		if !write {
			ui.Report(c.IO, ui.Normal, ui.Note("<error>Command aborted</error>", "Nothing was written", "Run pico init again to start over."))
			return &ExitError{Code: 1}
		}
	} else if !drawn {
		c.IO.WriteError("Writing " + shown.YAML)
	}
	if err := writeManifests(c, files, yaml, generated); err != nil {
		return err
	}
	if drawn {
		// The commands init runs next draw under init's header instead of their own.
		c.IO.WriteHeader(ui.Header("pico", "init", strings.TrimPrefix(shown.YAML, "./")))
	}
	hasDependencies := options.Isset("require-dev") || phpjson.Path(options, "require").(*phpjson.Array).Len() > 0
	if hasAutoload {
		if err := os.MkdirAll(inDirectory(cwd, autoloadPath), 0o777); err != nil { // #nosec G301 -- Composer's mode; the umask applies.
			return err
		}
		if !hasDependencies {
			if _, err := c.runNested("dump-autoload"); err != nil {
				c.IO.WriteError("Could not run dump-autoload.")
			}
		}
	}
	installed := false
	if asked {
		if err := finishInit(c, cwd); err != nil {
			return err
		}
		if hasDependencies {
			install, err := c.IO.Confirm(c.Ctx, ui.Question{Composer: "Would you like to install dependencies now [<comment>yes</comment>]? ", Title: "Install dependencies now?"}, true)
			if err != nil {
				return err
			}
			if install {
				// updateDependencies reports an exception in one line; a failed update has already said why.
				code, err := c.runNested("update")
				if err != nil && !errors.As(err, new(*ExitError)) {
					c.IO.WriteError("Could not update dependencies. Run `composer update` to see more information.")
				}
				installed = err == nil && code == 0
			}
		}
	}
	namespace := namespaceFromPackageName(name)
	if !drawn {
		if hasAutoload {
			c.IO.WriteError(`PSR-4 autoloading configured. Use "<comment>namespace ` + ui.Escape(namespace) + `;</comment>" in ` + ui.Escape(autoloadPath))
			c.IO.WriteError("Include the Composer autoloader with: <comment>require 'vendor/autoload.php';</comment>")
		}
		return nil
	}
	view := startReport(c, "init", strings.TrimPrefix(shown.YAML, "./"))
	if !panelShown {
		yamlPanel(view)
	}
	card := ui.Card{Tone: ui.ToneSuccess, Title: "Created " + ui.Escape(yamlName), Try: []string{"pico require vendor/package", "pico install"}}
	if installed {
		card.Try[1] = "pico run-script --list"
	}
	if hasAutoload {
		card.Body = []string{ui.Escape("PSR-4 autoloading maps " + namespace + `\ to ` + autoloadPath + ". Include vendor/autoload.php to use it.")}
	}
	view.card(card)
	view.flush()
	return nil
}

// initManifest is the composer.json init writes, built from the options and the name and author chosen.
func initManifest(in *Input, name, author string, hasAuthor bool, autoloadPath string, hasAutoload bool) (*phpjson.Array, error) {
	options := phpjson.NewArray()
	for _, key := range initOptions {
		switch value := in.Option(key).(type) {
		case string:
			options.SetString(key, value)
		case []string:
			if len(value) > 0 {
				options.SetString(key, phpjson.StringList(value))
			}
		}
		switch {
		case key == "name":
			options.SetString(key, name)
		case key == "author" && hasAuthor:
			options.SetString(key, author)
		}
	}
	if hasAuthor {
		authors, err := formatAuthors(author)
		if err != nil {
			return nil, err
		}
		options.DeleteString("author")
		options.SetString("authors", authors)
	}
	if repositories, _ := in.Option("repository").([]string); len(repositories) > 0 {
		list := phpjson.NewArray()
		for _, repo := range repositories {
			config, err := repository.ConfigFromString(repo, true)
			if err != nil {
				return nil, err
			}
			list.Append(config)
		}
		options.SetString("repositories", list)
	}
	if stability, ok := options.GetString("stability"); ok {
		options.DeleteString("stability")
		options.SetString("minimum-stability", stability)
	}
	for _, key := range []string{"require", "require-dev"} {
		pairs, ok := in.Option(key).([]string)
		if !ok || len(pairs) == 0 {
			if key == "require" {
				options.SetString(key, phpjson.NewObject())
			}
			continue
		}
		reqs, err := formatRequirements(pairs)
		if err != nil {
			return nil, err
		}
		links := phpjson.NewObject()
		for _, r := range reqs {
			links.SetString(r.name, r.constraint)
		}
		options.SetString(key, links)
	}
	if hasAutoload {
		psr4 := phpjson.NewArray()
		psr4.SetString(namespaceFromPackageName(name)+`\`, autoloadPath)
		autoload := phpjson.NewObject()
		autoload.SetString("psr-4", psr4)
		options.SetString("autoload", autoload)
	}
	return options, nil
}

// runNested runs another command with no arguments, as InitCommand runs update and dump-autoload.
func (c *Context) runNested(name string) (int, error) {
	return c.App.runCommand(c.Ctx, c.App.registry.byName[name], nil, false, &Input{tokens: []string{name}}, c.IO, c.Env)
}

func escapeAll(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = ui.Escape(line)
	}
	return out
}

// formatAuthors is InitCommand::formatAuthors: one author parsed from "Name <email>".
func formatAuthors(author string) (*phpjson.Array, error) {
	name, email, err := parseAuthor(author)
	if err != nil {
		return nil, err
	}
	entry := phpjson.NewArray()
	entry.SetString("name", name)
	if email != "" {
		entry.SetString("email", email)
	}
	list := phpjson.NewArray()
	list.Append(entry)
	return list, nil
}

// parseAuthor is InitCommand::parseAuthorString: the name and the email, which may be empty.
func parseAuthor(author string) (name, email string, err error) {
	m := authorString.FindStringSubmatch(author)
	if m == nil {
		return "", "", ui.Failure("Invalid author string.  Must be in the formats: Jane Doe or John Smith <john@example.com>", "The author is not valid",
			"Write it as Jane Doe or John Smith <john@example.com>.").Err()
	}
	if m[2] != "" && !emailAddress.MatchString(m[2]) {
		return "", "", ui.Failure(`Invalid email "`+m[2]+`"`, "The author's email is not valid", ui.Escape(m[2]+" is not an email address.")).Err()
	}
	return strings.TrimSpace(m[1]), m[2], nil
}

// namespaceFromPackageName is InitCommand::namespaceFromPackageName: acme/my-app gives Acme\MyApp.
func namespaceFromPackageName(name string) string {
	if !strings.Contains(name, "/") {
		return ""
	}
	parts := strings.Split(name, "/")
	for i, part := range parts {
		words := strings.Fields(notAlphanumeric.ReplaceAllString(part, " "))
		for j, word := range words {
			words[j] = strings.ToUpper(word[:1]) + word[1:]
		}
		parts[i] = strings.Join(words, "")
	}
	return strings.Join(parts, `\`)
}

// gitConfig is InitCommand::getGitConfig: git config -l as a map, empty when git fails.
func gitConfig(c *Context, cwd string) map[string]string {
	environ := environOf(c.Env)
	g := gitutil.New(c.Ctx, environ)
	out, _, ok := g.Run(c.Ctx, cwd, "git", "config", "-l")
	config := map[string]string{}
	if !ok {
		return config
	}
	for _, line := range strings.Split(out, "\n") {
		if key, value, found := strings.Cut(line, "="); found && key != "" {
			config[key] = value
		}
	}
	return config
}

// defaultPackageName is InitCommand::getDefaultPackageName: vendor from the environment or git, and the
// folder's name.
func defaultPackageName(env *Env, cwd string, git map[string]string) string {
	name := sanitizeNameComponent(filepath.Base(cwd))
	vendor := name
	switch {
	case envValue(env, "COMPOSER_DEFAULT_VENDOR") != "":
		vendor = envValue(env, "COMPOSER_DEFAULT_VENDOR")
	case git["github.user"] != "":
		vendor = git["github.user"]
	case envValue(env, "USERNAME") != "":
		vendor = envValue(env, "USERNAME")
	case envValue(env, "USER") != "":
		vendor = envValue(env, "USER")
	default:
		if u, err := user.Current(); err == nil && u.Username != "" {
			vendor = u.Username
		}
	}
	return sanitizeNameComponent(vendor) + "/" + name
}

// defaultAuthor is InitCommand::getDefaultAuthor: "Name <email>" from the environment or git, when both
// are known.
func defaultAuthor(env *Env, git map[string]string) (string, bool) {
	name, hasName := git["user.name"]
	if v := envValue(env, "COMPOSER_DEFAULT_AUTHOR"); v != "" {
		name, hasName = v, true
	}
	email, hasEmail := git["user.email"]
	if v := envValue(env, "COMPOSER_DEFAULT_EMAIL"); v != "" {
		email, hasEmail = v, true
	}
	if !hasName || !hasEmail {
		return "", false
	}
	return name + " <" + email + ">", true
}

var (
	camelBoundary = lazyregexp.New(`([a-z])([A-Z])|([A-Z])([A-Z][a-z])`)
	edgeOrInvalid = lazyregexp.New(`^[_.-]+|[_.-]+$|[^a-z0-9_.-]`)
	repeated      = lazyregexp.New(`([_.-]){2,}`)
)

// sanitizeNameComponent is InitCommand::sanitizePackageNameComponent.
func sanitizeNameComponent(name string) string {
	name = camelBoundary.ReplaceAllString(name, "$1$3-$2$4")
	name = strings.ToLower(name)
	name = edgeOrInvalid.ReplaceAllString(name, "")
	return repeated.ReplaceAllString(name, "$1")
}
