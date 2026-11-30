package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// rule validates and normalizes the value of one setting: validate reports whether the value is accepted.
type rule struct {
	validate  func(string) bool
	normalize func(string) any
}

// multiRule validates the values of a list setting: validate returns "" or the reason they are rejected.
type multiRule struct {
	validate func([]string) string
}

func oneOf(options ...string) func(string) bool {
	return func(v string) bool { return slices.Contains(options, v) }
}

var (
	isBoolean = oneOf("true", "false", "1", "0")
	isAudit   = oneOf("ignore", "report", "fail")
	isScope   = oneOf("update", "install", "all")
)

func normalizeBool(v string) any {
	return v != "false" && v != "" && v != "0"
}

func keep(v string) any {
	return v
}

func nullable(v string) any {
	if v == "null" {
		return nil
	}
	return v
}

// keepOr returns kept unchanged when the value is one of them, and its boolean otherwise.
func keepOr(kept ...string) func(string) any {
	return func(v string) any {
		if slices.Contains(kept, v) {
			return v
		}
		return normalizeBool(v)
	}
}

func anyString(string) bool { return true }

var booleanRule = rule{isBoolean, normalizeBool}

// uniqueConfigValues are the config settings that take one value.
var uniqueConfigValues = map[string]rule{
	"process-timeout":             {isNumeric, phpIntval},
	"use-include-path":            booleanRule,
	"use-github-api":              booleanRule,
	"preferred-install":           {oneOf("auto", "source", "dist"), keep},
	"gitlab-protocol":             {oneOf("git", "http", "https"), keep},
	"store-auths":                 {oneOf("true", "false", "prompt"), keepOr("prompt")},
	"notify-on-install":           booleanRule,
	"vendor-dir":                  {anyString, keep},
	"bin-dir":                     {anyString, keep},
	"archive-dir":                 {anyString, keep},
	"archive-format":              {anyString, keep},
	"data-dir":                    {anyString, keep},
	"cache-dir":                   {anyString, keep},
	"cache-files-dir":             {anyString, keep},
	"cache-repo-dir":              {anyString, keep},
	"cache-vcs-dir":               {anyString, keep},
	"cache-ttl":                   {isNumeric, phpIntval},
	"cache-files-ttl":             {isNumeric, phpIntval},
	"cache-files-maxsize":         {composerconfig.MaxSizePattern.MatchString, keep},
	"bin-compat":                  {oneOf("auto", "full", "proxy", "symlink"), keep},
	"discard-changes":             {oneOf("stash", "true", "false", "1", "0"), keepOr("stash")},
	"autoloader-suffix":           {anyString, nullable},
	"sort-packages":               booleanRule,
	"optimize-autoloader":         booleanRule,
	"strict-psr-autoloader":       booleanRule,
	"classmap-authoritative":      booleanRule,
	"apcu-autoloader":             booleanRule,
	"prepend-autoloader":          booleanRule,
	"update-with-minimal-changes": booleanRule,
	"disable-tls":                 booleanRule,
	"secure-http":                 booleanRule,
	"source-fallback":             booleanRule,
	"bump-after-update":           {oneOf("dev", "no-dev", "true", "false", "1", "0"), keepOr("dev", "no-dev")},
	"cafile":                      {func(v string) bool { return fsutil.Exists(v) && fsutil.IsReadable(v) }, nullable},
	"capath":                      {func(v string) bool { return fsutil.IsDir(v) && fsutil.IsReadable(v) }, nullable},
	"github-expose-hostname":      booleanRule,
	"htaccess-protect":            booleanRule,
	"lock":                        booleanRule,
	"allow-plugins":               booleanRule,
	"platform-check":              {oneOf("php-only", "true", "false", "1", "0"), keepOr("php-only")},
	"use-parent-dir":              {oneOf("true", "false", "prompt"), keepOr("prompt")},
	"audit.abandoned":             {isAudit, keep},
	"audit.ignore-unreachable":    booleanRule,
	"audit.block-insecure":        booleanRule,
	"audit.block-abandoned":       booleanRule,
	"policy.advisories.block":     booleanRule,
	"policy.advisories.audit":     {isAudit, keep},
	"policy.malware.block":        booleanRule,
	"policy.malware.block-scope":  {isScope, keep},
	"policy.malware.audit":        {isAudit, keep},
	"policy.abandoned.block":      booleanRule,
	"policy.abandoned.audit":      {isAudit, keep},
	"policy.cooldown.block":       booleanRule,
	"policy.cooldown.audit":       {isAudit, keep},
	"policy.cooldown.period":      {validCooldown, normalizeCooldown},
	"policy.ignore-unreachable":   booleanRule,
}

