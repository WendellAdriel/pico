package exclude

import "testing"

// Any glob from a .gitattributes or archive exclude must compile to a pattern the backtracking matcher can
// run on any path without a panic.
func FuzzGlobPatterns(f *testing.F) {
	for _, seed := range []string{"/tests", "*.md", "**/fixtures/**", "!/keep", "{a,b}/*.php", "[abc]?x", "\\*", "a//b/", "**"} {
		f.Add(seed, "tests/unit/a.php")
	}
	f.Fuzz(func(t *testing.T, glob, path string) {
		p, err := compile(globToRegex(glob))
		if err != nil {
			return
		}
		p.match(path)
	})
}
