package bridge

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// composerConstruction matches the ways host code could hand project loading, plugin loading or event
// dispatch to Composer: its Factory's builders, its own dispatcher or plugin manager, a PHAR or a binary.
var composerConstruction = regexp.MustCompile(`new (?:EventDispatcher|PluginManager)\(|Factory::create(?:Composer|Global|Config)?\b|Factory::createGlobalComposer|->createComposer\(|->createGlobalComposer\(|new Factory\b|Phar::loadPhar|composer\.phar|(?:exec|passthru|system|proc_open|popen|->execute)\s*\(\s*\[?\s*['"][^'"]*composer`)

func TestHostNeverBuildsComposerThroughComposer(t *testing.T) {
	err := fs.WalkDir(Files, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := Files.ReadFile(path)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			code := strings.TrimSpace(line)
			if strings.HasPrefix(code, "*") || strings.HasPrefix(code, "/*") || strings.HasPrefix(code, "//") {
				continue
			}
			if composerConstruction.MatchString(code) {
				t.Errorf("%s:%d hands construction to Composer: %s", path, i+1, code)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