func listOf(allowed []string, message string) multiRule {
	return multiRule{func(values []string) string {
		for _, v := range values {
			if !slices.Contains(allowed, v) {
				return message
			}
		}
		return ""
	}}
}

var anyList = multiRule{func([]string) string { return "" }}

// multiConfigValues are the config settings that take a list of values.
var multiConfigValues = map[string]multiRule{
	"github-protocols":                  listOf([]string{"git", "https", "ssh"}, "valid protocols include: git, https, ssh"),
	"github-domains":                    anyList,
	"gitlab-domains":                    anyList,
	"audit.ignore-severity":             listOf([]string{"low", "medium", "high", "critical"}, "valid severities include: low, medium, high, critical"),
	"policy.advisories.ignore-severity": listOf([]string{"low", "medium", "high", "critical"}, "valid severities include: low, medium, high, critical"),
	"policy.malware.ignore-source":      anyList,
}

// uniqueProperties are the composer.json properties that take one value.
var uniqueProperties = map[string]rule{
	"name":              {anyString, keep},
	"type":              {anyString, keep},
	"description":       {anyString, keep},
	"homepage":          {anyString, keep},
	"version":           {anyString, keep},
	"minimum-stability": {anyString, keep}, // Only marks the key: set validates it before these rules apply.
	"prefer-stable":     booleanRule,
}

var multiProperties = map[string]multiRule{"keywords": anyList, "license": anyList}

var (
	builtinPolicyLists    = []string{"advisories", "abandoned", "malware", "cooldown"}
	nonCustomPolicyKeys   = append(slices.Clone(builtinPolicyLists), "ignore-unreachable")
	ignoreUnreachableUses = []string{"audit", "install", "update"}
	policyJSONMergeKeys   = []string{"policy.advisories.ignore-id", "policy.advisories.ignore", "policy.abandoned.ignore", "policy.malware.ignore", "policy.cooldown.ignore"}
	customPolicyIgnore    = lazyregexp.New(`^policy\.([^.]+)\.ignore$`)
	policyList            = lazyregexp.New(`^policy\.([^.]+)$`)
	policyListSetting     = lazyregexp.New(`^policy\.([^.]+)\.(block|block-scope|audit)$`)
	policySources         = lazyregexp.New(`^policy\.([^.]+)\.sources$`)
	allowPluginsKey       = lazyregexp.New(`^allow-plugins\.([a-zA-Z0-9/*-]+)`)
	repositorySetting     = lazyregexp.New(`^repos?(?:itories)?\.(.+)`)
	authSetting           = lazyregexp.New(`^(bitbucket-oauth|github-oauth|gitlab-oauth|gitlab-token|http-basic|custom-headers|bearer|forgejo-token)\.(.+)`)
	headerFormat          = lazyregexp.New(`^[^:]+:[ \t\n\r\v\f]*.+\n?$`)
	cooldownUnits         = lazyregexp.New(`^(\d+)[ \t\n\r\v\f]*(second|minute|hour|day|week)s?$`)
	digitsOnly            = lazyregexp.New(`^\d+$`)
)

