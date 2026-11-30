package policy

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// List is one ListPolicyConfig. Fields a kind of list does not have stay empty.
type List struct {
	Name  string
	Block bool
	Audit string
	// Ignore holds the package rules by package name, in config order.
	Ignore []PackageRules
	// BlockScope narrows blocking for malware and custom lists.
	BlockScope string
	// IgnoreSource names the malware sources whose entries are ignored.
	IgnoreSource []string
	// IgnoreID and IgnoreSeverity are the advisories list's ignore-id and ignore-severity rules.
	IgnoreID, IgnoreSeverity []IgnoreRule
	// Period is the cooldown in seconds, 0 for none.
	Period int64
	// Sources are a custom list's URL sources.
	Sources []URLSource
}

// PackageRules are the ignore rules of one package name.
type PackageRules struct {
	Package string
	Rules   []IgnorePackageRule
}

// IgnorePackageRule ignores a package's entries, for versions matching Constraint.
type IgnorePackageRule struct {
	Package    string
	Constraint version.Constraint
	Reason     *string
	OnBlock    bool
	OnAudit    bool
	pattern    *regexp.Regexp
}

// Matches reports whether the rule's name pattern matches name.
func (r IgnorePackageRule) Matches(name string) bool { return r.pattern.MatchString(name) }

// IgnoreRule is IgnoreIdRule or IgnoreSeverityRule.
type IgnoreRule struct {
	ID      string
	Reason  *string
	OnBlock bool
	OnAudit bool
}

// URLSource is a custom list's source of entries.
type URLSource struct{ List, URL string }

func newPackageRule(name string, constraint version.Constraint, reason *string, onBlock, onAudit bool) IgnorePackageRule {
	return IgnorePackageRule{name, constraint, reason, onBlock, onAudit, packages.NameToRegexp(name)}
}

func (r IgnoreRule) appliesTo(operation string) bool {
	return operation == OnBlock && r.OnBlock || operation == OnAudit && r.OnAudit
}

func (r IgnorePackageRule) appliesTo(operation string) bool {
	return operation == OnBlock && r.OnBlock || operation == OnAudit && r.OnAudit
}

// supportsInstallScope reports whether the list can block installs from the lock.
func (l List) supportsInstallScope() bool {
	return l.Name != Advisories && l.Name != Abandoned && l.Name != Cooldown
}

// ShouldBlock is shouldBlock for scope.
func (l List) ShouldBlock(scope string) bool {
	if l.Name == Cooldown && l.Period <= 0 {
		return false
	}
	if !l.Block || scope == ScopeInstall && !l.supportsInstallScope() {
		return false
	}
	if l.BlockScope == "" {
		return true
	}
	return l.BlockScope == ScopeAll || l.BlockScope == scope
}

// IgnoreFor is getIgnoreForOperation.
func (l List) IgnoreFor(operation string) []PackageRules {
	var filtered []PackageRules
	for _, entry := range l.Ignore {
		var rules []IgnorePackageRule
		for _, rule := range entry.Rules {
			if rule.appliesTo(operation) {
				rules = append(rules, rule)
			}
		}
		if len(rules) > 0 {
			filtered = append(filtered, PackageRules{entry.Package, rules})
		}
	}
	return filtered
}

// Reason is a merged ignore reason in an ordered map; Set is false for a null reason.
type Reason struct {
	Key  string
	Text string
	Set  bool
}

// FlatIgnoreFor is getFlatIgnoreForOperation: each package's reasons merged.
func (l List) FlatIgnoreFor(operation string) []Reason {
	var result []Reason
	for _, entry := range l.Ignore {
		for _, rule := range entry.Rules {
			if rule.appliesTo(operation) {
				result = mergeReason(result, entry.Package, rule.Reason)
			}
		}
	}
	return result
}

// IgnoreListFor is getIgnoreListForOperation: ignored advisory IDs, then package names.
func (l List) IgnoreListFor(operation string) []Reason {
	result := ruleReasons(l.IgnoreID, operation)
	for _, flat := range l.FlatIgnoreFor(operation) {
		var reason *string
		if flat.Set {
			reason = &flat.Text
		}
		result = mergeReason(result, flat.Key, reason)
	}
	return result
}

// IgnoreSeverityFor is getIgnoreSeverityForOperation.
func (l List) IgnoreSeverityFor(operation string) []Reason {
	return ruleReasons(l.IgnoreSeverity, operation)
}

