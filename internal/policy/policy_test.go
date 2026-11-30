package policy

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

type policyCase struct {
	Config string            `json:"config"`
	Env    map[string]string `json:"env"`
}

var policyCases = []policyCase{
	{Config: `{}`},
	{Config: `{"policy": false}`},
	{Config: `{"policy": false}`, Env: map[string]string{"COMPOSER_POLICY_COOLDOWN_PERIOD": "2 days"}},
	{Config: `{"policy": {"advisories": false, "malware": false, "abandoned": false, "cooldown": false}}`},
	{Config: `{"policy": {"advisories": {"block": false, "audit": "report", "ignore": {"a/b": "why", "c/*": null, "d/e": {"constraint": "^1.0", "reason": "r", "on-block": false}, "f/g": [{"constraint": "<2"}, {"constraint": ">3", "on-audit": false, "reason": "x"}]}, "ignore-id": ["CVE-1", {"GHSA-2": "because"}], "ignore-severity": {"low": {"on-block": false, "reason": "meh"}, "medium": null}}}}`},
	{Config: `{"policy": {"advisories": {"ignore-id": {"CVE-1": "a", "CVE-2": {"on-audit": false}}, "ignore": {"CVE-1": "b", "x/y": "a"}}}}`},
	{Config: `{"policy": {"malware": {"block-scope": "install", "ignore-source": ["s1", 3, "s2"], "audit": "ignore"}, "abandoned": {"block": true, "ignore": ["old/pkg"]}}}`},
	{Config: `{"policy": {"cooldown": {"period": "7 days", "ignore": {"symfony/*": null}}}}`},
	{Config: `{"policy": {"cooldown": {"period": 3600, "block": false, "audit": "report"}}}`},
	{Config: `{"policy": {"cooldown": {"period": "90"}}}`, Env: map[string]string{"COMPOSER_POLICY_COOLDOWN_PERIOD": "1 week"}},
	{Config: `{"policy": {"cooldown": {"period": "1.5"}}}`},
	{Config: `{"policy": {"cooldown": {"period": "-3"}}}`},
	{Config: `{"policy": {"cooldown": {"period": "3 fortnights"}}}`},
	{Config: `{"policy": {"cooldown": {"period": "12hours"}}}`},
	{Config: `{}`, Env: map[string]string{"COMPOSER_POLICY_COOLDOWN_PERIOD": "soon"}},
	{Config: `{"policy": {"mylist": {"sources": [{"type": "url", "url": "https://example.org/list.json"}], "block-scope": "all"}, "other": true, "off": false, "scalar": 5}}`},
	{Config: `{"policy": {"mylist": {"block-scope": "sometimes"}}}`},
	{Config: `{"policy": {"mylist": {"sources": [{"type": "url", "url": "http://example.org"}]}}}`},
	{Config: `{"policy": {"mylist": {"sources": [{"type": "git"}]}}}`},
	{Config: `{"policy": {"mylist": {"sources": [{"url": "https://x"}]}}}`},
	{Config: `{"policy": {"ignored-things": {}}}`},
	{Config: `{"policy": {"security": {}}}`},
	{Config: `{"policy": {"ignore-unreachable": ["audit", "update"]}}`},
	{Config: `{"policy": {"ignore-unreachable": true}}`},
	{Config: `{"policy": {"ignore-unreachable": false}}`},
	{Config: `{"audit": {"ignore-unreachable": true}}`},
	{Config: `{"audit": {"ignore": ["CVE-9", "vendor/pkg"], "abandoned": "report", "block-insecure": false, "block-abandoned": true, "ignore-abandoned": {"x/y": "r", "0": "z/w"}, "ignore-severity": {"low": {"apply": "audit", "reason": "ok"}}}}`},
	{Config: `{"audit": {"ignore": {"CVE-1": {"apply": "block"}, "a/b": {"apply": "never"}}}}`},
	{Config: `{"audit": {"ignore": {"CVE-1": {"apply": 3}}}}`},
	{Config: `{"policy": {"advisories": {"ignore": {"a/b": 5}}}}`},
	{Config: `{"policy": {"advisories": {"ignore": {"a/b": [5]}}}}`},
	{Config: `{"policy": {"advisories": {"ignore-id": [5]}}}`},
	{Config: `{"policy": {"advisories": {"ignore-severity": {"x": 5}}}}`},
	{Config: `{"policy": {"advisories": {"block": true}}}`, Env: map[string]string{"COMPOSER_POLICY_ADVISORIES_BLOCK": "off", "COMPOSER_POLICY_MALWARE_BLOCK": "0", "COMPOSER_SECURITY_BLOCKING_ABANDONED": "1", "COMPOSER_AUDIT_ABANDONED": "ignore", "COMPOSER_POLICY_COOLDOWN_BLOCK": "false", "COMPOSER_POLICY_COOLDOWN_PERIOD": "60"}},
	{Config: `{}`, Env: map[string]string{"COMPOSER_POLICY_ABANDONED_BLOCK": "0", "COMPOSER_SECURITY_BLOCKING_ABANDONED": "1"}},
	{Config: `{}`, Env: map[string]string{"COMPOSER_AUDIT_ABANDONED": "loud"}},
	{Config: `{}`, Env: map[string]string{"COMPOSER_POLICY_MALWARE_BLOCK": "yes"}},
}