// reservedPolicyName is PolicyConfig::getFutureReservedListNameError.
func reservedPolicyName(name string) error {
	if strings.HasPrefix(name, "ignore") {
		return ui.Failure(fmt.Sprintf(`Invalid dependency policy name: "%s" starts with reserved prefix "ignore".`, name), ui.Escape(name+" starts with ignore"), "Policy names can't start with ignore. Pick another name.").Err()
	}
	if slices.Contains([]string{"package", "packages", "license", "licence", "licenses", "licences", "support", "maintenance", "security", "minimum-release-age"}, name) {
		return ui.Failure(fmt.Sprintf(`Invalid dependency policy name: "%s" is reserved for future use.`, name), ui.Escape(name+" is a reserved name"), "Pick another policy name.").Err()
	}
	return nil
}

// validCooldown accepts what CooldownPolicyConfig::parseDuration parses, plus "null" and "".
func validCooldown(v string) bool {
	if v == "null" || v == "" || v == "0" || digitsOnly.MatchString(v) {
		return true
	}
	return !isNumeric(v) && cooldownUnits.MatchString(v)
}

func normalizeCooldown(v string) any {
	if v == "null" || v == "" {
		return nil
	}
	if isNumeric(v) {
		return phpIntval(v)
	}
	return v
}

// phpIntval is intval() of a setting value.
func phpIntval(v string) any {
	return phpjson.ToInt(v)
}