func ruleReasons(rules []IgnoreRule, operation string) []Reason {
	var result []Reason
	for _, rule := range rules {
		if rule.appliesTo(operation) {
			result = setReason(result, Reason{Key: rule.ID, Text: deref(rule.Reason), Set: rule.Reason != nil})
		}
	}
	return result
}

// mergeReason is ListPolicyConfig::mergeReason, stored at key.
func mergeReason(m []Reason, key string, reason *string) []Reason {
	i := slices.IndexFunc(m, func(r Reason) bool { return r.Key == key })
	if i < 0 {
		return append(m, Reason{Key: key, Text: deref(reason), Set: reason != nil})
	}
	existing := m[i]
	switch {
	case reason == nil, existing.Set && existing.Text == *reason:
	case !existing.Set:
		m[i] = Reason{Key: key, Text: *reason, Set: true}
	default:
		for part := range strings.SplitSeq(existing.Text, ";") {
			if strings.Trim(part, " \t\n\r\x00\x0B") == *reason {
				return m
			}
		}
		m[i].Text = existing.Text + "; " + *reason
	}
	return m
}

func setReason(m []Reason, r Reason) []Reason {
	if i := slices.IndexFunc(m, func(e Reason) bool { return e.Key == r.Key }); i >= 0 {
		m[i] = r
		return m
	}
	return append(m, r)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func disabled(name string) List {
	list := List{Name: name, Audit: AuditIgnore}
	switch name {
	case Malware:
		list.BlockScope = ScopeAll
	case Advisories, Abandoned, Cooldown:
	default:
		list.BlockScope = ScopeUpdate
	}
	return list
}

func advisoriesFromRaw(policyConfig, auditConfig *phpjson.Array) (List, error) {
	list := List{Name: Advisories}
	if !policyConfig.Isset(Advisories) && auditConfig.Len() > 0 {
		ignore, err := arrayParam(auditConfig, "ignore", "audit.ignore")
		if err != nil {
			return List{}, err
		}
		if list.Ignore, list.IgnoreID, err = parseLegacyAuditIgnore(ignore); err != nil {
			return List{}, err
		}
		severities, err := arrayParam(auditConfig, "ignore-severity", "audit.ignore-severity")
		if err != nil {
			return List{}, err
		}
		for i, key := range severities.Keys() {
			reason, onBlock, onAudit, err := parseLegacySingleIgnore(key, severities.Values()[i])
			if err != nil {
				return List{}, err
			}
			list.IgnoreSeverity = setRule(list.IgnoreSeverity, IgnoreRule{legacyID(key, severities.Values()[i]), reason, onBlock, onAudit})
		}
		list.Audit = AuditFail
		list.Block, err = boolParam(auditConfig, "block-insecure", true, "audit.block-insecure")
		return list, err
	}
	config, ok, err := listConfig(policyConfig, Advisories)
	if !ok || err != nil {
		return disabled(Advisories), err
	}
	if list.Block, list.Audit, list.Ignore, err = commonFields(config, Advisories, true); err != nil {
		return List{}, err
	}
	if list.IgnoreID, err = parseIgnoreRuleMap(config, "ignore-id", "advisory ID"); err != nil {
		return List{}, err
	}
	list.IgnoreSeverity, err = parseIgnoreRuleMap(config, "ignore-severity", "severity")
	return list, err
}

func malwareFromRaw(policyConfig *phpjson.Array) (List, error) {
	config, ok, err := listConfig(policyConfig, Malware)
	if !ok || err != nil {
		return disabled(Malware), err
	}
	list := List{Name: Malware}
	if list.Block, list.Audit, list.Ignore, err = commonFields(config, Malware, true); err != nil {
		return List{}, err
	}
	if list.BlockScope, err = stringParam(config, "block-scope", ScopeAll, "policy.malware.block-scope"); err != nil {
		return List{}, err
	}
	sources, err := arrayParam(config, "ignore-source", "policy.malware.ignore-source")
	for _, source := range sources.Values() {
		if s, ok := source.(string); ok {
			list.IgnoreSource = append(list.IgnoreSource, s)
		}
	}
	return list, err
}

func abandonedFromRaw(policyConfig, auditConfig *phpjson.Array) (List, error) {
	list := List{Name: Abandoned}
	if !policyConfig.Isset(Abandoned) && auditConfig.Len() > 0 {
		var err error
		if list.Block, err = boolParam(auditConfig, "block-abandoned", false, "audit.block-abandoned"); err != nil {
			return List{}, err
		}
		if list.Audit, err = stringParam(auditConfig, "abandoned", AuditFail, "audit.abandoned"); err != nil {
			return List{}, err
		}
		ignore, err := arrayParam(auditConfig, "ignore-abandoned", "audit.ignore-abandoned")
		if err != nil {
			return List{}, err
		}
		for i, key := range ignore.Keys() {
			reason, onBlock, onAudit, err := parseLegacySingleIgnore(key, ignore.Values()[i])
			if err != nil {
				return List{}, err
			}
			name := legacyID(key, ignore.Values()[i])
			list.Ignore = setPackageRules(list.Ignore, PackageRules{name, []IgnorePackageRule{newPackageRule(name, &version.MatchAll{}, reason, onBlock, onAudit)}})
		}
		return list, nil
	}
	config, ok, err := listConfig(policyConfig, Abandoned)
	if !ok || err != nil {
		return disabled(Abandoned), err
	}
	list.Block, list.Audit, list.Ignore, err = commonFields(config, Abandoned, false)
	return list, err
}

func customFromRaw(name string, raw any) (List, error) {
	if raw == true {
		raw = phpjson.NewArray()
	}
	config, ok := raw.(*phpjson.Array)
	if !ok {
		return disabled(name), nil
	}
	list := List{Name: name}
	sources, _ := config.GetString("sources")
	for _, source := range asArray(sources).Values() {
		if source, ok := source.(*phpjson.Array); ok {
			url, err := ValidateSource(name, source)
			if err != nil {
				return List{}, err
			}
			list.Sources = append(list.Sources, url)
		}
	}
	scope, _ := config.GetString("block-scope")
	if scope == nil {
		scope = ScopeUpdate
	}
	if s, ok := scope.(string); !ok || !slices.Contains(blockScopes, s) {
		return List{}, fmt.Errorf(`Invalid block-scope for policy list "%s": expected one of "update", "install", "all", got %s.`, name, phpjson.MustEncode(scope, 0))
	}
	list.BlockScope = scope.(string)
	var err error
	list.Block, list.Audit, list.Ignore, err = commonFields(config, name, true)
	return list, err
}

// ValidateSource is SourceValidator::validate.
func ValidateSource(list string, source *phpjson.Array) (URLSource, error) {
	kind, _ := source.GetString("type")
	if kind == nil {
		return URLSource{}, fmt.Errorf(`Source configuration is missing the "type" field.`)
	}
	if kind != "url" {
		return URLSource{}, fmt.Errorf(`Unsupported source type "%s". Only "url" is currently supported.`, phpjson.ToString(kind))
	}
	url, _ := source.GetString("url")
	s, ok := url.(string)
	if !ok {
		return URLSource{}, fmt.Errorf(`Source configuration is missing a string "url" field.`)
	}
	if !strings.HasPrefix(s, "https://") {
		return URLSource{}, fmt.Errorf(`Source URL for policy list "%s" must start with "https://"; got "%s".`, list, s)
	}
	return URLSource{list, s}, nil
}

// listConfig reads policy.<name>: ok is false for an explicit false, and other non-arrays read as empty.
func listConfig(policyConfig *phpjson.Array, name string) (*phpjson.Array, bool, error) {
	value, _ := policyConfig.GetString(name)
	if value == false {
		return nil, false, nil
	}
	return asArray(value), true, nil
}

// commonFields reads block, audit and ignore, which every list has.
func commonFields(config *phpjson.Array, name string, blockByDefault bool) (bool, string, []PackageRules, error) {
	block := blockByDefault
	if value, _ := config.GetString("block"); value != nil {
		block = phpjson.Truthy(value)
	}
	audit, err := stringParam(config, "audit", AuditFail, "policy."+name+".audit")
	if err != nil {
		return false, "", nil, err
	}
	ignore, err := arrayParam(config, "ignore", "policy."+name+".ignore")
	if err != nil {
		return false, "", nil, err
	}
	rules, err := parseIgnoreMap(ignore)
	return block, audit, rules, err
}

// parseIgnoreMap is IgnorePackageRule::parseIgnoreMap.
func parseIgnoreMap(config *phpjson.Array) ([]PackageRules, error) {
	var rules []PackageRules
	add := func(name string, rule IgnorePackageRule) {
		if i := slices.IndexFunc(rules, func(r PackageRules) bool { return r.Package == name }); i >= 0 {
			rules[i].Rules = append(rules[i].Rules, rule)
			return
		}
		rules = append(rules, PackageRules{name, []IgnorePackageRule{rule}})
	}
	for i, key := range config.Keys() {
		name := key.String()
		value := config.Values()[i]
		switch v := value.(type) {
		case nil:
			add(name, newPackageRule(name, &version.MatchAll{}, nil, true, true))
		case string:
			if key.IsInt() {
				add(v, newPackageRule(v, &version.MatchAll{}, nil, true, true))
			} else {
				add(name, newPackageRule(name, &version.MatchAll{}, &v, true, true))
			}
		case *phpjson.Array:
			if key.IsInt() {
				return nil, invalidIgnoreEntry(name, value)
			}
			if v.Isset("0") {
				for _, ruleConfig := range v.Values() {
					object, ok := ruleConfig.(*phpjson.Array)
					if !ok {
						return nil, fmt.Errorf(`Invalid ignore rule for "%s": expected an object, got %s.`, name, phpjson.DebugType(ruleConfig))
					}
					rule, err := ruleFromObject(name, object)
					if err != nil {
						return nil, err
					}
					add(name, rule)
				}
				continue
			}
			rule, err := ruleFromObject(name, v)
			if err != nil {
				return nil, err
			}
			add(name, rule)
		default:
			return nil, invalidIgnoreEntry(name, value)
		}
	}
	return rules, nil
}

func invalidIgnoreEntry(key string, value any) error {
	return fmt.Errorf(`Invalid ignore entry at key "%s": value of type %s is not a supported shape. Expected null, a reason string, a rule object, or a list of rule objects.`, key, phpjson.DebugType(value))
}

func ruleFromObject(name string, config *phpjson.Array) (IgnorePackageRule, error) {
	var constraint version.Constraint = &version.MatchAll{}
	if value, _ := config.GetString("constraint"); value != nil {
		parsed, err := version.ParseConstraints(phpjson.ToString(value))
		if err != nil {
			return IgnorePackageRule{}, err
		}
		constraint = parsed
	}
	reason, err := reasonParam(config, "ignore rule for "+name)
	if err != nil {
		return IgnorePackageRule{}, err
	}
	onBlock, err := boolParam(config, "on-block", true, "on-block of the ignore rule for "+name)
	if err != nil {
		return IgnorePackageRule{}, err
	}
	onAudit, err := boolParam(config, "on-audit", true, "on-audit of the ignore rule for "+name)
	if err != nil {
		return IgnorePackageRule{}, err
	}
	return newPackageRule(name, constraint, reason, onBlock, onAudit), nil
}

// parseIgnoreRuleMap is IgnoreIdRule::parseIgnoreIdMap and IgnoreSeverityRule::parseIgnoreSeverityMap.
func parseIgnoreRuleMap(config *phpjson.Array, key, what string) ([]IgnoreRule, error) {
	entries, err := arrayParam(config, key, "policy.advisories."+key)
	if err != nil {
		return nil, err
	}
	var rules []IgnoreRule
	for i, k := range entries.Keys() {
		value := entries.Values()[i]
		if k.IsInt() {
			s, ok := value.(string)
			if !ok {
				return nil, fmt.Errorf("Invalid %s entry at index %d: expected %s string, got %s.", key, k.Int(), article(what), phpjson.DebugType(value))
			}
			rules = setRule(rules, IgnoreRule{s, nil, true, true})
			continue
		}
		switch v := value.(type) {
		case nil:
			rules = setRule(rules, IgnoreRule{k.String(), nil, true, true})
		case string:
			rules = setRule(rules, IgnoreRule{k.String(), &v, true, true})
		case *phpjson.Array:
			reason, err := reasonParam(v, key+" entry "+k.String())
			if err != nil {
				return nil, err
			}
			onBlock, err := boolParam(v, "on-block", true, "on-block of "+key+" entry "+k.String())
			if err != nil {
				return nil, err
			}
			onAudit, err := boolParam(v, "on-audit", true, "on-audit of "+key+" entry "+k.String())
			if err != nil {
				return nil, err
			}
			rules = setRule(rules, IgnoreRule{k.String(), reason, onBlock, onAudit})
		default:
			return nil, fmt.Errorf(`Invalid %s entry for "%s": value of type %s is not a supported shape. Expected null, a reason string, or a rule object.`, key, k.String(), phpjson.DebugType(value))
		}
	}
	return rules, nil
}

func article(what string) string {
	if strings.HasPrefix(what, "a") {
		return "an " + what
	}
	return "a " + what
}

func setRule(rules []IgnoreRule, rule IgnoreRule) []IgnoreRule {
	if i := slices.IndexFunc(rules, func(r IgnoreRule) bool { return r.ID == rule.ID }); i >= 0 {
		rules[i] = rule
		return rules
	}
	return append(rules, rule)
}

func setPackageRules(rules []PackageRules, entry PackageRules) []PackageRules {
	if i := slices.IndexFunc(rules, func(r PackageRules) bool { return r.Package == entry.Package }); i >= 0 {
		rules[i] = entry
		return rules
	}
	return append(rules, entry)
}

// parseLegacyAuditIgnore splits audit.ignore into package rules (names with a slash) and advisory IDs.
func parseLegacyAuditIgnore(config *phpjson.Array) ([]PackageRules, []IgnoreRule, error) {
	var pkgs []PackageRules
	var ids []IgnoreRule
	for i, key := range config.Keys() {
		value := config.Values()[i]
		id := legacyID(key, value)
		reason, onBlock, onAudit, err := parseLegacySingleIgnore(key, value)
		if err != nil {
			return nil, nil, err
		}
		if strings.Contains(id, "/") {
			rule := newPackageRule(id, &version.MatchAll{}, reason, onBlock, onAudit)
			if j := slices.IndexFunc(pkgs, func(r PackageRules) bool { return r.Package == id }); j >= 0 {
				pkgs[j].Rules = append(pkgs[j].Rules, rule)
			} else {
				pkgs = append(pkgs, PackageRules{id, []IgnorePackageRule{rule}})
			}
			continue
		}
		ids = setRule(ids, IgnoreRule{id, reason, onBlock, onAudit})
	}
	return pkgs, ids, nil
}

// legacyID is the identifier of a legacy ignore entry: its value under a list index, else its key.
func legacyID(key phpjson.Key, value any) string {
	if key.IsInt() {
		return phpjson.ToString(value)
	}
	return key.String()
}

// parseLegacySingleIgnore is parseLegacySingleIgnore: an ID, an ID with a reason, or an object with apply.
func parseLegacySingleIgnore(key phpjson.Key, value any) (*string, bool, bool, error) {
	switch v := value.(type) {
	case string:
		if key.IsInt() {
			return nil, true, true, nil
		}
		return &v, true, true, nil
	case *phpjson.Array:
		apply, _ := v.GetString("apply")
		if apply == nil {
			apply = "all"
		}
		applyString, ok := apply.(string)
		if !ok || !slices.Contains([]string{"audit", "block", "all"}, applyString) {
			shown := applyString
			if !ok {
				shown = phpjson.DebugType(apply)
			}
			return nil, false, false, fmt.Errorf("Invalid 'apply' value for '%s': %s. Expected 'audit', 'block', or 'all'.", key.String(), shown)
		}
		reason, err := reasonParam(v, "ignore entry "+key.String())
		return reason, applyString != "audit", applyString != "block", err
	}
	return nil, true, true, nil
}

// The params below read values that Composer passes to typed parameters. PHP converts scalars and throws a
// TypeError for arrays, which Pico reports naming the setting.

func reasonParam(config *phpjson.Array, setting string) (*string, error) {
	value, _ := config.GetString("reason")
	if value == nil {
		return nil, nil
	}
	if _, ok := value.(*phpjson.Array); ok {
		return nil, fmt.Errorf("The reason of the %s must be a string, array given.", setting)
	}
	s := phpjson.ToString(value)
	return &s, nil
}

func boolParam(config *phpjson.Array, key string, fallback bool, setting string) (bool, error) {
	value, _ := config.GetString(key)
	if value == nil {
		return fallback, nil
	}
	if _, ok := value.(*phpjson.Array); ok {
		return false, fmt.Errorf("%s must be a boolean, array given.", setting)
	}
	return phpjson.Truthy(value), nil
}

func stringParam(config *phpjson.Array, key, fallback, setting string) (string, error) {
	value, _ := config.GetString(key)
	if value == nil {
		return fallback, nil
	}
	if _, ok := value.(*phpjson.Array); ok {
		return "", fmt.Errorf("%s must be a string, array given.", setting)
	}
	return phpjson.ToString(value), nil
}

func arrayParam(config *phpjson.Array, key, setting string) (*phpjson.Array, error) {
	value, _ := config.GetString(key)
	if value == nil {
		return phpjson.NewArray(), nil
	}
	a, ok := value.(*phpjson.Array)
	if !ok {
		return phpjson.NewArray(), fmt.Errorf("%s must be an array, %s given.", setting, phpjson.DebugType(value))
	}
	return a, nil
}
