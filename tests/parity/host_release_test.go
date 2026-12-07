package parity

import "testing"

// After the last PHP callback a command can run, Pico stops the PHP host, so the command-line scripts that
// follow, such as php artisan, run without it. A later callback keeps it, with its static state, until that one has run.
func TestTheHostStopsAfterTheLastPHPCallback(t *testing.T) {
	pico := Oracle{PHP: buildPico(t)}
	// The script's shell is Pico's child, as the host is, and the pattern does not match the shell's own command.
	const check = `pgrep -P $PPID -f 'bridge/hos[t][.]php' >/dev/null && echo host running >> trace.log || echo host stopped >> trace.log`
	for _, test := range []struct {
		name, postUpdate, want string
	}{
		{"no later callback", `"` + check + `"`, "count 1\nhost stopped\nhost stopped\n"},
		{"a later callback", `["App\\Hook::count", "` + check + `"]`, "count 1\nhost running\ncount 2\nhost stopped\n"},
	} {
		t.Run(test.name, func(t *testing.T) {
			pico.Home = t.TempDir()
			dir := t.TempDir()
			writeFile(t, dir, "composer.json", `{"name": "acme/app", "repositories": [{"packagist.org": false}],
				"autoload": {"psr-4": {"App\\": "src/"}},
				"scripts": {"post-autoload-dump": ["App\\Hook::count", "`+check+`"], "post-update-cmd": `+test.postUpdate+`}}`)
			writeFile(t, dir+"/src", "Hook.php", `<?php
namespace App;
class Hook {
    private static $count = 0;
    public static function count() {
        file_put_contents('trace.log', 'count '.++self::$count.PHP_EOL, FILE_APPEND);
    }
}`)
			runPico(t, pico, dir, "install")
			if got := string(readFile(t, dir, "trace.log")); got != test.want {
				t.Errorf("trace.log:\n%s\nwant:\n%s", got, test.want)
			}
		})
	}
}