func (cmd *configCommand) set(key string, values []string) error {
	in := cmd.c.Input
	unset := in.OptionBool("unset")
	if unset && (key == "audit" || key == "policy" || strings.HasPrefix(key, "policy.")) {
		return cmd.configSource.RemoveConfigSetting(key)
	}

	customIgnore := customPolicyIgnore.FindStringSubmatch(key)
	if customIgnore != nil && slices.Contains(nonCustomPolicyKeys, customIgnore[1]) {
		customIgnore = nil
	}
	if slices.Contains(policyJSONMergeKeys, key) || customIgnore != nil {
		if customIgnore != nil {
			if err := reservedPolicyName(customIgnore[1]); err != nil {
				return err
			}
		}
		value, err := cmd.jsonValue(key, values, "Expected an array or object for "+key)
		if err != nil {
			return err
		}
		if in.OptionBool("merge") {
			current, err := cmd.currentConfig(strings.Split(key, ".")...)
			if err != nil {
				return err
			}
			if value, err = mergeLists(key, current, value); err != nil {
				return err
			}
		}
		return cmd.configSource.AddConfigSetting(key, value)
	}

	if key == "policy.ignore-unreachable" {
		if in.OptionBool("json") {
			value, err := cmd.jsonValue(key, values, "Expected a boolean or array for "+key)
			if err != nil {
				return err
			}
			for _, v := range value.(*phpjson.Array).Values() {
				if s, ok := v.(string); !ok || !slices.Contains(ignoreUnreachableUses, s) {
					return ui.Failure("valid values for "+key+" include: "+strings.Join(ignoreUnreachableUses, ", "), ui.Escape("Invalid value for "+key), ui.Escape("Use one of: "+strings.Join(ignoreUnreachableUses, ", ")+".")).Err()
				}
			}
			return cmd.configSource.AddConfigSetting(key, value)
		}
		if len(values) > 0 && slices.Contains(ignoreUnreachableUses, values[0]) {
			for _, v := range values {
				if !slices.Contains(ignoreUnreachableUses, v) {
					return ui.Failure("valid values for "+key+" include: "+strings.Join(ignoreUnreachableUses, ", "), ui.Escape("Invalid value for "+key), ui.Escape("Use one of: "+strings.Join(ignoreUnreachableUses, ", ")+".")).Err()
				}
			}
			return cmd.configSource.AddConfigSetting(key, stringList(values))
		}
	}

	if m := policyList.FindStringSubmatch(key); m != nil && m[1] != "ignore-unreachable" {
		if err := reservedPolicyName(m[1]); err != nil {
			return err
		}
		if !isBoolean(values[0]) {
			return ui.Failure(fmt.Sprintf(`"%s" is an invalid value for %s, expected a boolean`, values[0], key), ui.Escape(key+" takes true or false"), ui.Escape(`Pico got "`+values[0]+`".`)).Err()
		}
		return cmd.configSource.AddConfigSetting(key, normalizeBool(values[0]))
	}
	if m := policyListSetting.FindStringSubmatch(key); m != nil && !slices.Contains(nonCustomPolicyKeys, m[1]) {
		if err := reservedPolicyName(m[1]); err != nil {
			return err
		}
		switch m[2] {
		case "block":
			if !isBoolean(values[0]) {
				return ui.Failure(fmt.Sprintf(`"%s" is an invalid value for %s, expected a boolean`, values[0], key), ui.Escape(key+" takes true or false"), ui.Escape(`Pico got "`+values[0]+`".`)).Err()
			}
			return cmd.configSource.AddConfigSetting(key, normalizeBool(values[0]))
		case "block-scope":
			if !isScope(values[0]) {
				return ui.Failure(fmt.Sprintf(`"%s" is an invalid value for %s, must be one of: all, update, install`, values[0], key), ui.Escape(key+" takes all, update or install"), ui.Escape(`Pico got "`+values[0]+`".`)).Err()
			}
		default:
			if !isAudit(values[0]) {
				return ui.Failure(fmt.Sprintf(`"%s" is an invalid value for %s, must be one of: ignore, report, fail`, values[0], key), ui.Escape(key+" takes ignore, report or fail"), ui.Escape(`Pico got "`+values[0]+`".`)).Err()
			}
		}
		return cmd.configSource.AddConfigSetting(key, values[0])
	}
	if m := policySources.FindStringSubmatch(key); m != nil {
		return ui.Failure(fmt.Sprintf("Setting dependency policy sources is not supported by `pico config`. Use `pico policy add-source %s url <https-url>` instead.", m[1]), "config can't set policy sources", "The policy command manages them.").Err()
	}

	_, isUnique := uniqueConfigValues[key]
	_, isMulti := multiConfigValues[key]
	if unset && (isUnique || isMulti) {
		if key == "disable-tls" {
			if disabled, _ := cmd.config.Get("disable-tls", 0); disabled == true {
				cmd.c.IO.WriteError("<info>You are now running Pico with SSL/TLS protection enabled.</info>")
			}
		}
		return cmd.configSource.RemoveConfigSetting(key)
	}
	if isUnique {
		return cmd.handleSingleValue(key, uniqueConfigValues[key], values, cmd.configSource.AddConfigSetting)
	}
	if isMulti {
		return cmd.handleMultiValue(key, multiConfigValues[key], values, cmd.configSource.AddConfigSetting)
	}
	if strings.HasPrefix(key, "preferred-install.") && len(key) > len("preferred-install.") {
		if unset {
			return cmd.configSource.RemoveConfigSetting(key)
		}
		if !uniqueConfigValues["preferred-install"].validate(values[0]) {
			return ui.Failure("Invalid value for "+key+". Should be one of: auto, source, or dist", ui.Escape(key+" takes auto, source or dist")).Err()
		}
		return cmd.configSource.AddConfigSetting(key, values[0])
	}
	if allowPluginsKey.MatchString(key) {
		if unset {
			return cmd.configSource.RemoveConfigSetting(key)
		}
		if !isBoolean(values[0]) {
			return ui.Failure(fmt.Sprintf(`"%s" is an invalid value`, values[0]), ui.Escape(key+" takes true or false"), ui.Escape(`Pico got "`+values[0]+`".`)).Err()
		}
		return cmd.configSource.AddConfigSetting(key, normalizeBool(values[0]))
	}

	return cmd.setProperty(key, values)
}

