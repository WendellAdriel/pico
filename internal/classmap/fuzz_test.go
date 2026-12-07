package classmap

import (
	"regexp"
	"strings"
	"testing"
)

// The lexer and the cleaner walk PHP source by hand, so any input must finish without a panic, and every
// class found must be a name the declaration matcher accepts.
func FuzzClasses(f *testing.F) {
	for _, source := range sources {
		f.Add(source)
	}
	f.Add("<?php `x` class A {}")
	f.Add("<?php $a = <<<EOT\n{$b[\"`\"]}\nEOT;\nclass B {}")
	f.Fuzz(func(t *testing.T, source string) {
		for _, class := range Classes(source) {
			if class == "" || strings.ContainsAny(class, " \t\r\n") {
				t.Fatalf("%q: found class %q", source, class)
			}
		}
	})
}

// declarationKeywords is PhpFileParser's {\b(?:class|interface|trait|enum)\s}i in Go syntax: ASCII case
// classes, since PCRE without /u folds no other letters, and PCRE's \s, which includes \v.
var declarationKeywords = regexp.MustCompile(`\b(?:[cC][lL][aA][sS][sS]|[iI][nN][tT][eE][rR][fF][aA][cC][eE]|[tT][rR][aA][iI][tT]|[eE][nN][uU][mM])[\t\n\v\f\r ]`)

// The keyword count decides whether a file is cleaned at all, so it must count what Composer's pattern does.
func FuzzCountDeclarationKeywords(f *testing.F) {
	for _, source := range sources {
		f.Add(source)
	}
	for _, source := range []string{"class\v", "CLASS ", "subclass x", "_enum a", "1trait b", "classclass x", "\xffclass a", "claſs x", "enum\x00", "interface", "Trait\fTrait\tx"} {
		f.Add(source)
	}
	f.Fuzz(func(t *testing.T, source string) {
		if got, want := countDeclarationKeywords(source), len(declarationKeywords.FindAllStringIndex(source, -1)); got != want {
			t.Fatalf("%q: counted %d, the pattern matches %d", source, got, want)
		}
	})
}
