package script

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

var quotingInputs = []string{
	"", "plain", "with space", "it's", `say "hi"`, `C:\path\`, `C:\dir with space\`, "a,b", "100%", "%PATH%",
	"!var!", "a&b|c", "(x)", "^caret", "new\nline", "tab\there", "\uff02quoted\uff02", `\"`, "x\\\n",
}

func TestEscapeMatchesComposer(t *testing.T) {
	var want []string
	testphp.Composer(t, `echo json_encode(array_map([Composer\Util\ProcessExecutor::class, 'escape'], $input));`, quotingInputs, &want)
	for i, input := range quotingInputs {
		if got := Escape(input); got != want[i] {
			t.Errorf("escape(%q) = %q, Composer %q", input, got, want[i])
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
		if got := symfonyEscape(input); got != want[i] {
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