// setProperty handles the composer.json properties, repositories, extra, suggest, platform, audit, auth
// and scripts settings.
func (cmd *configCommand) setProperty(key string, values []string) error {
	in := cmd.c.Input
	unset := in.OptionBool("unset")
	_, isUnique := uniqueProperties[key]
	_, isMulti := multiProperties[key]
	if cmd.global() && (isUnique || isMulti || strings.HasPrefix(key, "extra.")) {
		return ui.Failure("The "+key+" property can not be set in the global config.json file. Use `pico global config` to apply changes to the global composer.json", ui.Escape(key+" can't go in the global config"), "It belongs in a project's "+ui.Escape(ui.ManifestName())+".").Err()
	}
	if unset && (isUnique || isMulti) {
		return cmd.configSource.RemoveProperty(key)
	}
	if key == "minimum-stability" {
		if len(values) != 1 {
			return ui.Failure("You can only pass one value. Example: pico config process-timeout 300", "Pass one value").WithTry(ui.Escape("pico config " + key + " <value>")).Err()
		}
		stability := strings.ToLower(values[0])
		if !slices.Contains([]string{"stable", "rc", "beta", "alpha", "dev"}, stability) {
			return ui.Failure(`Invalid stability string "`+stability+`", expected one of stable, RC, beta, alpha or dev`, ui.Escape("Unknown stability "+stability), "Use stable, RC, beta, alpha or dev.").Err()
		}
		if stability == "rc" {
			stability = "RC"
		}
		return cmd.configSource.AddProperty(key, stability)
	}
	if isUnique {
		return cmd.handleSingleValue(key, uniqueProperties[key], values, cmd.configSource.AddProperty)
	}
	if isMulti {
		return cmd.handleMultiValue(key, multiProperties[key], values, cmd.configSource.AddProperty)
	}
	if m := repositorySetting.FindStringSubmatch(key); m != nil {
		return cmd.setRepository(m[1], values)
	}
	if strings.HasPrefix(key, "extra.") && len(key) > len("extra.") {
		return cmd.setExtra(key, values)
	}
	if strings.HasPrefix(key, "suggest.") && len(key) > len("suggest.") {
		if unset {
			return cmd.configSource.RemoveProperty(key)
		}
		return cmd.configSource.AddProperty(key, strings.Join(values, " "))
	}
	if (key == "suggest" || key == "extra") && unset {
		return cmd.configSource.RemoveProperty(key)
	}
	if strings.HasPrefix(key, "platform.") && len(key) > len("platform.") {
		if unset {
			return cmd.configSource.RemoveConfigSetting(key)
		}
		var value any = values[0]
		if values[0] == "false" {
			value = false
		}
		return cmd.configSource.AddConfigSetting(key, value)
	}
	if key == "platform" && unset {
		return cmd.configSource.RemoveConfigSetting(key)
	}
	if key == "audit.ignore" || key == "audit.ignore-abandoned" {
		if unset {
			return cmd.configSource.RemoveConfigSetting(key)
		}
		value, err := cmd.jsonValue(key, values, "Expected an array or object for "+key)
		if err != nil {
			return err
		}
		if in.OptionBool("merge") {
			current, err := cmd.currentConfig("audit", strings.TrimPrefix(key, "audit."))
			if err != nil {
				return err
			}
			if value, err = mergeLists(key, current, value); err != nil {
				return err
			}
		}
		return cmd.configSource.AddConfigSetting(key, value)
	}
	if m := authSetting.FindStringSubmatch(key); m != nil {
		return cmd.setAuth(m[1], m[1]+"."+m[2], values)
	}
	if strings.HasPrefix(key, "scripts.") && len(key) > len("scripts.") {
		if unset {
			return cmd.configSource.RemoveProperty(key)
		}
		if len(values) > 1 {
			return cmd.configSource.AddProperty(key, stringList(values))
		}
		return cmd.configSource.AddProperty(key, values[0])
	}
	if unset {
		return cmd.configSource.RemoveProperty(key)
	}
	return ui.Failure("Setting "+key+" does not exist or is not supported by this command", ui.Escape("There's no "+key+" setting")).WithTry("pico config --list").Err()
}

