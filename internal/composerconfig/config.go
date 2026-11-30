package composerconfig

import (
	"errors"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Sources of config values besides file paths and environment variable names.
const (
	SourceDefault = "default"
	SourceCommand = "command"
	SourceUnknown = "unknown"
)

// RelativePaths makes Get return directories without the base directory prepended.
const RelativePaths = 1

var authKeys = []string{"bitbucket-oauth", "github-oauth", "gitlab-oauth", "gitlab-token", "http-basic", "bearer", "custom-headers", "client-certificate", "forgejo-token"}

// policyNonListKeys is PolicyConfig::NON_LIST_KEYS.
var policyNonListKeys = []string{"ignore-unreachable"}

var audits = []string{"ignore", "report", "fail"}

// Config is Composer\Config: merged settings, repositories, and where each value came from.
type Config struct {
	env          Env
	useEnv       bool
	baseDir      string
	values       *phpjson.Array
	repositories *phpjson.Array
	sources      map[string]string
	layers       []Layer

	Source          *jsonfile.ConfigSource
	AuthSource      *jsonfile.ConfigSource
	LocalAuthSource *jsonfile.ConfigSource
}

// New returns the defaults. With useEnv, Get applies COMPOSER_* overrides read from env.
func New(env Env, useEnv bool, baseDir string) *Config {
	c := &Config{env: env, useEnv: useEnv, baseDir: baseDir, values: defaults(), repositories: defaultRepositories(), sources: map[string]string{}}
	for i, k := range c.values.Keys() {
		c.setSource(c.values.Values()[i], k.String(), SourceDefault)
	}
	for i, k := range c.repositories.Keys() {
		c.setSource(c.repositories.Values()[i], "repositories."+k.String(), SourceDefault)
	}
	return c
}

func defaults() *phpjson.Array {
	a := phpjson.NewArray()
	set := func(key string, value any) { a.SetString(key, value) }
	set("process-timeout", int64(300))
	set("use-include-path", false)
	set("allow-plugins", phpjson.NewArray())
	set("use-parent-dir", "prompt")
	set("preferred-install", "dist")
	audit := phpjson.NewArray()
	audit.SetString("ignore", phpjson.NewArray())
	audit.SetString("abandoned", "fail")
	set("audit", audit)
	set("policy", true)
	set("notify-on-install", true)
	set("github-protocols", phpjson.List("https", "ssh", "git"))
	set("gitlab-protocol", nil)
	set("vendor-dir", "vendor")
	set("bin-dir", "{$vendor-dir}/bin")
	set("cache-dir", "{$home}/cache")
	set("data-dir", "{$home}")
	set("cache-files-dir", "{$cache-dir}/files")
	set("cache-repo-dir", "{$cache-dir}/repo")
	set("cache-vcs-dir", "{$cache-dir}/vcs")
	set("cache-ttl", int64(15552000))
	set("cache-files-ttl", nil)
	set("cache-files-maxsize", "300MiB")
	set("cache-read-only", false)
	set("bin-compat", "auto")
	set("discard-changes", false)
	set("autoloader-suffix", nil)
	set("sort-packages", false)
	set("optimize-autoloader", false)
	set("strict-psr-autoloader", false)
	set("classmap-authoritative", false)
	set("apcu-autoloader", false)
	set("prepend-autoloader", true)
	set("update-with-minimal-changes", false)
	set("github-domains", phpjson.List("github.com"))
	set("bitbucket-expose-hostname", true)
	set("disable-tls", false)
	set("secure-http", true)
	set("secure-svn-domains", phpjson.NewArray())
	set("cafile", nil)
	set("capath", nil)
	set("github-expose-hostname", true)
	set("gitlab-domains", phpjson.List("gitlab.com"))
	set("store-auths", "prompt")
	set("platform", phpjson.NewArray())
	set("archive-format", "tar")
	set("archive-dir", ".")
	set("htaccess-protect", true)
	set("use-github-api", true)
	set("lock", true)
	set("platform-check", "php-only")
	for _, key := range []string{"bitbucket-oauth", "github-oauth", "gitlab-oauth", "gitlab-token", "http-basic", "bearer", "custom-headers"} {
		set(key, phpjson.NewArray())
	}
	set("bump-after-update", false)
	set("allow-missing-requirements", false)
	set("client-certificate", phpjson.NewArray())
	set("forgejo-domains", phpjson.List("codeberg.org"))
	set("forgejo-token", phpjson.NewArray())
	set("source-fallback", false)
	return a
}

func defaultRepositories() *phpjson.Array {
	packagist := phpjson.NewArray()
	packagist.SetString("type", "composer")
	packagist.SetString("url", "https://repo.packagist.org")
	repos := phpjson.NewArray()
	repos.SetString("packagist.org", packagist)
	return repos
}

// SetBaseDir changes the directory relative paths resolve against. Empty means none.
func (c *Config) SetBaseDir(dir string) {
	c.baseDir = dir
}

// Repositories returns the merged repositories.
func (c *Config) Repositories() *phpjson.Array {
	return c.repositories
}

// Has reports whether key is set, as array_key_exists does.
func (c *Config) Has(key string) bool {
	return c.values.Has(key)
}

// Raw returns the repositories and settings without processing.
func (c *Config) Raw() *phpjson.Array {
	out := phpjson.NewArray()
	out.SetString("repositories", c.repositories.Clone())
	out.SetString("config", c.values.Clone())
	return out
}

// WithSettings is a copy of c that holds settings instead of its own, as a Config a plugin built holds.
func (c *Config) WithSettings(settings *phpjson.Array) *Config {
	copied := *c
	copied.values = settings
	return &copied
}

// All returns the repositories and every setting as Get resolves it.
func (c *Config) All(flags int) (*phpjson.Array, error) {
	out := phpjson.NewArray()
	out.SetString("repositories", c.repositories.Clone())
	resolved := phpjson.NewArray()
	for _, k := range slices.Clone(c.values.Keys()) {
		v, err := c.Get(k.String(), flags)
		if err != nil {
			return nil, err
		}
		resolved.Set(k, v)
	}
	out.SetString("config", resolved)
	return out, nil
}

// SourceOf returns where the value of key came from.
func (c *Config) SourceOf(key string) (string, error) {
	if _, err := c.Get(key, 0); err != nil {
		return "", err
	}
	if source, ok := c.sources[key]; ok {
		return source, nil
	}
	return SourceUnknown, nil
}

func (c *Config) setSource(value any, path, source string) {
	c.sources[path] = source
	if a, ok := value.(*phpjson.Array); ok {
		for i, k := range a.Keys() {
			c.setSource(a.Values()[i], path+"."+k.String(), source)
		}
	}
}

func (c *Config) composerEnv(name string) (string, bool) {
	if !c.useEnv {
		return "", false
	}
	return c.env.Get(name)
}

func envName(key string) string {
	return "COMPOSER_" + strings.ToUpper(strings.ReplaceAll(key, "-", "_"))
}

func cloneValue(v any) any {
	if a, ok := v.(*phpjson.Array); ok {
		return a.Clone()
	}
	return v
}

// Layer is one Merge: the config and repositories it added, and their source.
type Layer struct {
	Source string
	Data   *phpjson.Array
}

// Layers are the merges since New, in order. Replaying them in Composer's Config rebuilds this one.
func (c *Config) Layers() []Layer {
	return slices.Clone(c.layers)
}

// Merge adds a decoded composer.json or config.json, as Config::merge does.
func (c *Config) Merge(data any, source string) error {
	root, _ := data.(*phpjson.Array)
	c.layers = append(c.layers, Layer{Source: source, Data: mergedParts(root)})
	if settings, ok := phpjson.Path(root, "config").(*phpjson.Array); ok && settings.Len() > 0 {
		for i, k := range slices.Clone(settings.Keys()) {
			if err := c.mergeSetting(k, cloneValue(settings.Values()[i]), source); err != nil {
				return err
			}
		}
	}
	if repos, ok := phpjson.Path(root, "repositories").(*phpjson.Array); ok && repos.Len() > 0 {
		c.mergeRepositories(repos, source)
	}
	return nil
}

// mergedParts is the part of data Merge reads.
func mergedParts(root *phpjson.Array) *phpjson.Array {
	parts := phpjson.NewArray()
	for _, key := range []string{"config", "repositories"} {
		if value, ok := root.GetString(key); ok {
			parts.SetString(key, cloneValue(value))
		}
	}
	return parts
}

func (c *Config) mergeSetting(k phpjson.Key, val any, source string) error {
	key := k.String()
	current, isset := c.values.Get(k)
	isset = isset && current != nil
	currentArray, currentIsArray := current.(*phpjson.Array)
	valArray, valIsArray := val.(*phpjson.Array)
	switch {
	case !k.IsInt() && slices.Contains(authKeys, key) && isset:
		merged, err := arrayMerge(key, current, val)
		if err != nil {
			return err
		}
		c.values.Set(k, merged)
	case key == "allow-plugins" && isset && currentIsArray && valIsArray:
		c.values.Set(k, phpjson.Merge(valArray, currentArray, valArray))
	case (key == "gitlab-domains" || key == "github-domains") && isset:
		merged, err := arrayMerge(key, current, val)
		if err != nil {
			return err
		}
		c.values.Set(k, phpjson.Unique(merged))
	case key == "preferred-install" && isset:
		val = c.mergePreferredInstall(k, current, val, source)
	case key == "audit":
		return c.mergeAudit(k, val, source)
	case key == "policy":
		c.mergePolicy(k, val)
	default:
		c.values.Set(k, val)
	}
	c.setSource(val, key, source)
	return nil
}

// mergePreferredInstall merges per-package install methods and returns the value as Composer records its
// source.
func (c *Config) mergePreferredInstall(k phpjson.Key, current, val any, source string) any {
	_, currentIsArray := current.(*phpjson.Array)
	_, valIsArray := val.(*phpjson.Array)
	if !currentIsArray && !valIsArray {
		c.values.Set(k, val)
		return val
	}
	if s, ok := val.(string); ok {
		val = wildcard(s)
	}
	if s, ok := current.(string); ok {
		current = wildcard(s)
		c.sources[k.String()+"*"] = source
	}
	merged, _ := arrayMerge(k.String(), current, val)
	if star, ok := merged.GetString("*"); ok && star != nil {
		merged.DeleteString("*")
		merged.SetString("*", star)
	}
	c.values.Set(k, merged)
	return val
}

func wildcard(value string) *phpjson.Array {
	a := phpjson.NewArray()
	a.SetString("*", value)
	return a
}

func (c *Config) mergeAudit(k phpjson.Key, val any, source string) error {
	audit, _ := c.values.Get(k)
	ignores := phpjson.Path(audit, "ignore")
	merged, err := arrayMerge(k.String(), audit, val)
	if err != nil {
		return err
	}
	c.values.Set(k, merged)
	c.setSource(val, k.String(), source)
	incoming := phpjson.Path(val, "ignore")
	if incoming == nil {
		incoming = phpjson.NewArray()
	}
	allIgnores, err := arrayMerge(k.String()+".ignore", ignores, incoming)
	if err != nil {
		return err
	}
	merged.SetString("ignore", allIgnores)
	return nil
}

func (c *Config) mergePolicy(k phpjson.Key, val any) {
	if val == true {
		val = phpjson.NewArray()
	}
	if val == false {
		c.values.Set(k, false)
		return
	}
	incoming, ok := val.(*phpjson.Array)
	if !ok {
		return
	}
	currentValue, _ := c.values.Get(k)
	current, ok := currentValue.(*phpjson.Array)
	if ok {
		current = current.Clone()
	} else {
		current = phpjson.NewArray()
	}
	for i, name := range incoming.Keys() {
		listConfig := cloneValue(incoming.Values()[i])
		if !name.IsInt() && slices.Contains(policyNonListKeys, name.String()) {
			current.Set(name, listConfig)
			continue
		}
		if listConfig == true {
			listConfig = phpjson.NewArray()
		}
		existing, _ := current.Get(name)
		if existing == true {
			existing = phpjson.NewArray()
		}
		existingArray, existingIsArray := existing.(*phpjson.Array)
		listArray, listIsArray := listConfig.(*phpjson.Array)
		switch {
		case listConfig == false:
			current.Set(name, false)
		case existing == nil || existing == false:
			current.Set(name, listConfig)
		case existingIsArray && listIsArray:
			merged := phpjson.Merge(existingArray, listArray)
			for _, inner := range []string{"ignore", "ignore-id", "ignore-severity", "ignore-source"} {
				a, aok := phpjson.Path(existingArray, inner).(*phpjson.Array)
				b, bok := phpjson.Path(listArray, inner).(*phpjson.Array)
				if aok && bok {
					merged.SetString(inner, phpjson.Merge(a, b))
				}
			}
			current.Set(name, merged)
		default:
			current.Set(name, listConfig)
		}
	}
	c.values.Set(k, current)
}

// arrayMerge is array_merge of the values of setting key. Where PHP throws a TypeError for a value that is
// not an array, it returns an error that names the setting.
func arrayMerge(key string, values ...any) (*phpjson.Array, error) {
	arrays := make([]*phpjson.Array, len(values))
	for i, v := range values {
		a, ok := v.(*phpjson.Array)
		if !ok {
			return nil, notAnArray(key, v)
		}
		arrays[i] = a.ToArray()
	}
	return phpjson.Merge(arrays...), nil
}

// notAnArray reports a setting whose value must be an array.
func notAnArray(key string, v any) error {
	return errors.New("Invalid value for '" + key + "': expected an array, " + typeName(v) + " given")
}

// typeName is the type PHP names in a TypeError.
func typeName(v any) string {
	switch v := v.(type) {
	case nil:
		return "null"
	case bool:
		if v {
			return "true"
		}
		return "false"
	case int64:
		return "int"
	case float64:
		return "float"
	case string:
		return "string"
	}
	return "array"
}

var packagistURL = lazyregexp.New(`^https?://(?:[a-z0-9-.]+\.)?packagist.org(/|$)`)

func (c *Config) mergeRepositories(repos *phpjson.Array, source string) {
	c.repositories = reversed(c.repositories)
	incoming := reversed(repos)
	for i, name := range incoming.Keys() {
		repository := cloneValue(incoming.Values()[i])
		if repository == false {
			c.disableRepository(name.String())
			continue
		}
		repoArray, isArray := repository.(*phpjson.Array)
		if isArray && repoArray.Len() == 1 && repoArray.Values()[0] == false {
			c.disableRepository(repoArray.Keys()[0].String())
			continue
		}
		if isArray {
			typ, _ := repoArray.GetString("type")
			url, _ := repoArray.GetString("url")
			urlString, urlIsString := url.(string)
			if typ != nil && url != nil && typ == "composer" && urlIsString && packagistURL.MatchString(urlString) {
				c.disableRepository("packagist.org")
			}
		}
		if name.IsInt() {
			if c.repositories.Isset(name.String()) {
				c.repositories.Append(repository)
			} else {
				c.repositories.Set(name, repository)
			}
			c.setSource(repository, "repositories."+c.searchRepository(repository), source)
			continue
		}
		key := name.String()
		if key == "packagist" {
			key = "packagist.org"
		}
		c.repositories.SetString(key, repository)
		c.setSource(repository, "repositories."+key, source)
	}
	c.repositories = reversed(c.repositories)
}

// searchRepository is array_search($repository, $repositories, true), as a string.
func (c *Config) searchRepository(repository any) string {
	for i, k := range c.repositories.Keys() {
		if phpjson.Equal(c.repositories.Values()[i], repository) {
			return k.String()
		}
	}
	return ""
}

func (c *Config) disableRepository(name string) {
	if c.repositories.Has(name) {
		c.repositories.DeleteString(name)
	} else if name == "packagist" {
		c.repositories.DeleteString("packagist.org")
	}
}

// reversed is array_reverse($a, true).
func reversed(a *phpjson.Array) *phpjson.Array {
	out := phpjson.NewArray()
	keys, values := a.Keys(), a.Values()
	for i := len(keys) - 1; i >= 0; i-- {
		out.Set(keys[i], values[i])
	}
	return out
}

// MaxSizePattern matches a cache-files-maxsize value, such as 300MiB.
var MaxSizePattern = lazyregexp.New(`(?i)^[ \t\n\v\f\r]*([0-9.]+)[ \t\n\v\f\r]*(?:([kmg])(?:i?b)?)?[ \t\n\v\f\r]*$`)

// Get returns a resolved setting, as Config::get does.
func (c *Config) Get(key string, flags int) (any, error) {
	switch key {
	case "vendor-dir", "bin-dir", "process-timeout", "data-dir", "cache-dir", "cache-files-dir", "cache-repo-dir", "cache-vcs-dir", "cafile", "capath":
		return c.getPath(key, flags)
	case "cache-read-only", "htaccess-protect":
		var val any
		if env, ok := c.composerEnv(envName(key)); ok {
			val = env
			c.setSource(env, key, envName(key))
		} else {
			val, _ = c.values.GetString(key)
		}
		return val != "false" && phpjson.Truthy(val), nil
	case "disable-tls", "secure-http", "use-github-api", "lock", "source-fallback", "strict-psr-autoloader":
		if key == "secure-http" {
			if disabled, _ := c.Get("disable-tls", 0); disabled == true {
				return false, nil
			}
		}
		val, _ := c.values.GetString(key)
		return val != "false" && phpjson.Truthy(val), nil
	case "cache-ttl":
		val, _ := c.values.GetString(key)
		return max(0, phpjson.ToInt(val)), nil
	case "cache-files-maxsize":
		return c.maxSize(key)
	case "cache-files-ttl":
		if c.values.Isset(key) {
			val, _ := c.values.GetString(key)
			return max(0, phpjson.ToInt(val)), nil
		}
		return c.Get("cache-ttl", 0)
	case "home":
		val, _ := c.values.GetString(key)
		expanded, err := c.env.ExpandPath(phpjson.ToString(val))
		if err != nil {
			return nil, err
		}
		processed, err := c.process(expanded, flags)
		if err != nil {
			return nil, err
		}
		return trimSlashes(phpjson.ToString(processed)), nil
	case "bin-compat":
		return c.binCompat(key)
	case "discard-changes":
		return c.discardChanges(key)
	case "github-protocols":
		return c.githubProtocols()
	case "autoloader-suffix":
		val, _ := c.values.GetString(key)
		if val == "" {
			return nil, nil
		}
		return c.process(val, flags)
	case "audit":
		return c.audit(key)
	case "policy":
		val, _ := c.values.GetString(key)
		enabled, set, err := c.env.Bool("COMPOSER_POLICY")
		if err != nil {
			return nil, err
		}
		if set && !enabled {
			return false, nil
		}
		if set && val == false {
			return true, nil
		}
		return cloneValue(val), nil
	}
	val, ok := c.values.GetString(key)
	if !ok || val == nil {
		return nil, nil
	}
	return c.process(cloneValue(val), flags)
}

func (c *Config) getPath(key string, flags int) (any, error) {
	env, fromEnv := c.composerEnv(envName(key))
	if fromEnv {
		c.setSource(env, key, envName(key))
	}
	if key == "process-timeout" {
		if fromEnv {
			return max(0, phpjson.ToInt(env)), nil
		}
		val, _ := c.values.GetString(key)
		return maxZero(val), nil
	}
	var raw any = env
	if !fromEnv {
		raw, _ = c.values.GetString(key)
	}
	processed, err := c.process(raw, flags)
	if err != nil {
		return nil, err
	}
	val, err := c.env.ExpandPath(trimSlashes(phpjson.ToString(processed)))
	if err != nil {
		return nil, err
	}
	if !strings.HasSuffix(key, "-dir") || flags&RelativePaths != 0 {
		return val, nil
	}
	return c.realpath(val), nil
}

func (c *Config) maxSize(key string) (any, error) {
	raw, _ := c.values.GetString(key)
	m := MaxSizePattern.FindStringSubmatch(phpjson.ToString(raw))
	if m == nil {
		return nil, errors.New("Could not parse the value of '" + key + "': " + phpjson.ToString(raw))
	}
	size := phpjson.ToFloat(m[1])
	switch strings.ToLower(m[2]) {
	case "g":
		size *= 1024 * 1024 * 1024
	case "m":
		size *= 1024 * 1024
	case "k":
		size *= 1024
	}
	return max(0, phpjson.ToInt(size)), nil
}

func (c *Config) binCompat(key string) (any, error) {
	var value any
	if env, ok := c.composerEnv("COMPOSER_BIN_COMPAT"); ok && env != "" && env != "0" {
		value = env
	} else {
		value, _ = c.values.GetString(key)
	}
	if !looseInStrings(value, "auto", "full", "proxy", "symlink") {
		return nil, errors.New("Invalid value for 'bin-compat': " + phpjson.ToString(value) + ". Expected auto, full or proxy")
	}
	return value, nil
}

// looseInStrings is in_array($value, $options) with PHP 8's loose comparison against non-numeric strings.
func looseInStrings(value any, options ...string) bool {
	switch v := value.(type) {
	case string:
		return slices.Contains(options, v)
	case bool:
		return v
	}
	return false
}

func (c *Config) discardChanges(key string) (any, error) {
	if env, ok := c.composerEnv("COMPOSER_DISCARD_CHANGES"); ok {
		if !slices.Contains([]string{"stash", "true", "false", "1", "0"}, env) {
			return nil, errors.New("Invalid value for COMPOSER_DISCARD_CHANGES: " + env + ". Expected 1, 0, true, false or stash")
		}
		if env == "stash" {
			return "stash", nil
		}
		return env != "false" && phpjson.Truthy(env), nil
	}
	val, _ := c.values.GetString(key)
	if val != true && val != false && val != "stash" {
		return nil, errors.New("Invalid value for 'discard-changes': " + phpjson.ToString(val) + ". Expected true, false or stash")
	}
	return val, nil
}

func (c *Config) githubProtocols() (any, error) {
	raw, _ := c.values.GetString("github-protocols")
	protocols, ok := raw.(*phpjson.Array)
	if !ok {
		return nil, notAnArray("github-protocols", raw)
	}
	protocols = protocols.Clone()
	if secure, _ := c.values.GetString("secure-http"); phpjson.Truthy(secure) {
		for i, v := range protocols.Values() {
			if looseEqualString(v, "git") {
				protocols.Delete(protocols.Keys()[i])
				break
			}
		}
	}
	if protocols.Len() > 0 && protocols.Values()[0] == "http" {
		return nil, errors.New(`The http protocol for github is not available anymore, update your config's github-protocols to use "https", "git" or "ssh"`)
	}
	return protocols, nil
}

// looseEqualString is $v == $s for a non-numeric string s.
func looseEqualString(v any, s string) bool {
	switch v := v.(type) {
	case string:
		return v == s
	case bool:
		return v
	}
	return false
}

func (c *Config) audit(key string) (any, error) {
	val, _ := c.values.GetString(key)
	result := cloneValue(val)
	resultArray, _ := result.(*phpjson.Array)
	if env, ok := c.composerEnv("COMPOSER_AUDIT_ABANDONED"); ok {
		if !slices.Contains(audits, env) {
			return nil, errors.New("Invalid value for COMPOSER_AUDIT_ABANDONED: " + env + ". Expected one of " + strings.Join(audits, ", ") + ".")
		}
		if resultArray != nil {
			resultArray.SetString("abandoned", env)
		}
	}
	if _, ok := c.composerEnv("COMPOSER_SECURITY_BLOCKING_ABANDONED"); ok {
		block, set, err := c.env.Bool("COMPOSER_SECURITY_BLOCKING_ABANDONED")
		if err != nil {
			return nil, err
		}
		if resultArray != nil {
			if set {
				resultArray.SetString("block-abandoned", block)
			} else {
				resultArray.SetString("block-abandoned", nil)
			}
		}
	}
	return result, nil
}

var placeholder = lazyregexp.New(`\{\$(.+)\}`)

// process replaces {$key} with the value of key, as Config::process does.
func (c *Config) process(value any, flags int) (any, error) {
	s, ok := value.(string)
	if !ok {
		return value, nil
	}
	var out strings.Builder
	last := 0
	for _, m := range placeholder.FindAllStringSubmatchIndex(s, -1) {
		resolved, err := c.Get(s[m[2]:m[3]], flags)
		if err != nil {
			return nil, err
		}
		out.WriteString(s[last:m[0]])
		out.WriteString(phpjson.ToString(resolved))
		last = m[1]
	}
	out.WriteString(s[last:])
	return out.String(), nil
}

var absolutePath = lazyregexp.New(`(?i)^(?:/|[a-z]:|[a-z0-9.]+://|\\\\)`)

func (c *Config) realpath(path string) string {
	if absolutePath.MatchString(path) || c.baseDir == "" {
		return path
	}
	return c.baseDir + "/" + path
}

// maxZero is max(0, $v) for a setting that may hold any JSON value.
func maxZero(v any) any {
	switch n := v.(type) {
	case int64:
		return max(0, n)
	case float64:
		if n <= 0 {
			return int64(0)
		}
		return n
	case nil, bool:
		if v == true {
			return true
		}
		return int64(0)
	}
	return v
}
