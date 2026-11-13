package classmap

import (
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
