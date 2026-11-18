package transport

import (
	"os"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

// codingAgentEnvVars is Platform::CODING_AGENT_ENV_VARS: variables that coding agents set, in Composer's
// order, where the first one set wins.
var codingAgentEnvVars = []struct{ name, agent string }{
	{"AMP_CURRENT_THREAD_ID", "amp"},
	{"CODEBUDDY", "codebuddy"},
	{"CLAUDE_CODE_IS_COWORK", "cowork"},
	{"CLAUDECODE", "claude-code"},
	{"CLAUDE_CODE", "claude-code"},
	{"CURSOR_AGENT", "cursor"},
	{"CURSOR_SANDBOX", "cursor-cli"},
	{"QWEN_CODE", "qwen-code"},
	{"VECLI_DIR", "vecli"},
	{"GEMINI_CLI", "gemini-cli"},
	{"CODEX_SANDBOX", "codex"},
	{"CODEX_CI", "codex"},
	{"CODEX_THREAD_ID", "codex"},
	{"AUGMENT_AGENT", "augment"},
	{"KILO", "kilo-code"},
	{"OPENCODE_CLIENT", "opencode"},
	{"OPENCODE", "opencode"},
	{"CLINE_ACTIVE", "cline"},
	{"CLINE_TASK_ID", "cline"},
	{"ROO_CODE_TASK_ID", "roo-code"},
	{"CRUSH", "crush"},
	{"IFLOW_CLI", "iflow-cli"},
	{"TRAE_AI_SHELL_ID", "trae"},
	{"GOOSE_TERMINAL", "goose"},
	{"OZ_RUN_ID", "warp"},
	{"FIREBENDER_TERMINAL", "firebender"},
	{"GROK_SESSION_ID", "grok-build"},
	{"JUNIE_SHIM_PATH", "junie"},
	{"REPL_ID", "replit"},
	{"COPILOT_MODEL", "github-copilot"},
	{"COPILOT_ALLOW_ALL", "github-copilot"},
	{"COPILOT_GITHUB_TOKEN", "github-copilot"},
	{"COPILOT_CLI", "github-copilot"},
	{"ANTIGRAVITY_AGENT", "antigravity"},
	{"PI_CODING_AGENT", "pi"},
	{"MATTERHORN_SESSION_ID", "junie"},
	{"KIRO_AGENT_PATH", "kiro"},
}

// knownAIAgentNames is Platform::KNOWN_AI_AGENT_NAMES: AI_AGENT values and aliases.
var knownAIAgentNames = map[string]string{
	"amp": "amp", "amazonq": "amazon-q", "amazon-q": "amazon-q", "amazon-q-cli": "amazon-q",
	"antigravity": "antigravity", "augment": "augment", "augment-cli": "augment",
	"claude": "claude-code", "claude-code": "claude-code", "claudecode": "claude-code",
	"cline": "cline", "codebuddy": "codebuddy", "codex": "codex", "cowork": "cowork", "crush": "crush",
	"cursor": "cursor", "cursor-cli": "cursor-cli", "deepseek-harness": "deepseek-harness", "dsh": "deepseek-harness",
	"devin": "devin", "firebender": "firebender", "gemini": "gemini-cli", "gemini-cli": "gemini-cli",
	"github-copilot": "github-copilot", "github-copilot-cli": "github-copilot",
	"github_copilot_vscode_agent": "github-copilot", "github_copilot_app_agent": "github-copilot",
	"goose": "goose", "grok": "grok-cli", "grok-cli": "grok-cli", "grok-build": "grok-build",
	"hermes": "hermes", "hermes-agent": "hermes", "iflow": "iflow-cli", "iflow-cli": "iflow-cli",
	"junie": "junie", "kilo": "kilo-code", "kilo-code": "kilo-code", "kilocode": "kilo-code",
	"kiro": "kiro", "kiro-cli": "kiro", "openclaw": "openclaw", "opencode": "opencode", "openhands": "openhands",
	"pi": "pi", "qwen": "qwen-code", "qwen-code": "qwen-code", "qwencode": "qwen-code", "replit": "replit",
	"roo": "roo-code", "roo-code": "roo-code", "roocode": "roo-code", "trae": "trae", "v0": "v0",
	"vecli": "vecli", "vtcode": "vtcode", "warp": "warp", "oz": "warp",
}

var (
	agentSuffix     = lazyregexp.New(`[\t\n\v\f\r @/:][\s\S]*$`)
	agentVersion    = lazyregexp.New(`-?v?\d+(\.\d+)*$`)
	agentNameChars  = lazyregexp.New(`[^a-z-]+`)
	agentDashes     = lazyregexp.New(`-{2,}`)
	agentFalseValue = map[string]bool{"": true, "0": true, "false": true, "no": true, "off": true}
)

// devinMarker is the directory Devin mounts, as it sets no environment variable.
const devinMarker = "/opt/.devin"

// AIAgent is Platform::getAiAgent: the coding agent running Pico, or "" when a person runs it. An
// AI_AGENT value that names no known agent is used, cleaned up or as "unknown", only when no agent
// variable is set. lookup reads an environment variable.
func AIAgent(lookup func(string) (string, bool)) string {
	fallback := ""
	value, _ := lookup("AI_AGENT")
	// strtolower changes ASCII letters only, byte by byte.
	lower := []byte(strings.Trim(value, " \t\n\r\x00\x0b"))
	for i, c := range lower {
		if 'A' <= c && c <= 'Z' {
			lower[i] = c + 'a' - 'A'
		}
	}
	value = string(lower)
	if !agentFalseValue[value] {
		name, known := knownAIAgentNames[value]
		if !known {
			value = agentSuffix.ReplaceAllString(value, "")
			stripVersion := func(s string) string { return agentVersion.ReplaceAllString(s, "") }
			dashed := strings.ReplaceAll(value, "_", "-")
			name, known = knownAIAgentNames[stripVersion(dashed)]
			if !known {
				name, known = knownAIAgentNames[stripVersion(strings.SplitN(value, "_", 2)[0])]
			}
			value = stripVersion(dashed)
		}
		if known {
			return name
		}
		value = strings.Trim(agentDashes.ReplaceAllString(agentNameChars.ReplaceAllString(value, ""), "-"), "-")
		fallback = value[:min(len(value), 20)]
		if fallback == "" {
			fallback = "unknown"
		}
	}
	for _, v := range codingAgentEnvVars {
		if set, _ := lookup(v.name); set != "" {
			return v.agent
		}
	}
	if _, err := os.Stat(devinMarker); err == nil {
		return "devin"
	}
	return fallback
}