func TestFromConfigMatchesComposer(t *testing.T) {
	var want []map[string]any
	testphp.Composer(t, `$out = [];
		$ruleDump = static function ($rules) {
			$dump = [];
			foreach ($rules as $key => $rule) {
				$dump[] = ['key' => (string) $key, 'reason' => $rule->reason, 'block' => $rule->onBlock, 'audit' => $rule->onAudit];
			}
			return $dump;
		};
		$reasons = static function (array $map) {
			$dump = [];
			foreach ($map as $key => $reason) {
				$dump[] = [(string) $key, $reason];
			}
			return $dump;
		};
		foreach ($input as $case) {
			foreach ($case['env'] ?? [] as $name => $value) {
				Composer\Util\Platform::putEnv($name, $value);
			}
			try {
				$config = new Composer\Config(false, '/base');
				$config->merge(['config' => json_decode($case['config'], true)]);
				$policy = Composer\Policy\PolicyConfig::fromConfig($config);
				$lists = [];
				foreach ($policy->getAllLists() as $list) {
					$ignore = [];
					foreach ($list->ignore as $package => $rules) {
						$dumped = [];
						foreach ($rules as $rule) {
							$dumped[] = ['constraint' => $rule->constraint->getPrettyString(), 'reason' => $rule->reason, 'block' => $rule->onBlock, 'audit' => $rule->onAudit];
						}
						$ignore[] = ['package' => (string) $package, 'rules' => $dumped];
					}
					$entry = ['name' => $list->name, 'block' => $list->block, 'audit' => $list->audit, 'ignore' => $ignore,
						'update' => $list->shouldBlock('update'), 'install' => $list->shouldBlock('install'),
						'flatBlock' => $reasons($list->getFlatIgnoreForOperation('block')), 'flatAudit' => $reasons($list->getFlatIgnoreForOperation('audit'))];
					if ($list instanceof Composer\Policy\AdvisoriesPolicyConfig) {
						$entry['ignoreId'] = $ruleDump($list->ignoreId);
						$entry['ignoreSeverity'] = $ruleDump($list->ignoreSeverity);
						$entry['listAudit'] = $reasons($list->getIgnoreListForOperation('audit'));
						$entry['severityBlock'] = $reasons($list->getIgnoreSeverityForOperation('block'));
					}
					if (property_exists($list, 'blockScope')) {
						$entry['blockScope'] = $list->blockScope;
					}
					if ($list instanceof Composer\Policy\MalwarePolicyConfig) {
						$entry['ignoreSource'] = array_values(array_filter($list->ignoreSource, 'is_string'));
					}
					if ($list instanceof Composer\Policy\CooldownPolicyConfig) {
						$entry['period'] = $list->period ?? 0;
					}
					if ($list instanceof Composer\Policy\CustomListPolicyConfig) {
						$entry['sources'] = array_map(static function ($s) { return $s->listName.' '.$s->url; }, $list->sources);
					}
					$lists[] = $entry;
				}
				$u = $policy->ignoreUnreachable;
				$out[] = ['enabled' => $policy->enabled, 'lists' => $lists, 'unreachable' => [$u->audit, $u->install, $u->update],
					'blockUpdate' => $policy->getActiveBlockFilterListNames('update'), 'blockInstall' => $policy->getActiveBlockFilterListNames('install'),
					'auditLists' => $policy->getActiveAuditFilterListNames()];
			} catch (\Throwable $e) {
				$out[] = ['error' => $e->getMessage()];
			}
			foreach ($case['env'] ?? [] as $name => $value) {
				Composer\Util\Platform::clearEnv($name);
			}
		}
		echo json_encode($out);`, policyCases, &want)

	for i, c := range policyCases {
		got := dumpPolicy(t, c)
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want[i])
		if string(gotJSON) != string(wantJSON) {
			t.Errorf("case %d %s %v:\n got  %s\n want %s", i, c.Config, c.Env, gotJSON, wantJSON)
		}
	}
}

