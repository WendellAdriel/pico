package cli

import (
	"slices"
	"strconv"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// Pico's own layout for config in a terminal (decision 0008). Piped output keeps Composer's lines.

// configEntry is one setting from config --list: its key, printed value, the raw value when it differs,
// where it comes from, and Composer's documentation link.
type configEntry struct {
	key, value, raw, source, link string
	hasRaw                        bool
}

// configGroups sort settings by area, in this order. A setting missing here lands in "Other".
var configGroups = []struct {
	title string
	keys  []string
}{
	{"Paths", []string{"vendor-dir", "bin-dir", "data-dir", "home", "archive-dir", "cafile", "capath"}},
	{"Install", []string{
		"preferred-install", "sort-packages", "optimize-autoloader", "classmap-authoritative", "apcu-autoloader",
		"autoloader-suffix", "prepend-autoloader", "bin-compat", "discard-changes", "notify-on-install", "lock",
		"platform", "platform-check", "bump-after-update", "allow-plugins", "use-include-path", "archive-format",
		"process-timeout", "allow-missing-requirements",
	}},
	{"Cache", []string{
		"cache-dir", "cache-files-dir", "cache-repo-dir", "cache-vcs-dir", "cache-ttl", "cache-files-ttl",
		"cache-files-maxsize", "cache-read-only",
	}},
	{"Network and security", []string{
		"secure-http", "disable-tls", "github-protocols", "github-domains", "gitlab-domains", "forgejo-domains",
		"use-github-api", "github-expose-hostname", "gitlab-protocol", "store-auths", "htaccess-protect",
		"secure-svn-domains",
	}},
	{"Policy and audit", []string{"audit", "policy"}},
	{"Auth", authSettings},
}

// authSettings hold credentials, so their values are masked in the list.
var authSettings = []string{
	"bitbucket-oauth", "github-oauth", "gitlab-oauth", "gitlab-token", "http-basic", "bearer", "custom-headers",
	"client-certificate", "forgejo-token",
}

// publicAuthFields are the parts of credentials that are safe to show.
var publicAuthFields = []string{"username", "consumer-key", "local_cert", "local_pk"}

// configRow is one printed row: a key, a value and its source, and whether the value is a default.
type configRow struct {
	key, value, source string
	isDefault          bool
}

// listPanels prints the settings in a terminal, in one panel per area.
func (cmd *configCommand) listPanels(entries []configEntry, all *phpjson.Array) {
	home := cmd.homeDir()
	groups := map[string][]configRow{}
	order := map[string]int{}
	for _, e := range entries {
		setting, _, _ := strings.Cut(e.key, ".")
		if setting == "repositories" || slices.Contains(authSettings, setting) {
			continue
		}
		title := configGroup(setting)
		if _, seen := order[e.key]; !seen {
			order[e.key] = settingOrder(title, setting)
		}
		groups[title] = append(groups[title], configRow{
			key:       e.key,
			value:     cmd.displayValue(e.value),
			source:    cmd.sourceLabel(e.source, home),
			isDefault: e.source == composerconfig.SourceDefault,
		})
	}
	for _, rows := range groups {
		slices.SortStableFunc(rows, func(a, b configRow) int { return order[a.key] - order[b.key] })
	}
	groups["Auth"] = cmd.authRows(home)
	groups["Repositories"] = cmd.repositoryRows(all, home)

	keyWidth, sourceWidth := 0, 0
	for _, rows := range groups {
		for _, r := range rows {
			if w := ansi.StringWidth(r.key); w <= maxLabelWidth {
				keyWidth = max(keyWidth, w)
			}
			sourceWidth = max(sourceWidth, ansi.StringWidth(r.source))
		}
	}
	decorated := cmd.c.IO.OutDecorated
	width := min(cmd.c.App.width-1-len(ui.Indent), maxPanelWidth)
	cmd.c.IO.WriteHeader(ui.Header("pico", "config", cmd.configFile.Path))
	p := &page{decorated: decorated}
	p.add("")
	titles := make([]string, 0, len(configGroups)+2)
	for _, g := range configGroups {
		titles = append(titles, g.title)
	}
	for _, title := range append(titles, "Repositories", "Other") {
		if rows := groups[title]; len(rows) > 0 {
			lines := configRowLines(rows, width-4, keyWidth, sourceWidth, decorated)
			p.addRendered(ui.Panel(title, lines, width, cmd.c.IO.ASCII, decorated))
		}
	}
	p.add("")
	p.addWrapped(strings.Join(configSummary(groups), "  <pico-muted>·</pico-muted>  "), width)
	p.add("")
	p.addRendered(ui.Card{Tone: ui.ToneNote, Title: "Change a setting", Body: []string{"Dimmed values are defaults."},
		Try: []string{"pico config KEY VALUE", "pico config --global KEY VALUE"}}.Render(width+len(ui.Indent), cmd.c.IO.ASCII, decorated))
	p.add("")
	cmd.c.IO.WriteRaw(p.String())
}

// configSummary counts the settings and where the ones that are not defaults come from.
func configSummary(groups map[string][]configRow) []string {
	total := 0
	bySource := map[string]int{}
	var sources []string
	for _, rows := range groups {
		for _, r := range rows {
			total++
			if r.isDefault || r.source == "" {
				continue
			}
			if bySource[r.source] == 0 {
				sources = append(sources, r.source)
			}
			bySource[r.source]++
		}
	}
	slices.Sort(sources)
	parts := []string{ui.Count(total, "setting")}
	for _, source := range sources {
		parts = append(parts, strconv.Itoa(bySource[source])+" from <pico-name>"+ui.Escape(source)+"</pico-name>")
	}
	return parts
}

// settingOrder is a setting's place in its group, so related settings sit together.
func settingOrder(title, setting string) int {
	for _, g := range configGroups {
		if g.title == title {
			if i := slices.Index(g.keys, setting); i >= 0 {
				return i
			}
		}
	}
	return len(authSettings) + 100
}

// displayValue shows paths inside the project relative to it and the home directory as ~, and says
// "not set" for an empty value.
func (cmd *configCommand) displayValue(value string) string {
	if value == "" {
		return "not set"
	}
	if cwd := getwd(cmd.c.Env); cwd != "" && strings.HasPrefix(value, cwd+"/") {
		return value[len(cwd)+1:]
	}
	return cmd.shortenHome(value)
}

// authRows lists one row per host with credentials, naming the kind and masking every secret.
func (cmd *configCommand) authRows(home string) []configRow {
	var rows []configRow
	for _, setting := range authSettings {
		raw, _ := cmd.config.Get(setting, 0)
		hosts, _ := raw.(*phpjson.Array)
		if hosts == nil {
			continue
		}
		for i, host := range hosts.Keys() {
			source, _ := cmd.config.SourceOf(setting + "." + host.String())
			rows = append(rows, configRow{
				key:    host.String(),
				value:  setting + "  " + describeCredential(hosts.Values()[i]),
				source: cmd.sourceLabel(source, home),
			})
		}
	}
	return rows
}

// describeCredential shows usernames and certificate paths, and masks tokens, passwords and header values.
func describeCredential(value any) string {
	switch v := value.(type) {
	case string:
		return maskSecret(v)
	case *phpjson.Array:
		parts := make([]string, 0, v.Len())
		for i, key := range v.Keys() {
			item := phpjson.ToString(v.Values()[i])
			switch {
			case key.IsInt():
				name, _, _ := strings.Cut(item, ":")
				parts = append(parts, name+": "+hiddenDots)
			case slices.Contains(publicAuthFields, key.String()):
				parts = append(parts, item)
			default:
				parts = append(parts, maskSecret(item))
			}
		}
		return strings.Join(parts, "  ")
	}
	return hiddenDots
}

func configGroup(setting string) string {
	for _, g := range configGroups {
		if slices.Contains(g.keys, setting) {
			return g.title
		}
	}
	return "Other"
}

// repositoryRows lists each repository with its type and URL, or as disabled.
func (cmd *configCommand) repositoryRows(all *phpjson.Array, home string) []configRow {
	repositories, _ := all.GetString("repositories")
	list, _ := repositories.(*phpjson.Array)
	if list == nil {
		return nil
	}
	rows := make([]configRow, 0, list.Len())
	for i, name := range list.Keys() {
		repository := list.Values()[i]
		value := "disabled"
		if repository != false {
			parts := []string{phpjson.ToString(phpjson.Path(repository, "type"))}
			if url := phpjson.Path(repository, "url"); url != nil {
				parts = append(parts, cmd.shortenHome(phpjson.ToString(url)))
			}
			value = strings.TrimSpace(strings.Join(parts, " "))
		}
		label := name.String()
		if named, ok := phpjson.Path(repository, "name").(string); ok && name.IsInt() {
			label = named
		}
		source, _ := cmd.config.SourceOf("repositories." + name.String())
		rows = append(rows, configRow{
			key:       label,
			value:     value,
			source:    cmd.sourceLabel(source, home),
			isDefault: source == composerconfig.SourceDefault,
		})
	}
	return rows
}

// configRowLines aligns keys, values, and sources, wrapping long values. A key wider than the column
// cap goes on its own line.
func configRowLines(rows []configRow, inner, keyWidth, sourceWidth int, decorated bool) []string {
	valueWidth := inner - keyWidth - 2 - sourceWidth - 2
	stacked := valueWidth < 16
	if stacked {
		valueWidth = max(inner-4, 10)
	}
	format := func(s string) string { return ui.Format(s, decorated) }
	var lines []string
	for _, r := range rows {
		key := format("<pico-name>" + ui.Escape(r.key) + "</pico-name>")
		valueTag := ""
		if r.isDefault {
			valueTag = "pico-muted"
		}
		values := wrap(r.value, valueWidth)
		source := format("<pico-muted>" + ui.Escape(r.source) + "</pico-muted>")
		if stacked {
			lines = append(lines, key+"  "+source)
			for _, v := range values {
				lines = append(lines, "    "+styled(v, valueTag, decorated))
			}
			continue
		}
		indent := strings.Repeat(" ", keyWidth+2)
		first := key + strings.Repeat(" ", max(keyWidth-ansi.StringWidth(r.key), 0)+2)
		if ansi.StringWidth(r.key) > keyWidth {
			lines = append(lines, key)
			first = indent
		}
		for i, v := range values {
			line := indent
			if i == 0 {
				line = first
			}
			line += styled(v, valueTag, decorated)
			if i == 0 {
				line += strings.Repeat(" ", max(valueWidth-ansi.StringWidth(v), 0)+2) + source
			}
			lines = append(lines, strings.TrimRight(line, " "))
		}
	}
	return lines
}

func styled(text, tag string, decorated bool) string {
	if tag == "" {
		return ui.Format(ui.Escape(text), decorated)
	}
	return ui.Format("<"+tag+">"+ui.Escape(text)+"</"+tag+">", decorated)
}

// hiddenDots stands in for a secret everywhere Pico shows a credential.
const hiddenDots = "•••••"

// maskSecret hides a credential, keeping the first characters of a long token so people can tell
// tokens apart.
func maskSecret(value string) string {
	if len(value) >= 12 {
		return value[:3] + hiddenDots
	}
	return hiddenDots
}

// sourceLabel names where a setting comes from in a few words.
func (cmd *configCommand) sourceLabel(source, home string) string {
	switch {
	case source == composerconfig.SourceDefault:
		return "default"
	case home != "" && source == home+"/config.json":
		return "global config"
	case home != "" && source == home+"/auth.json":
		return "global auth"
	case source == "implicit-due-to-auth":
		return "auth"
	}
	return cmd.shortenHome(source)
}

// homeDir is COMPOSER_HOME, or "" when it is unknown.
func (cmd *configCommand) homeDir() string {
	home, err := cmd.config.Get("home", 0)
	if err != nil {
		return ""
	}
	return phpjson.ToString(home)
}

// shortenHome writes the user's home directory as ~.
func (cmd *configCommand) shortenHome(text string) string {
	user, _ := cmd.c.Env.Getenv("HOME")
	user = strings.TrimRight(user, "/")
	switch {
	case user == "":
		return text
	case text == user:
		return "~"
	case strings.HasPrefix(text, user+"/"):
		return "~" + text[len(user):]
	}
	return text
}

// showValue prints one value in a terminal: a scalar alone, an array or object as indented JSON, and
// the source as a muted note.
func (cmd *configCommand) showValue(value any, source string) error {
	text := phpjson.ToString(value)
	switch value.(type) {
	case *phpjson.Array:
		encoded, err := phpjson.Encode(value, phpjson.ComposerFlags)
		if err != nil {
			return err
		}
		text = encoded
	case bool:
		text = phpjson.MustEncode(value, 0)
	}
	line := ui.Escape(text)
	if cmd.c.Input.OptionBool("source") {
		line += "  <pico-muted>from " + ui.Escape(cmd.sourceLabel(source, cmd.homeDir())) + "</pico-muted>"
	}
	cmd.write(line)
	return nil
}

// confirm prints one line on stderr after a change, naming the setting and file but never a secret.
func (cmd *configCommand) confirm(key string, values []string, unset bool) {
	file := cmd.configFile.Path
	if yaml := yamlManifestOf(cmd.c.Env, file); !cmd.global() && yaml != "" {
		file = yaml
	}
	setting, rest, nested := strings.Cut(key, ".")
	var message string
	switch {
	case slices.Contains(authSettings, setting) && nested:
		file = cmd.authFile.Path
		message = "Saved credentials for " + rest + " in " + file
		if unset {
			message = "Removed credentials for " + rest + " from " + file
		}
	case repositoryKey.MatchString(key) && repositoryName(key) != "":
		name := repositoryName(key)
		switch {
		case unset:
			message = "Removed repository " + name + " from " + file
		case len(values) == 1 && values[0] == "false":
			message = "Disabled repository " + name + " in " + file
		case len(values) == 2:
			message = "Added repository " + name + " (" + values[0] + " " + values[1] + ") to " + file
		default:
			message = "Added repository " + name + " to " + file
		}
	case unset:
		message = "Removed " + key + " from " + file
	case cmd.c.Input.OptionBool("merge"):
		message = "Merged " + shorten(strings.Join(values, " ")) + " into " + key + " in " + file
	default:
		message = "Set " + key + " to " + shorten(strings.Join(values, " ")) + " in " + file
	}
	mark := "✓"
	if cmd.c.IO.ASCII {
		mark = "*"
	}
	cmd.c.IO.WriteError(" <pico-success>" + mark + "</pico-success> " + ui.Escape(message))
}

func repositoryName(key string) string {
	m := repositoryKey.FindStringSubmatch(key)
	if m == nil {
		return ""
	}
	return m[1]
}

// shorten keeps a long value, such as a JSON document, to one readable line.
func shorten(value string) string {
	value = strings.Join(strings.Fields(value), " ")
	return ansi.Truncate(value, 60, "…")
}
