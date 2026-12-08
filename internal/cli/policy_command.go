package cli

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/policy"
	"github.com/WendellAdriel/pico/internal/ui"
)

var jsonObjectStart = lazyregexp.New(`^\s*\{`)

// runPolicy is PolicyCommand::execute: add-source adds a URL source to a custom dependency policy.
func runPolicy(c *Context) error {
	cmd := &configCommand{c: c}
	if _, err := c.tryProject(); err != nil {
		return err
	}
	if err := cmd.initializeConfigFile(); err != nil {
		return err
	}
	in := c.Input
	action := strings.ToLower(phpjson.ToString(in.Argument("action")))
	if action != "add-source" {
		return consoleErrorf(`Unknown action "%s". Use add-source.`, action).titled("Unknown policy action", "The only action is <pico-name>add-source</pico-name>.")
	}
	name, hasName := in.Argument("name").(string)
	if !hasName {
		return consoleErrorf("You must pass a dependency policy name. Example: composer policy add-source my-policy url https://example.org").
			titled("Name the policy", "For example: <pico-name>pico policy add-source my-policy url https://example.org</pico-name>")
	}
	if err := assertCustomListName(name); err != nil {
		return err
	}
	arg1, hasArg1 := in.Argument("arg1").(string)
	if !hasArg1 {
		return consoleErrorf("You must pass the source type and a url, or a JSON string.").
			titled("Pass the source", "Give the source type and its URL, or the source as JSON.")
	}
	var source *phpjson.Array
	if jsonObjectStart.MatchString(arg1) {
		parsed, err := jsonfile.ParseJSON(arg1, "")
		if err != nil {
			return err
		}
		var ok bool
		if source, ok = parsed.(*phpjson.Array); !ok {
			return consoleErrorf("Source JSON must be an object.")
		}
	} else {
		arg2, hasArg2 := in.Argument("arg2").(string)
		if !hasArg2 {
			return consoleErrorf("You must pass the source type and a url. Example: composer policy add-source my-policy url https://example.org").
				titled("Pass the source URL", "For example: <pico-name>pico policy add-source my-policy url https://example.org</pico-name>")
		}
		source = phpjson.NewArray()
		source.SetString("type", arg1)
		source.SetString("url", arg2)
	}
	if _, err := policy.ValidateSource(name, source); err != nil {
		return consoleErrorf("%s", err.Error())
	}

	data, err := cmd.configFile.Read()
	if err != nil {
		return err
	}
	current, _ := phpjson.Path(data, "config", "policy", name, "sources").(*phpjson.Array)
	sources := phpjson.NewArray()
	if current != nil {
		sources = current.Clone()
	}
	sourceType, _ := source.GetString("type")
	sourceURL, _ := source.GetString("url")
	for _, existing := range sources.Values() {
		entry, ok := existing.(*phpjson.Array)
		if !ok {
			continue
		}
		existingType, _ := entry.GetString("type")
		existingURL, _ := entry.GetString("url")
		if existingType == sourceType && existingURL == sourceURL {
			if drawsReports(c.IO) {
				view := startReport(c, "policy", "add-source · "+cmd.shownFile())
				view.section(name, policySourceRows(sources, -1))
				view.card(ui.Card{Tone: ui.ToneNote, Title: "Policy " + ui.Escape(name) + " already has this source",
					Body: []string{ui.Escape(cmd.shownFile()) + " is unchanged."}})
				view.flush()
				return nil
			}
			c.IO.Write("<info>Source " + phpjson.ToString(sourceURL) + " already present in policy " + name + "</info>")
			return nil
		}
	}
	sources.Append(source)
	if err := cmd.configSource.AddConfigSetting("policy."+name+".sources", sources); err != nil || !drawsReports(c.IO) {
		return err
	}
	view := startReport(c, "policy", "add-source · "+cmd.shownFile())
	view.section(name, policySourceRows(sources, sources.Len()-1))
	view.card(ui.Card{Tone: ui.ToneSuccess, Title: "Source added to policy " + ui.Escape(name), Try: []string{"pico audit"}})
	view.flush()
	return nil
}

// policySourceRows are a policy's sources, the one at added marked as new.
func policySourceRows(sources *phpjson.Array, added int) []reportRow {
	var rows []reportRow
	for i, value := range sources.Values() {
		entry, ok := value.(*phpjson.Array)
		if !ok {
			continue
		}
		mark := " "
		if i == added {
			mark = badge("pico-success", "+")
		}
		sourceType, _ := entry.GetString("type")
		sourceURL, _ := entry.GetString("url")
		rows = append(rows, reportRow{cells: []string{mark, "<pico-name>" + ui.Escape(phpjson.ToString(sourceType)) + "</pico-name>", ui.Escape(phpjson.ToString(sourceURL))}})
	}
	return rows
}

// assertCustomListName refuses the built-in lists, the reserved names and names Composer can't key.
func assertCustomListName(name string) error {
	if policy.IsBuiltinList(name) {
		return consoleErrorf("Built-in dependency policy \"%s\" does not support sources. Use `composer config policy.%s.<field>` to configure it.", name, name).
			titled("Built-in policies take no sources", "Configure it with <pico-name>"+ui.Escape("pico config policy."+name+".<field>")+"</pico-name> instead.")
	}
	if reason := policy.FutureReservedListNameError(name); reason != "" {
		return consoleErrorf("%s", reason)
	}
	if name == "" || strings.Contains(name, ".") {
		return consoleErrorf(`Invalid dependency policy name "%s".`, name)
	}
	return nil
}
