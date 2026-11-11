package transport

import (
	"runtime"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

type agentTables struct {
	EnvVars [][2]string       `json:"envVars"`
	Names   map[string]string `json:"names"`
}

func TestAIAgentTablesMatchComposer(t *testing.T) {
	var want agentTables
	testphp.Composer(t, `
use Composer\Util\Platform;
$vars = [];
foreach (Platform::CODING_AGENT_ENV_VARS as $name => $agent) { $vars[] = [$name, $agent]; }
$names = (new ReflectionClassConstant(Platform::class, 'KNOWN_AI_AGENT_NAMES'))->getValue();
echo json_encode(['envVars' => $vars, 'names' => $names]);
`, nil, &want)
	if len(want.EnvVars) != len(codingAgentEnvVars) {
		t.Fatalf("%d agent variables, Composer has %d", len(codingAgentEnvVars), len(want.EnvVars))
	}
	for i, v := range codingAgentEnvVars {
		if want.EnvVars[i] != [2]string{v.name, v.agent} {
			t.Errorf("agent variable %d = %s %s, Composer %v", i, v.name, v.agent, want.EnvVars[i])
		}
	}
	if len(want.Names) != len(knownAIAgentNames) {
		t.Errorf("%d agent names, Composer has %d", len(knownAIAgentNames), len(want.Names))
	}
	for alias, name := range want.Names {
		if knownAIAgentNames[alias] != name {
			t.Errorf("agent name %q = %q, Composer %q", alias, knownAIAgentNames[alias], name)
		}
	}
}

func TestAIAgentMatchesComposer(t *testing.T) {
	cases := []map[string]string{
		{}, {"CLAUDECODE": ""}, {"AI_AGENT": "whatever"},
		{"CLAUDECODE": "1", "AI_AGENT": "cursor"}, {"CLAUDECODE": "1", "AI_AGENT": "Codex@1.0"},
		{"CLAUDECODE": "1", "AI_AGENT": "whatever"}, {"CLAUDECODE": "1", "AI_AGENT": "1"},
		{"CLAUDECODE": "1", "AI_AGENT": "false"}, {"CLAUDECODE": "1", "AI_AGENT": " "},
		{"CODEX_THREAD_ID": "abc", "CURSOR_AGENT": "1"}, {"CURSOR_AGENT": "", "CODEX_THREAD_ID": "abc"},
		{"CLAUDECODE": "1", "AMP_CURRENT_THREAD_ID": "T-123"}, {"CLAUDECODE": "1", "CODEBUDDY": "1"},
		{"GEMINI_CLI": "1", "QWEN_CODE": "1"}, {"OPENCODE": "1", "OPENCODE_CLIENT": "cli", "KILO": "1"},
		{"GEMINI_CLI": "1", "QWEN_CODE": "1", "AI_AGENT": "gemini"},
	}
	for _, v := range codingAgentEnvVars {
		cases = append(cases, map[string]string{v.name: "1"})
	}
	for _, value := range []string{
		"claude-code", " Claude ", "github_copilot_vscode_agent", "codex@0.5.1", "gemini-cli 1.2.3", "cursor/2.0",
		"opencode-1.2", "goose v1.0", "v0", "1", "New-Agent", "New_Agent2.0 (beta)", "roo_code", "claude-code_2-1-201_agent",
		"foo--9-bar", "foo-bar-1.2.3", "foo.bar!", strings.Repeat("a", 30), "42!", "dsh", "false", "OFF", "0", "  ",
		"Kodex", "codex\n", "codex\v2", "cod\x0bex", "Ünknown-Ägent", "a:b", "-v1", "ROO_code_v3", "kilo_",
		"x--", "--", "grok-v1.2.3.4", "claude\tcode", "OPENHANDS-2",
	} {
		cases = append(cases, map[string]string{"AI_AGENT": value})
	}
	var want []string
	testphp.Composer(t, `
use Composer\Util\Platform;
$out = [];
foreach ($input as $env) {
	foreach (array_merge(['AI_AGENT'], array_keys(Platform::CODING_AGENT_ENV_VARS)) as $name) { Platform::clearEnv($name); }
	foreach ($env as $name => $value) { Platform::putEnv((string) $name, $value); }
	$out[] = (string) Platform::getAiAgent();
}
echo json_encode($out);
`, cases, &want)
	for i, env := range cases {
		got := AIAgent(func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		})
		if got != want[i] {
			t.Errorf("AIAgent(%q) = %q, Composer %q", env, got, want[i])
		}
	}
}

func TestUserAgentFieldsFollowComposerOrder(t *testing.T) {
	got := UserAgent(UserAgentInfo{PHPVersion: "8.5.1", PlatformPHP: "8.2.0", CI: true, Agent: "claude-code", Command: "update"})
	if !strings.HasSuffix(got, "; PHP 8.5.1; Go "+strings.TrimPrefix(runtime.Version(), "go")+"; Platform-PHP 8.2.0; CI; agent:claude-code; cmd:update)") {
		t.Errorf("UserAgent = %q", got)
	}
	if got := UserAgent(UserAgentInfo{}); strings.Contains(got, "agent:") {
		t.Errorf("UserAgent without an agent = %q", got)
	}
}
