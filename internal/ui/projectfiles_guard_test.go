package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
)

// dependencyFileMentions are card phrases about a dependency's or Composer's own files, which keep their names.
var dependencyFileMentions = []string{
	"no composer.json", "its composer.json", "own composer.json", "without composer.json", "composer.lock entries",
	"current composer.lock", "Converts composer.json into pico.yaml", "pico.yaml or composer.json",
	// The line init adds to .gitattributes, as Composer writes it.
	"composer.lock export-ignore",
}

// Pico's cards name the project's own files through ManifestName and LockName, so a pico.yaml project never
// reads about a composer.json it doesn't edit.
func TestCardsNameTheProjectsFilesThroughTheHelper(t *testing.T) {
	fset := token.NewFileSet()
	var hardcoded []string
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".cache" || d.Name() == "node_modules" || d.Name() == "tests" || strings.HasPrefix(d.Name(), ".")) && path != "../.." {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		for _, part := range cardParts(file) {
			ast.Inspect(part, func(n ast.Node) bool {
				literal, ok := n.(*ast.BasicLit)
				if ok && literal.Kind == token.STRING && namesComposerFile(literal.Value) {
					hardcoded = append(hardcoded, fset.Position(literal.Pos()).String()+": "+literal.Value)
				}
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(hardcoded) > 0 {
		t.Errorf("%d card texts name composer.json or composer.lock; use ui.ManifestName or ui.LockName:\n%s", len(hardcoded), strings.Join(hardcoded, "\n"))
	}
}

// cardParts are the expressions that become card text: every argument after Composer's text in Warning,
// Failure, Note and their warn and report wrappers, titled and Try arguments, and Title, Body, Try, Note and Label values.
func cardParts(file *ast.File) []ast.Node {
	var parts []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.CallExpr:
			fun, ok := node.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			switch fun.Sel.Name {
			case "Warning", "Failure", "Note", "warn", "report":
				for _, arg := range node.Args[min(1, len(node.Args)):] {
					parts = append(parts, arg)
				}
			case "WithTry", "titled":
				for _, arg := range node.Args {
					parts = append(parts, arg)
				}
			}
		case *ast.KeyValueExpr:
			if key, ok := node.Key.(*ast.Ident); ok && cardField(key.Name) {
				parts = append(parts, node.Value)
			}
		case *ast.AssignStmt:
			for i, target := range node.Lhs {
				if field, ok := target.(*ast.SelectorExpr); ok && cardField(field.Sel.Name) && i < len(node.Rhs) {
					parts = append(parts, node.Rhs[i])
				}
			}
		}
		return true
	})
	return parts
}

func cardField(name string) bool {
	return name == "Title" || name == "Body" || name == "Try" || name == "Note" || name == "Label"
}

func namesComposerFile(literal string) bool {
	if !strings.Contains(literal, "composer.json") && !strings.Contains(literal, "composer.lock") {
		return false
	}
	for _, mention := range dependencyFileMentions {
		if strings.Contains(literal, mention) {
			return false
		}
	}
	return true
}
