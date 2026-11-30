// Package policy ports Composer's dependency policy configuration (Composer\Policy): the advisories,
// malware, abandoned, cooldown and custom lists that block packages during resolution and fail audits.
package policy

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Audit settings of a list.
const (
	AuditIgnore = "ignore"
	AuditReport = "report"
	AuditFail   = "fail"
)

// Block scopes.
const (
	ScopeUpdate  = "update"
	ScopeInstall = "install"
	ScopeAll     = "all"
)

// Operations an ignore rule applies to.
const (
	OnBlock = "block"
	OnAudit = "audit"
)

// Built-in list names.
const (
	Advisories = "advisories"
	Malware    = "malware"
	Abandoned  = "abandoned"
	Cooldown   = "cooldown"
)

var (
	builtinNames         = []string{Advisories, Abandoned, Malware, Cooldown}
	reservedNames        = []string{Advisories, Abandoned, Cooldown}
	futureReservedPrefix = []string{"ignore"}
	futureReservedNames  = []string{"package", "packages", "license", "licence", "licenses", "licences", "support", "maintenance", "security", "minimum-release-age"}
	blockScopes          = []string{ScopeUpdate, ScopeInstall, ScopeAll}
)

// Config is PolicyConfig. A disabled config enforces nothing.
type Config struct {
	Enabled    bool
	Advisories List
	Malware    List
	Abandoned  List
	Cooldown   List
	// Custom holds the named lists of policy.<name>, in config order.
	Custom            []List
	IgnoreUnreachable Unreachable
}

// Unreachable is IgnoreUnreachable: the operations for which unreachable sources are ignored.
type Unreachable struct{ Audit, Install, Update bool }

// ForBlockScope is IgnoreUnreachable::forBlockScope.
func (u Unreachable) ForBlockScope(scope string) bool {
	if scope == ScopeInstall {
		return u.Install
	}
	return u.Update
}

// With is IgnoreUnreachable::with.
func (u Unreachable) With(scopes ...string) (Unreachable, error) {
	if len(scopes) == 0 {
		return u, errors.New("At least one scope is required.")
	}
	for _, scope := range scopes {
		switch scope {
		case "audit":
			u.Audit = true
		case "install":
			u.Install = true
		case "update":
			u.Update = true
		default:
			return u, fmt.Errorf(`Unknown scope "%s". Expected one of audit, install, update.`, scope)
		}
	}
	return u, nil
}

