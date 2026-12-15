package main

import (
	"bufio"
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestNoProductionCodeRunsComposer keeps the release claim that Pico never runs Composer: no package the
// binary is built from may load the PHAR helper or start composer or a .phar through os/exec. Only the
// parity oracle and the bench, which the binary doesn't import, run Composer.
func TestNoProductionCodeRunsComposer(t *testing.T) {
	list := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f", "{{.ImportPath}}\t{{.Dir}}\t{{.Module}}\t{{join .GoFiles \",\"}}", ".") // #nosec G204 -- lists this package's dependencies.
	out, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	const module = "github.com/WendellAdriel/pico"
	checked := 0
	scanner := bufio.NewScanner(bytes.NewReader(out))
	for scanner.Scan() {
		fields := strings.Split(scanner.Text(), "\t")
		importPath, dir, files := fields[0], fields[1], fields[3]
		if fields[2] != module {
			continue
		}
		if strings.HasPrefix(importPath, module+"/tests/") || importPath == module+"/internal/testphp" {
			t.Errorf("the pico binary depends on %s, which runs Composer for tests", importPath)
		}
		for name := range strings.SplitSeq(files, ",") {
			if name != "" {
				checked++
				checkNoComposerExec(t, filepath.Join(dir, name))
			}
		}
	}
	if checked == 0 {
		t.Fatalf("go list found no files of %s\n%s", module, out)
	}
}

// checkNoComposerExec fails for an os/exec call in path whose literal arguments name composer or a .phar.
func checkNoComposerExec(t *testing.T, path string) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	execName := ""
	for _, spec := range file.Imports {
		if spec.Path.Value == `"os/exec"` {
			execName = "exec"
			if spec.Name != nil {
				execName = spec.Name.Name
			}
		}
	}
	if execName == "" {
		return
	}
	ast.Inspect(file, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != execName {
			return true
		}
		for _, arg := range call.Args {
			lit, ok := arg.(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				continue
			}
			value, err := strconv.Unquote(lit.Value)
			if err != nil {
				continue
			}
			base := strings.ToLower(filepath.Base(value))
			if base == "composer" || strings.HasSuffix(base, ".phar") {
				t.Errorf("%s: exec.%s starts %q; Pico must not run Composer", fset.Position(call.Pos()), sel.Sel.Name, value)
			}
		}
		return true
	})
}
