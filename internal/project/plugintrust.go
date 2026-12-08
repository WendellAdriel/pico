package project

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/phpsort"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// allowRules are the parsed allow-plugins rules, in order. A nil list is the mode for a lock written
// before allow-plugins existed.
type allowRules struct {
	patterns []*regexp.Regexp
	allow    []bool
}

func parseAllowRules(config any, lockedPluginAPI string) *allowRules {
	switch rules := config.(type) {
	case bool:
		return &allowRules{patterns: []*regexp.Regexp{regexp.MustCompile(``)}, allow: []bool{rules}}
	case *phpjson.Array:
		if older, _ := version.Compare(lockedPluginAPI, "2.2.0", "<"); rules.Len() == 0 && lockedPluginAPI != "" && older {
			return nil
		}
		parsed := &allowRules{}
		for _, key := range rules.Keys() {
			value, _ := rules.Get(key)
			parsed.add(key.String(), value == true)
		}
		return parsed
	}
	return &allowRules{}
}

func (r *allowRules) add(pattern string, allow bool) {
	r.patterns = append(r.patterns, packages.NameToRegexp(pattern))
	r.allow = append(r.allow, allow)
}

func (r *allowRules) match(name string) (allowed, found bool) {
	for i, pattern := range r.patterns {
		if pattern.MatchString(name) {
			return r.allow[i], true
		}
	}
	return false, false
}

// trustPlugin is PluginManager::isPluginAllowed: the allow-plugins rules, then the prompt, whose y and n
// answers go to composer.json (pico.yaml follows it) or to the global config for a global plugin.
func (p *Project) trustPlugin(r script.TrustRequest) (bool, error) {
	if p.nativePlugin(r.Package) {
		return false, nil
	}
	rules, err := p.pluginRules(r.Global)
	if err != nil {
		return false, err
	}
	global := r.Global || p.Global
	where := ""
	if global {
		where = " (installed globally)"
	}
	if *rules == nil {
		if !p.pluginRun.Interactive {
			const message = `Your composer.lock was generated before the allow-plugins security feature was introduced and your composer.json does not define allow-plugins. Run "composer update --lock" locally and commit the updated composer.lock, then add an explicit allow-plugins section to composer.json. See https://getcomposer.org/allow-plugins`
			return false, ui.Failure(message, "This lock predates allow-plugins",
				ui.Escape(ui.ManifestName())+" lists no allowed plugins, and the lock was written before allow-plugins existed.",
				"Add an allow-plugins section to "+ui.Escape(ui.ManifestName())+", then run pico update --lock.").Err()
		}
		*rules = &allowRules{}
	}
	if allowed, found := (*rules).match(r.Package); found {
		return allowed, nil
	}
	if r.Package == "composer/package-versions-deprecated" {
		return false, nil
	}
	if p.pluginRun.Interactive && r.Prompt {
		return p.askTrust(r, *rules, global, where)
	}
	if r.Optional {
		return false, nil
	}
	return false, blockedPlugin(r.Package, global, where)
}

// PluginBlockedError is PluginBlockedException: a plugin allow-plugins doesn't allow.
type PluginBlockedError struct{ error }

func (e *PluginBlockedError) Unwrap() error { return e.error }

// blockedPlugin is PluginBlockedException for a plugin allow-plugins doesn't allow.
func blockedPlugin(pkg string, global bool, where string) error {
	command := "config"
	if global {
		command = "global config"
	}
	message := pkg + where + " contains a Composer plugin which is blocked by your allow-plugins config. You may add it to the list if you consider it safe.\n" +
		`You can run "composer ` + command + ` --no-plugins allow-plugins.` + pkg + ` [true|false]" to enable it (true) or disable it explicitly and suppress this exception (false)` + "\nSee https://getcomposer.org/allow-plugins"
	err := ui.Failure(message, ui.Escape(pkg)+" is a plugin allow-plugins doesn't list",
		"Plugins run code during installs, so Pico runs one only when allow-plugins allows it.",
		"Allow it if you trust it, or set it to false to install it without running it.").
		WithTry("pico " + command + " --no-plugins allow-plugins." + pkg + " true").Err()
	return &PluginBlockedError{err}
}

