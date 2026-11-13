package classmap

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// sources are PHP files that stress the lexer and the cleaner.
var sources = map[string]string{
	"plain.php":        "<?php\nnamespace Acme\\Lib;\n\nfinal class Thing extends Base implements I {}\ninterface I {}\ntrait T {}\nenum Suit: string { case A = 'a'; }\n",
	"comments.php":     "<?php\n// class Fake {}\n# class Hashed {}\n/* class Block {} */\n/** class Doc {} */\nclass Real { #[Attr] public $x; }\n// ?> class AfterClose {}\n",
	"strings.php":      "<?php\n$a = 'class Q {}'; $b = \"class R {$x['k']} \\\" class S\"; $c = `class T`;\nclass U { const X = \"{$y->z(\"class V\")}\"; }\n",
	"heredoc.php":      "<?php\n$h = <<<EOT\nclass InHeredoc {}\n  {$a} ${b}\nEOT;\n$n = <<<'NOW'\nclass InNowdoc {}\nNOW\n;\nclass AfterHeredoc {}\n$i = <<<\"IND\"\n    class Indented {}\n    IND, 1;\nclass Last {}\n",
	"multi_ns.php":     "<?php\nnamespace A {\n  class One {}\n}\nnamespace B\\C {\n  class Two {}\n}\nnamespace {\n  class Global_ {}\n}\n",
	"html.php":         "<html>class NotPhp {}</html>\n<?php class InPhp {} ?>\nclass Outside {}\n<?= 'x' ?>\n<?php\ninterface Again {}\n",
	"keywords.php":     "<?php\n$x = Foo::class; $y->class; $class = new class {};\nclass extends {}\nabstract class Abs {}\nCLASS Upper {}\nfunction f(): void { yield  from g(); return (  int  )$a; }\n",
	"single.php":       "<?php\n/** Doc */\nnamespace Only;\n\nclass Single\n{\n    public function enum() { return 'interface X'; }\n}\n",
	"xhp.php":          "<?php\nclass :x:frag-ment {}\n",
	"empty.php":        "",
	"crlf.php":         "<?php\r\nnamespace Win\\Dows;\r\nclass Crlf\r\n{\r\n}\r\n$h = <<<EOT\r\nclass Not {}\r\nEOT;\r\n",
	"unterminated.php": "<?php\nclass Before {}\n/* never closed class After {}\n",
	"namespaces.php":   "<?php\nnamespace\\foo();\nnamespace  Spaced \\ Name ;\nclass InSpaced {}\n",
	"shebang.php":      "#!/usr/bin/env php\n<?php\nclass Script {}\n",
}

func writeSources(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range sources {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

type parsed struct {
	Strip   string `json:"strip"`
	Classes string `json:"classes"`
}

const parseScript = `
	$out = [];
	foreach ($input as $path) {
		$out[$path] = ['strip' => hash('sha256', php_strip_whitespace($path)), 'classes' => hash('sha256', implode("\n", Composer\ClassMapGenerator\PhpFileParser::findClasses($path)))];
	}
	echo json_encode($out, JSON_INVALID_UTF8_SUBSTITUTE);
`

func compareWithComposer(t *testing.T, paths []string) {
	t.Helper()
	var want map[string]parsed
	testphp.Composer(t, parseScript, paths, &want)
	if len(want) != len(paths) {
		t.Fatalf("Composer parsed %d of %d files", len(want), len(paths))
	}
	failures := 0
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stripped := sha256.Sum256([]byte(stripWhitespace(string(data))))
		if hex.EncodeToString(stripped[:]) != want[path].Strip {
			t.Errorf("%s: php_strip_whitespace differs", path)
			failures++
		}
		got := Classes(string(data))
		if sum := sha256.Sum256([]byte(strings.Join(got, "\n"))); hex.EncodeToString(sum[:]) != want[path].Classes {
			t.Errorf("%s: classes %q differ from Composer's", path, got)
			failures++
		}
		if failures > 20 {
			t.Fatal("too many differences")
		}
	}
}

// Each tricky file must strip to the same bytes and give the same classes as Composer.
func TestClassesMatchComposer(t *testing.T) {
	dir := writeSources(t)
	var paths []string
	for name := range sources {
		paths = append(paths, filepath.Join(dir, name))
	}
	slices.Sort(paths)
	compareWithComposer(t, paths)
}

// PICO_CLASSMAP_CORPUS names vendor directories to compare file by file, such as Laravel's and Symfony's.
func TestClassesMatchComposerOnCorpus(t *testing.T) {
	roots := filepath.SplitList(os.Getenv("PICO_CLASSMAP_CORPUS"))
	if len(roots) == 0 || roots[0] == "" {
		t.Skip("PICO_CLASSMAP_CORPUS is not set")
	}
	var paths []string
	for _, root := range roots {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error { // #nosec G703 -- a corpus the test environment names.
			if err == nil && !d.IsDir() && filepath.Ext(path) == ".php" {
				paths = append(paths, path)
			}
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for start := 0; start < len(paths); start += 2000 {
		compareWithComposer(t, paths[start:min(start+2000, len(paths))])
	}
	t.Logf("compared %d files", len(paths))
}