// FromConfig is PolicyConfig::fromConfig: config.policy, with config.audit as its legacy form, and the
// COMPOSER_POLICY_* environment overrides.
func FromConfig(config *composerconfig.Config, env composerconfig.Env) (Config, error) {
	policyRaw, err := config.Get("policy", 0)
	if err != nil {
		return Config{}, err
	}
	auditRaw, err := config.Get("audit", 0)
	if err != nil {
		return Config{}, err
	}
	if policyRaw == false {
		return Config{
			Advisories: disabled(Advisories), Malware: disabled(Malware), Abandoned: disabled(Abandoned),
			Cooldown: disabled(Cooldown), IgnoreUnreachable: Unreachable{true, true, true},
		}, nil
	}
	policyConfig := asArray(policyRaw)
	auditConfig := asArray(auditRaw)

	c := Config{Enabled: true, IgnoreUnreachable: Unreachable{Install: true, Update: true}}
	if c.Advisories, err = advisoriesFromRaw(policyConfig, auditConfig); err != nil {
		return Config{}, err
	}
	if c.Malware, err = malwareFromRaw(policyConfig); err != nil {
		return Config{}, err
	}
	if c.Abandoned, err = abandonedFromRaw(policyConfig, auditConfig); err != nil {
		return Config{}, err
	}
	if c.Cooldown, err = cooldownFromRaw(policyConfig, env); err != nil {
		return Config{}, err
	}
	for i, key := range policyConfig.Keys() {
		name := key.String()
		if slices.Contains(builtinNames, name) || name == "ignore-unreachable" {
			continue
		}
		if err := assertCustomListNameAllowed(name); err != nil {
			return Config{}, err
		}
		list, err := customFromRaw(name, policyConfig.Values()[i])
		if err != nil {
			return Config{}, err
		}
		c.Custom = append(c.Custom, list)
	}

	if value, _ := policyConfig.GetString("ignore-unreachable"); value != nil {
		c.IgnoreUnreachable = unreachableFromPolicy(value)
	} else if value, _ := auditConfig.GetString("ignore-unreachable"); value != nil && phpjson.Truthy(value) {
		c.IgnoreUnreachable = Unreachable{Audit: true}
	}

	if block, set, err := env.Bool("COMPOSER_POLICY_ADVISORIES_BLOCK"); err != nil {
		return Config{}, err
	} else if set {
		c.Advisories.Block = block
	}
	if block, set, err := env.Bool("COMPOSER_POLICY_MALWARE_BLOCK"); err != nil {
		return Config{}, err
	} else if set {
		c.Malware.Block = block
	}
	// COMPOSER_SECURITY_BLOCKING_ABANDONED is the legacy name, read only when the canonical one is unset.
	block, set, err := env.Bool("COMPOSER_POLICY_ABANDONED_BLOCK")
	if err != nil {
		return Config{}, err
	}
	if !set {
		if block, set, err = env.Bool("COMPOSER_SECURITY_BLOCKING_ABANDONED"); err != nil {
			return Config{}, err
		}
	}
	if set {
		c.Abandoned.Block = block
	}
	if audit, ok := env.Get("COMPOSER_AUDIT_ABANDONED"); ok {
		if !slices.Contains([]string{AuditIgnore, AuditReport, AuditFail}, audit) {
			return Config{}, errors.New("Invalid value for COMPOSER_AUDIT_ABANDONED: " + audit + ". Expected one of ignore, report, fail.")
		}
		c.Abandoned.Audit = audit
	}
	if block, set, err := env.Bool("COMPOSER_POLICY_COOLDOWN_BLOCK"); err != nil {
		return Config{}, err
	} else if set {
		c.Cooldown.Block = block
	}
	return c, nil
}

// ForCommand is BaseCommand::createPolicyConfig: --no-blocking, --no-security-blocking and their
// environment variables disable all blocking, and --no-cooldown only the cooldown.
func ForCommand(config *composerconfig.Config, env composerconfig.Env, noBlocking, noCooldown bool) (Config, error) {
	c, err := FromConfig(config, env)
	if err != nil {
		return Config{}, err
	}
	block, err := BlockingOffInEnv(env)
	if err != nil {
		return Config{}, err
	}
	return c.forSwitches(noBlocking || block, noCooldown), nil
}

// ForInstaller is the PolicyConfig a plugin gives its own Composer\Installer: the config's, as is or
// with withBlockingDisabled or withCooldownBlockingDisabled. The environment variables do not apply.
func ForInstaller(config *composerconfig.Config, env composerconfig.Env, noBlocking, noCooldown bool) (Config, error) {
	c, err := FromConfig(config, env)
	if err != nil {
		return Config{}, err
	}
	return c.forSwitches(noBlocking, noCooldown), nil
}

// BlockingOffInEnv reports COMPOSER_NO_BLOCKING or COMPOSER_NO_SECURITY_BLOCKING.
func BlockingOffInEnv(env composerconfig.Env) (bool, error) {
	for _, name := range []string{"COMPOSER_NO_BLOCKING", "COMPOSER_NO_SECURITY_BLOCKING"} {
		block, _, err := env.Bool(name)
		if err != nil || block {
			return block, err
		}
	}
	return false, nil
}

func (c Config) forSwitches(noBlocking, noCooldown bool) Config {
	if noBlocking {
		return c.WithBlockingDisabled()
	}
	if noCooldown {
		c.Cooldown.Block = false
	}
	return c
}

// AllLists is getAllLists: the built-in lists, then the custom ones.
func (c Config) AllLists() []List {
	return append([]List{c.Advisories, c.Malware, c.Abandoned, c.Cooldown}, c.Custom...)
}

