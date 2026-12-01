package ui

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A warning or error line that reaches stderr without a Notice has no Pico wording, so a terminal shows
// Composer's sentence in a plain card. Composer's text lives in a Notice's Composer field instead, or in
// an Event's Text.
func TestEveryTaggedMessageHasPicoWording(t *testing.T) {
	fset := token.NewFileSet()
	var bare []string
	err := filepath.WalkDir("../..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".cache" || d.Name() == "node_modules" || d.Name() == "tests" || strings.HasPrefix(d.Name(), ".")) && path != "../.." {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasPrefix(path, filepath.Join("..", "..", "internal", "ui")) {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		bare = append(bare, bareTaggedLiterals(fset, file)...)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(bare) > 0 {
		t.Errorf("%d warning or error lines have no Pico wording; send them through ui.Notice:\n%s", len(bare), strings.Join(bare, "\n"))
	}
}

// bareTaggedLiterals lists the string literals that start a message with <warning> or <error> outside
// a Composer, Text or Lead field.
func bareTaggedLiterals(fset *token.FileSet, file *ast.File) []string {
	var found []string
	var stack []ast.Node
	ast.Inspect(file, func(n ast.Node) bool {
		if n == nil {
			stack = stack[:len(stack)-1]
			return true
		}
		stack = append(stack, n)
		literal, ok := n.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		value, err := strconv.Unquote(literal.Value)
		if parent, ok := stack[len(stack)-2].(*ast.BinaryExpr); ok && parent.X != literal {
			return true
		}
		value = strings.TrimLeft(value, " \n")
		if err != nil || !strings.HasPrefix(value, "<warning>") && !strings.HasPrefix(value, "<error>") {
			return true
		}
		if !insideField(stack, "Composer", "Text", "Lead") && !insideNoticeCall(stack) {
			found = append(found, fset.Position(literal.Pos()).String())
		}
		return true
	})
	return found
}

func insideField(stack []ast.Node, names ...string) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		field, ok := stack[i].(*ast.KeyValueExpr)
		if !ok {
			continue
		}
		key, ok := field.Key.(*ast.Ident)
		if ok && slices.Contains(names, key.Name) {
			return true
		}
	}
	return false
}

// insideNoticeCall reports a literal given to ui.Warning, ui.Failure or ui.Note, to a helper whose name
// ends in Notice or starts with composer, assigned to a Composer, Text or Lead field, or kept in a
// variable or constant named composer….
func insideNoticeCall(stack []ast.Node) bool {
	for i := len(stack) - 1; i >= 0; i-- {
		switch node := stack[i].(type) {
		case *ast.ValueSpec:
			if strings.HasPrefix(node.Names[0].Name, "composer") {
				return true
			}
		case *ast.AssignStmt:
			for _, lhs := range node.Lhs {
				if field, ok := lhs.(*ast.SelectorExpr); ok && (field.Sel.Name == "Composer" || field.Sel.Name == "Text" || field.Sel.Name == "Lead") {
					return true
				}
				if name, ok := lhs.(*ast.Ident); ok && strings.HasPrefix(name.Name, "composer") {
					return true
				}
			}
		case *ast.CallExpr:
			switch fun := node.Fun.(type) {
			case *ast.Ident:
				if strings.HasSuffix(fun.Name, "Notice") || strings.HasPrefix(fun.Name, "composer") {
					return true
				}
			case *ast.SelectorExpr:
				if strings.HasSuffix(fun.Sel.Name, "Notice") {
					return true
				}
				if pkg, ok := fun.X.(*ast.Ident); ok && pkg.Name == "ui" && (fun.Sel.Name == "Warning" || fun.Sel.Name == "Failure" || fun.Sel.Name == "Note") {
					return true
				}
			}
		}
	}
	return false
}
