package script

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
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

type askedClasses struct{ asked []string }

func (a *askedClasses) Run(*Dispatcher, *Event, string) (int, error) { return 0, nil }

func (a *askedClasses) CommandClass(_ *Dispatcher, _, class, _ string) (*PluginCommand, error) {
	a.asked = append(a.asked, class)
	return nil, nil
}

// A script such as "phpunit" must not start PHP: only a name the root's autoload rules could load asks, and
// every name Composer's createLoader could load does.
func TestCommandClassAsksPHPOnlyForLoadableNames(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	write := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "database/seeders/DatabaseSeeder.php"), "<?php\nclass DatabaseSeeder {}\n")
	write(filepath.Join(dir, "database/seeders/notes.txt"), "class Notes {}\n")
	write(filepath.Join(dir, "database/seeders/Base.php"), "<?php\nuse PHPUnit\\Framework\\TestCase;\n// runs phpunit\nabstract class Base extends TestCase {}\n")
	write(filepath.Join(dir, "lib/Zero/Greet.php"), "<?php\n")
	write(filepath.Join(dir, "fallback/Fallback.php"), "<?php\n")
	write(filepath.Join(dir, "dev/DevOnly.php"), "<?php\n")
	write(filepath.Join(dir, "app/Phpunit.php"), "<?php\n")
	write(filepath.Join(outside, "linked/Linked.php"), "<?php\nfinal class Linked {}\n")
	write(filepath.Join(outside, "absolute/Absolute.php"), "<?php\nenum Absolute {}\n")
	// Composer's classmap follows a symlinked folder inside a listed one, and a listed symlink to a folder.
	for link, target := range map[string]string{"database/seeders/more": "linked", "tools": "linked"} {
		if err := os.Symlink(filepath.Join(outside, target), filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	autoload, err := phpjson.Decode([]byte(`{"psr-4": {"App\\": "app/", "\\": "fallback/"}, "psr-0": {"Zero_": "lib/"},
		"classmap": ["database/seeders", "tools", `+strconv.Quote(filepath.Join(outside, "absolute"))+`]}`), true)
	if err != nil {
		t.Fatal(err)
	}
	classes := &askedClasses{}
	d := &Dispatcher{Dir: dir, RunScripts: true, PHPCode: classes, Autoload: autoload}
	for _, class := range []string{
		"phpunit", "Phpunit", "TestCase", "databaseseeder", "Notes", "Zero_Greet", "Zero_Missing", "Fallback", `\Fallback`,
		"DevOnly", "Linked", "Absolute", `App\Command`, "echo hi",
	} {
		if _, err := d.CommandClass("script", class, ""); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{"databaseseeder", "Zero_Greet", "Fallback", `\Fallback`, "Linked", "Absolute", `App\Command`}
	if !slices.Equal(classes.asked, want) {
		t.Errorf("asked PHP about %q, want %q", classes.asked, want)
	}
	d.RunScripts, classes.asked = false, nil
	if _, err := d.CommandClass("script", `App\Command`, ""); err != nil || classes.asked != nil {
		t.Errorf("--no-scripts asked PHP about %q (%v)", classes.asked, err)
	}
}
