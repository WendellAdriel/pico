package script

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var quotingInputs = []string{
	"", "plain", "with space", "it's", `say "hi"`, `C:\path\`, `C:\dir with space\`, "a,b", "100%", "%PATH%",
	"!var!", "a&b|c", "(x)", "^caret", "new\nline", "tab\there", "\uff02quoted\uff02", `\"`, "x\\\n",
}

func TestEscapeMatchesComposer(t *testing.T) {
	for _, windows := range []bool{false, true} {
		var want []string
		define := ""
		if windows {
			define = "define('PHP_WINDOWS_VERSION_BUILD', 1);"
		}
		testphp.Composer(t, define+`echo json_encode(array_map([Composer\Util\ProcessExecutor::class, 'escape'], $input));`, quotingInputs, &want)
		for i, input := range quotingInputs {
			// A simulated Windows still runs Linux's escapeshellarg(''), which real Windows PHP answers with "".
			if windows && input == "" {
				continue
			}
			if got := escapeFor(input, windows); got != want[i] {
				t.Errorf("windows=%v escape(%q) = %q, Composer %q", windows, input, got, want[i])
			}
		}
	}
}

func TestSymfonyEscapeMatchesProcess(t *testing.T) {
	var want []string
	testphp.Composer(t, `
		$escape = new ReflectionMethod(Symfony\Component\Process\Process::class, 'escapeArgument');
		$escape->setAccessible(true);
		$process = new Symfony\Component\Process\Process(['true']);
		echo json_encode(array_map(function ($arg) use ($escape, $process) { return $escape->invoke($process, $arg); }, $input));`, quotingInputs, &want)
	for i, input := range quotingInputs {
		if got := symfonyEscape(input, false); got != want[i] {
			t.Errorf("symfonyEscape(%q) = %q, Symfony %q", input, got, want[i])
		}
	}
}

func TestSplitScriptArgsMatchesComposer(t *testing.T) {
	inputs := []string{
		"build", "build --flag value", `test "with space" 'single quoted'`, `a"b c"d`, `x "unclosed`,
		"tab\targ\vvertical", `mixed "a 'b' c" 'd "e" f'`, `@additional_args`, `  leading  spaces  `, `""`,
	}
	var want [][]string
	testphp.Composer(t, `
		$split = new ReflectionMethod(Composer\EventDispatcher\EventDispatcher::class, 'splitScriptArgs');
		$split->setAccessible(true);
		echo json_encode(array_map(function ($command) use ($split) { return $split->invoke(null, $command); }, $input));`, inputs, &want)
	for i, input := range inputs {
		got := splitScriptArgs(input)
		if len(got) == 0 && len(want[i]) == 0 {
			continue
		}
		if !slices.Equal(got, want[i]) {
			t.Errorf("splitScriptArgs(%q) = %q, Composer %q", input, got, want[i])
		}
	}
}

func TestPrepareWindowsCommandLineMatchesProcess(t *testing.T) {
	inputs := []string{`php "a b"`, `echo "x""y"`, `run "^%"PATH"^%"`, `say "line!LF!two"`, `plain`, `"a" "a"`}
	type prepared struct {
		Line string            `json:"line"`
		Env  map[string]string `json:"env"`
	}
	var want []prepared
	testphp.Composer(t, `
		$prepare = new ReflectionMethod(Symfony\Component\Process\Process::class, 'prepareWindowsCommandLine');
		$prepare->setAccessible(true);
		$process = new Symfony\Component\Process\Process(['true']);
		$pipes = new ReflectionProperty(Symfony\Component\Process\Process::class, 'processPipes');
		$pipes->setAccessible(true);
		$pipes->setValue($process, new class { public function getFiles(): array { return []; } });
		$out = [];
		foreach ($input as $command) {
			$env = [];
			$line = $prepare->invokeArgs($process, [$command, &$env]);
			$line = preg_replace('{^.*? /V:ON /E:ON /D /C \((.*)\)$}s', '$1', $line);
			$names = [];
			foreach (array_keys($env) as $i => $name) { $names[$name] = 'V'.($i + 1); }
			$out[] = ['line' => strtr($line, $names), 'env' => (object) array_combine(array_values($names), array_values($env))];
		}
		echo json_encode($out);`, inputs, &want)
	for i, input := range inputs {
		var env []string
		line := prepareWindowsCommandLine(input, &env)
		names := map[string]string{}
		got := prepared{Env: map[string]string{}}
		for j, pair := range env {
			name, value, _ := strings.Cut(pair, "=")
			names["!"+name+"!"] = "!V" + strconv.Itoa(j+1) + "!"
			got.Env["V"+strconv.Itoa(j+1)] = value
		}
		for from, to := range names {
			line = strings.ReplaceAll(line, from, to)
		}
		got.Line = line
		if got.Line != want[i].Line || !maps.Equal(got.Env, want[i].Env) {
			t.Errorf("prepareWindowsCommandLine(%q) = %+v, Symfony %+v", input, got, want[i])
		}
	}
}