// filterableLists are the lists filter lists serve: all but advisories, abandoned and cooldown, which have
// their own filters.
func (c Config) filterableLists() []List {
	return append([]List{c.Malware}, c.Custom...)
}

// ActiveAuditFilterLists is getActiveAuditFilterLists.
func (c Config) ActiveAuditFilterLists() []List {
	var lists []List
	for _, list := range c.filterableLists() {
		if list.Audit != AuditIgnore {
			lists = append(lists, list)
		}
	}
	return lists
}

// ActiveBlockFilterLists is getActiveBlockFilterLists.
func (c Config) ActiveBlockFilterLists(scope string) []List {
	var lists []List
	for _, list := range c.filterableLists() {
		if list.ShouldBlock(scope) {
			lists = append(lists, list)
		}
	}
	return lists
}

// CustomListsWithSources is getCustomListsWithSources.
func (c Config) CustomListsWithSources() []List {
	var lists []List
	for _, list := range c.Custom {
		if len(list.Sources) > 0 {
			lists = append(lists, list)
		}
	}
	return lists
}

// WithBlockingDisabled is withBlockingDisabled.
func (c Config) WithBlockingDisabled() Config {
	c.Advisories.Block, c.Malware.Block, c.Abandoned.Block, c.Cooldown.Block = false, false, false, false
	c.Custom = slices.Clone(c.Custom)
	for i := range c.Custom {
		c.Custom[i].Block = false
	}
	return c
}

// WithIgnoreSeverity is withIgnoreSeverity: severities given on the command line are ignored for audits only.
func (c Config) WithIgnoreSeverity(severities []string) Config {
	rules := slices.Clone(c.Advisories.IgnoreSeverity)
	for _, severity := range severities {
		if !slices.ContainsFunc(rules, func(r IgnoreRule) bool { return r.ID == severity }) {
			rules = append(rules, IgnoreRule{ID: severity, OnAudit: true})
		}
	}
	c.Advisories.IgnoreSeverity = rules
	return c
}

// IsBuiltinList reports whether name is one of BUILTIN_LIST_NAMES.
func IsBuiltinList(name string) bool { return slices.Contains(builtinNames, name) }

// FutureReservedListNameError is getFutureReservedListNameError.
func FutureReservedListNameError(name string) string {
	for _, prefix := range futureReservedPrefix {
		if strings.HasPrefix(name, prefix) {
			return fmt.Sprintf(`"%s" starts with reserved prefix "%s".`, name, prefix)
		}
	}
	if slices.Contains(futureReservedNames, name) {
		return fmt.Sprintf(`"%s" is reserved for future use.`, name)
	}
	return ""
}

func assertCustomListNameAllowed(name string) error {
	if slices.Contains(reservedNames, name) {
		return fmt.Errorf(`Invalid custom dependency policy name "%s": this name is reserved for a built-in dependency policy.`, name)
	}
	if reason := FutureReservedListNameError(name); reason != "" {
		return errors.New("Invalid custom dependency policy name: " + reason)
	}
	return nil
}

func unreachableFromPolicy(value any) Unreachable {
	if scopes, ok := value.(*phpjson.Array); ok {
		has := func(scope string) bool {
			return slices.ContainsFunc(scopes.Values(), func(v any) bool { return v == scope })
		}
		return Unreachable{has("audit"), has("install"), has("update")}
	}
	if phpjson.Truthy(value) {
		return Unreachable{true, true, true}
	}
	return Unreachable{}
}

// asArray is `is_array($x) ? $x : []`.
func asArray(v any) *phpjson.Array {
	if a, ok := v.(*phpjson.Array); ok {
		return a
	}
	return phpjson.NewArray()
}

// WithAbandonedAudit is withAudit: --abandoned sets how audits treat abandoned packages.
func (c Config) WithAbandonedAudit(audit string) Config {
	c.Abandoned.Audit = audit
	return c
}