func (cmd *configCommand) setRepository(name string, values []string) error {
	in := cmd.c.Input
	if in.OptionBool("unset") {
		return cmd.configSource.RemoveRepository(name)
	}
	appendRepo := in.OptionBool("append")
	switch len(values) {
	case 2:
		repo := phpjson.NewArray()
		repo.SetString("type", values[0])
		repo.SetString("url", values[1])
		return cmd.configSource.AddRepository(name, repo, appendRepo)
	case 1:
		lower := strings.ToLower(values[0])
		if !isBoolean(lower) {
			value, err := jsonfile.ParseJSON(values[0], "")
			if err != nil {
				return err
			}
			return cmd.configSource.AddRepository(name, value, appendRepo)
		}
		if normalizeBool(lower) == false {
			return cmd.configSource.AddRepository(name, false, appendRepo)
		}
	}
	return ui.Failure("You must pass the type and a url. Example: pico config repositories.foo vcs https://bar.com", "Pass a type and a URL").WithTry("pico config repositories.foo vcs https://bar.com").Err()
}

func (cmd *configCommand) setExtra(key string, values []string) error {
	in := cmd.c.Input
	if in.OptionBool("unset") {
		return cmd.configSource.RemoveProperty(key)
	}
	var value any = values[0]
	if in.OptionBool("json") {
		parsed, err := jsonfile.ParseJSON(values[0], "")
		if err != nil {
			return err
		}
		value = parsed
		if in.OptionBool("merge") {
			data, err := cmd.configFile.Read()
			if err != nil {
				return err
			}
			current := data
			for bit := range strings.SplitSeq(key, ".") {
				current = phpjson.Path(current, bit)
			}
			currentArray, currentOK := current.(*phpjson.Array)
			valueArray, valueOK := value.(*phpjson.Array)
			if currentOK && valueOK {
				if currentArray.IsList() && valueArray.IsList() {
					value = phpjson.Merge(currentArray.ToArray(), valueArray.ToArray())
				} else {
					value = phpjson.Union(valueArray, currentArray)
				}
			}
		}
	}
	return cmd.configSource.AddProperty(key, value)
}

func (cmd *configCommand) setAuth(kind, key string, values []string) error {
	if cmd.c.Input.OptionBool("unset") {
		if err := cmd.authSource.RemoveConfigSetting(key); err != nil {
			return err
		}
		return cmd.configSource.RemoveConfigSetting(key)
	}
	pair := func(first, second string) *phpjson.Array {
		a := phpjson.NewArray()
		a.SetString(first, values[0])
		a.SetString(second, values[1])
		return a
	}
	var value any
	switch {
	case kind == "bitbucket-oauth":
		if len(values) != 2 {
			return ui.Failure(fmt.Sprintf("Expected two arguments (consumer-key, consumer-secret), got %d", len(values)), "Pass a consumer key and a consumer secret", fmt.Sprintf("Pico got %d values.", len(values))).Err()
		}
		value = pair("consumer-key", "consumer-secret")
	case kind == "gitlab-token" && len(values) == 2:
		value = pair("username", "token")
	case kind == "github-oauth" || kind == "gitlab-oauth" || kind == "gitlab-token" || kind == "bearer":
		if len(values) != 1 {
			return ui.Failure("Too many arguments, expected only one token", "Pass one token").Err()
		}
		value = values[0]
	case kind == "http-basic":
		if len(values) != 2 {
			return ui.Failure(fmt.Sprintf("Expected two arguments (username, password), got %d", len(values)), "Pass a username and a password", fmt.Sprintf("Pico got %d values.", len(values))).Err()
		}
		value = pair("username", "password")
	case kind == "custom-headers":
		if len(values) == 0 {
			return ui.Failure("Expected at least one argument (header), got none", "Pass at least one header").Err()
		}
		for _, header := range values {
			if !headerFormat.MatchString(header) {
				return ui.Failure(`Header "`+header+`" is not in "Header-Name: Header-Value" format`, "Header format is wrong", ui.Escape(header+" should look like Header-Name: Header-Value.")).Err()
			}
		}
		value = stringList(values)
	case kind == "forgejo-token":
		if len(values) != 2 {
			return ui.Failure(fmt.Sprintf("Expected two arguments (username, access token), got %d", len(values)), "Pass a username and an access token", fmt.Sprintf("Pico got %d values.", len(values))).Err()
		}
		value = pair("username", "token")
	}
	if err := cmd.configSource.RemoveConfigSetting(key); err != nil {
		return err
	}
	return cmd.authSource.AddConfigSetting(key, value)
}

