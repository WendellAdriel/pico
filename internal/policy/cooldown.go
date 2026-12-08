package policy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

var (
	durationSeconds = lazyregexp.New(`^\d+$`)
	durationUnits   = lazyregexp.New(`^(\d+)\s*(second|minute|hour|day|week)s?$`)
	unitSeconds     = map[string]int64{"second": 1, "minute": 60, "hour": 3600, "day": 86400, "week": 604800}
)

func cooldownFromRaw(policyConfig *phpjson.Array, env composerconfig.Env) (List, error) {
	envPeriod, envSet, err := envCooldownPeriod(env)
	if err != nil {
		return List{}, err
	}
	raw, _ := policyConfig.GetString(Cooldown)
	// Like the other overrides, the environment variable enables a policy the config disables.
	if raw == false {
		if !envSet || envPeriod == 0 {
			return disabled(Cooldown), nil
		}
		raw = nil
	}
	config := asArray(raw)
	periodValue, _ := config.GetString("period")
	period, err := ParseDuration(periodValue)
	if err != nil {
		return List{}, err
	}
	if envSet {
		period = envPeriod
	}
	list := List{Name: Cooldown, Block: true, Period: period}
	if value, _ := config.GetString("block"); value != nil {
		list.Block = phpjson.Truthy(value)
	}
	if list.Audit, err = stringParam(config, "audit", AuditIgnore, "policy.cooldown.audit"); err != nil {
		return List{}, err
	}
	ignore, err := arrayParam(config, "ignore", "policy.cooldown.ignore")
	if err != nil {
		return List{}, err
	}
	list.Ignore, err = parseIgnoreMap(ignore)
	return list, err
}

// envCooldownPeriod reads COMPOSER_POLICY_COOLDOWN_PERIOD; set is false when it is unset or empty.
func envCooldownPeriod(env composerconfig.Env) (int64, bool, error) {
	value, ok := env.Get("COMPOSER_POLICY_COOLDOWN_PERIOD")
	if !ok || value == "" {
		return 0, false, nil
	}
	period, err := ParseDuration(value)
	if err != nil {
		return 0, false, errors.New("Invalid value for COMPOSER_POLICY_COOLDOWN_PERIOD: " + value + ". Use formats like '7 days', '24 hours', or an integer number of seconds.")
	}
	return period, true, nil
}

// ParseDuration is CooldownPolicyConfig::parseDuration, in seconds: 0 for none.
func ParseDuration(duration any) (int64, error) {
	switch d := duration.(type) {
	case nil:
		return 0, nil
	case int64:
		if d < 0 {
			return 0, fmt.Errorf("Invalid policy.cooldown.period: duration cannot be negative (%d).", d)
		}
		return d, nil
	case *phpjson.Array:
		return 0, errors.New("policy.cooldown.period must be a string or an integer, array given.")
	}
	if duration == "" || duration == "0" {
		return 0, nil
	}
	s := phpjson.ToString(duration)
	invalid := fmt.Errorf("Invalid policy.cooldown.period format: %s. Use an integer number of seconds or a duration like '7 days', '24 hours', '30 minutes' or '1 week'.", s)
	if durationSeconds.MatchString(s) {
		return phpjson.ToInt(s), nil
	}
	if packages.IsNumeric(s) {
		if phpjson.ToFloat(s) < 0 {
			return 0, fmt.Errorf("Invalid policy.cooldown.period: duration cannot be negative (%s).", s)
		}
		return 0, invalid
	}
	m := durationUnits.FindStringSubmatch(s)
	if m == nil {
		return 0, invalid
	}
	return phpjson.ToInt(m[1]) * unitSeconds[m[2]], nil
}

// HasCooldown is hasCooldown.
func (l List) HasCooldown() bool { return l.Period > 0 }

// WithinCooldown is isWithinCooldown: whether a release at date is newer than the period before now.
func (l List) WithinCooldown(date, now time.Time) bool {
	if !l.HasCooldown() {
		return false
	}
	return date.After(now.Truncate(time.Second).Add(-time.Duration(l.Period) * time.Second))
}

// CooldownIgnored is isIgnored: an ignore rule for the package's own name matches its version.
func (l List) CooldownIgnored(name, normalizedVersion, operation string) bool {
	for _, entry := range l.IgnoreFor(operation) {
		for _, rule := range entry.Rules {
			if rule.Matches(name) && rule.Constraint.Matches(version.NewSingle(version.OpEQ, normalizedVersion)) {
				return true
			}
		}
	}
	return false
}

// TimeUntilAvailable is formatTimeUntilAvailable.
func (l List) TimeUntilAvailable(date, now time.Time, short bool) string {
	// Whole seconds, as a time.Duration overflows for dates centuries away.
	available := date.Unix() + l.Period
	seconds := available - now.Unix()
	switch {
	case seconds > 0 && now.Nanosecond() > 0:
		seconds--
	case seconds < 0:
		seconds = -seconds
	}
	days := seconds / 86400
	hours := seconds % 86400 / 3600
	minutes := seconds % 3600 / 60
	unit := func(n int64, long, abbr string) string {
		if short {
			return strconv.FormatInt(n, 10) + abbr
		}
		if n > 1 {
			long += "s"
		}
		return strconv.FormatInt(n, 10) + " " + long
	}
	var parts []string
	if days > 0 {
		parts = append(parts, unit(days, "day", "d"))
	}
	if hours > 0 {
		parts = append(parts, unit(hours, "hour", "h"))
	}
	if len(parts) == 0 && minutes > 0 {
		parts = append(parts, unit(minutes, "minute", "m"))
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	if short {
		return "<1m"
	}
	return "less than a minute"
}