func dumpPolicy(t *testing.T, c policyCase) map[string]any {
	t.Helper()
	data, err := phpjson.DecodeString(c.Config, true)
	if err != nil {
		t.Fatal(err)
	}
	config := composerconfig.New(nil, false, "/base")
	if err := config.Merge(phpjson.Pair("config", data), "test"); err != nil {
		t.Fatal(err)
	}
	env := composerconfig.Env(func(name string) (string, bool) {
		v, ok := c.Env[name]
		return v, ok
	})
	p, err := FromConfig(config, env)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	reasons := func(rs []Reason) []any {
		out := []any{}
		for _, r := range rs {
			var reason any
			if r.Set {
				reason = r.Text
			}
			out = append(out, []any{r.Key, reason})
		}
		return out
	}
	optional := func(s *string) any {
		if s == nil {
			return nil
		}
		return *s
	}
	ruleDump := func(rules []IgnoreRule) []any {
		out := []any{}
		for _, r := range rules {
			out = append(out, map[string]any{"key": r.ID, "reason": optional(r.Reason), "block": r.OnBlock, "audit": r.OnAudit})
		}
		return out
	}
	lists := []any{}
	for _, l := range p.AllLists() {
		ignore := []any{}
		for _, entry := range l.Ignore {
			rules := []any{}
			for _, r := range entry.Rules {
				rules = append(rules, map[string]any{"constraint": r.Constraint.PrettyString(), "reason": optional(r.Reason), "block": r.OnBlock, "audit": r.OnAudit})
			}
			ignore = append(ignore, map[string]any{"package": entry.Package, "rules": rules})
		}
		entry := map[string]any{"name": l.Name, "block": l.Block, "audit": l.Audit, "ignore": ignore,
			"update": l.ShouldBlock(ScopeUpdate), "install": l.ShouldBlock(ScopeInstall),
			"flatBlock": reasons(l.FlatIgnoreFor(OnBlock)), "flatAudit": reasons(l.FlatIgnoreFor(OnAudit))}
		switch l.Name {
		case Advisories:
			entry["ignoreId"], entry["ignoreSeverity"] = ruleDump(l.IgnoreID), ruleDump(l.IgnoreSeverity)
			entry["listAudit"], entry["severityBlock"] = reasons(l.IgnoreListFor(OnAudit)), reasons(l.IgnoreSeverityFor(OnBlock))
		case Malware:
			entry["blockScope"] = l.BlockScope
			sources := []any{}
			for _, s := range l.IgnoreSource {
				sources = append(sources, s)
			}
			entry["ignoreSource"] = sources
		case Cooldown:
			entry["period"] = l.Period
		case Abandoned:
		default:
			entry["blockScope"] = l.BlockScope
			sources := []any{}
			for _, s := range l.Sources {
				sources = append(sources, s.List+" "+s.URL)
			}
			entry["sources"] = sources
		}
		lists = append(lists, entry)
	}
	names := func(ls []List) []any {
		out := []any{}
		for _, l := range ls {
			out = append(out, l.Name)
		}
		return out
	}
	u := p.IgnoreUnreachable
	return map[string]any{"enabled": p.Enabled, "lists": lists, "unreachable": []any{u.Audit, u.Install, u.Update},
		"blockUpdate": names(p.ActiveBlockFilterLists(ScopeUpdate)), "blockInstall": names(p.ActiveBlockFilterLists(ScopeInstall)),
		"auditLists": names(p.ActiveAuditFilterLists())}
}

func TestCooldownTimes(t *testing.T) {
	list := List{Name: Cooldown, Block: true, Period: 7 * 86400}
	now := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		released   time.Time
		within     bool
		long, abbr string
	}{
		{now.Add(-time.Hour), true, "6 days 23 hours", "6d 23h"},
		{now.Add(-7*24*time.Hour + 90*time.Second), true, "1 minute", "1m"},
		{now.Add(-7*24*time.Hour + 30*time.Second), true, "less than a minute", "<1m"},
		{now.Add(-8 * 24 * time.Hour), false, "1 day", "1d"},
	}
	for _, c := range cases {
		if got := list.WithinCooldown(c.released, now); got != c.within {
			t.Errorf("%v within: got %v", c.released, got)
		}
		if got := list.TimeUntilAvailable(c.released, now, false); got != c.long {
			t.Errorf("%v: got %q, want %q", c.released, got, c.long)
		}
		if got := list.TimeUntilAvailable(c.released, now, true); got != c.abbr {
			t.Errorf("%v short: got %q, want %q", c.released, got, c.abbr)
		}
	}
	if !strings.Contains(List{Name: Cooldown}.TimeUntilAvailable(now, now, false), "less") {
		t.Error("no period")
	}
}