func (cmd *configCommand) handleSingleValue(key string, r rule, values []string, apply func(string, any) error) error {
	if len(values) != 1 {
		return ui.Failure("You can only pass one value. Example: pico config process-timeout 300", "Pass one value").WithTry(ui.Escape("pico config " + key + " <value>")).Err()
	}
	if !r.validate(values[0]) {
		return ui.Failure(fmt.Sprintf(`"%s" is an invalid value`, values[0]), ui.Escape("Invalid value for "+key), ui.Escape(`Pico got "`+values[0]+`".`)).Err()
	}
	value := r.normalize(values[0])
	if key == "disable-tls" {
		disabled, _ := cmd.config.Get("disable-tls", 0)
		if value == false && disabled == true {
			cmd.c.IO.WriteError("<info>You are now running Pico with SSL/TLS protection enabled.</info>")
		} else if value == true && disabled != true {
			cmd.c.IO.Notify(ui.Normal, ui.Warning("<warning>You are now running Pico with SSL/TLS protection disabled.</warning>",
				"TLS is off", "Downloads are no longer protected against tampering.").WithTry("pico config --unset disable-tls"))
		}
	}
	return apply(key, value)
}

func (cmd *configCommand) handleMultiValue(key string, r multiRule, values []string, apply func(string, any) error) error {
	if reason := r.validate(values); reason != "" {
		return ui.Failure(fmt.Sprintf("%s is an invalid value (%s)", phpjson.MustEncode(stringList(values), 0), reason), ui.Escape("Invalid value for "+key), ui.Escape(reason)).Err()
	}
	return apply(key, stringList(values))
}

// jsonValue returns the values as a list, or with --json the first value decoded, which must be an array
// or object.
func (cmd *configCommand) jsonValue(key string, values []string, notArray string) (any, error) {
	if !cmd.c.Input.OptionBool("json") {
		return stringList(values), nil
	}
	value, err := jsonfile.ParseJSON(values[0], "")
	if err != nil {
		return nil, err
	}
	if _, ok := value.(*phpjson.Array); !ok {
		return nil, errors.New(notArray)
	}
	return value, nil
}

// currentConfig returns the value under config.<path> in the edited file, or nil.
func (cmd *configCommand) currentConfig(path ...string) (any, error) {
	data, err := cmd.configFile.Read()
	if err != nil {
		return nil, err
	}
	current := phpjson.Path(data, "config")
	for _, bit := range path {
		a, ok := current.(*phpjson.Array)
		if !ok || !a.Isset(bit) {
			return nil, nil
		}
		current, _ = a.GetString(bit)
	}
	return current, nil
}

// mergeLists merges two lists, or adds an object's new keys, for --merge.
func mergeLists(key string, current, value any) (any, error) {
	currentArray, currentOK := current.(*phpjson.Array)
	valueArray, valueOK := value.(*phpjson.Array)
	if !currentOK || !valueOK {
		return value, nil
	}
	switch {
	case currentArray.IsList() && valueArray.IsList():
		return phpjson.Merge(currentArray.ToArray(), valueArray.ToArray()), nil
	case !currentArray.IsList() && !valueArray.IsList():
		return phpjson.Union(valueArray, currentArray), nil
	}
	return nil, ui.Failure("Cannot merge array and object for "+key, ui.Escape("Can't merge "+key), "One side is a list and the other an object.").Err()
}

func stringList(values []string) *phpjson.Array {
	list := phpjson.NewArray()
	for _, v := range values {
		list.Append(v)
	}
	return list
}