// askTrust asks whether to trust a plugin, at most six times, as Composer does.
func (p *Project) askTrust(r script.TrustRequest, rules *allowRules, global bool, where string) (bool, error) {
	question := ui.Question{
		Lead:     "<warning>" + r.Package + where + " contains a Composer plugin which is currently not in your allow-plugins config. See https://getcomposer.org/allow-plugins</warning>",
		Composer: `Do you trust "<fg=green;options=bold>` + r.Package + `</>" to execute code and wish to enable it now? (writes "allow-plugins" to composer.json) [<comment>y,n,d,?</comment>] `,
		Title:    "Trust <pico-name>" + ui.Escape(r.Package) + "</pico-name> to run code?",
		Body:     "It's a plugin, and allow-plugins doesn't list it. Plugins run code during installs.",
		Choices: []ui.Choice{
			{Key: "y", Label: "Yes, allow it", Note: "adds it to allow-plugins"},
			{Key: "n", Label: "No, block it", Note: "adds it to allow-plugins as false"},
			{Key: "d", Label: "Not this time", Note: "skips it and changes nothing"},
		},
		Initial: "d",
	}
	for attempts := 0; ; attempts++ {
		if attempts > 5 {
			p.IO.WriteError("Too many failed prompts, aborting.")
			break
		}
		answer, err := p.IO.Choose(p.Ctx, question, "?")
		if err != nil {
			return false, err
		}
		question.Lead = ""
		switch answer {
		case "y", "n", "d":
			allow := answer == "y"
			rules.add(r.Package, allow)
			if answer != "d" {
				if err := p.writeAllowPlugin(r.Package, allow, global); err != nil {
					return false, err
				}
			}
			return allow, nil
		}
		p.IO.WriteError(strings.Join([]string{
			"y - add package to allow-plugins in composer.json and let it run immediately",
			"n - add package (as disallowed) to allow-plugins in composer.json to suppress further prompts",
			"d - discard this, do not change composer.json and do not allow the plugin to run",
			"? - print help",
		}, "\n"))
	}
	return false, blockedPlugin(r.Package, global, where)
}

// pluginRules are the parsed rules for local or global plugins, kept for the command.
func (p *Project) pluginRules(global bool) (**allowRules, error) {
	if global {
		if !p.globalRulesParsed {
			config, err := p.globalConfig()
			if err != nil {
				return nil, err
			}
			var value any = false
			if config != nil {
				if value, err = config.Get("allow-plugins", 0); err != nil {
					return nil, err
				}
			}
			p.globalRules, p.globalRulesParsed = parseAllowRules(value, ""), true
		}
		return &p.globalRules, nil
	}
	if !p.localRulesParsed {
		value, err := p.Config.Get("allow-plugins", 0)
		if err != nil {
			return nil, err
		}
		p.localRules, p.localRulesParsed = parseAllowRules(value, p.lockedPluginAPI()), true
	}
	return &p.localRules, nil
}

// lockedPluginAPI is the plugin-api-version of composer.lock, "" when the project is not locked.
func (p *Project) lockedPluginAPI() string {
	if p.Lock == nil || p.Lock.ComposerData == nil {
		return ""
	}
	value, _ := p.Lock.ComposerData.GetString("plugin-api-version")
	if value == nil {
		return "1.0.0"
	}
	return phpjson.ToString(value)
}

// writeAllowPlugin records an answer in allow-plugins when that setting is a list, sorted when
// sort-packages is on.
func (p *Project) writeAllowPlugin(name string, allow, global bool) error {
	config := p.Config
	file := p.Paths.Composer
	if global {
		globalConfig, err := p.globalConfig()
		if err != nil || globalConfig == nil {
			return err
		}
		home, err := globalConfig.Get("home", 0)
		if err != nil {
			return err
		}
		config, file = globalConfig, phpjson.ToString(home)+"/config.json"
	}
	current, err := config.Get("allow-plugins", 0)
	if err != nil {
		return err
	}
	list, ok := current.(*phpjson.Array)
	if !ok {
		return nil
	}
	list = list.Clone()
	list.SetString(name, allow)
	if sorted, _ := config.Get("sort-packages", 0); phpjson.Truthy(sorted) {
		list = phpsort.KSort(list)
	}
	if global && !jsonfile.New(file).Exists() {
		if err := os.MkdirAll(filepath.Dir(file), 0o777); err != nil { // #nosec G301 -- Composer's mode; the umask applies.
			return err
		}
		if err := os.WriteFile(file, []byte("{\n    \"config\": {}\n}\n"), 0o600); err != nil {
			return err
		}
	}
	if err := jsonfile.NewConfigSource(jsonfile.New(file), false).AddConfigSetting("allow-plugins", list); err != nil {
		return err
	}
	merged := phpjson.NewArray()
	settings := phpjson.NewArray()
	settings.SetString("allow-plugins", list)
	merged.SetString("config", settings)
	return config.Merge(merged, file)
}
