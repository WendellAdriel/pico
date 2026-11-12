package resolve

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

var (
	fuzzNames    = []string{"a/a", "b/b", "c/c", "d/d"}
	fuzzVersions = []string{"1.0.0", "1.1.0", "2.0.0", "2.1.0-beta1"}
	fuzzOps      = []version.Op{version.OpEQ, version.OpGE, version.OpLT, version.OpNE}
	fuzzLinks    = []string{packages.Require, packages.Conflict, packages.Replace, packages.Provide}
)

// The solver must not panic on any package graph, and a solution it returns must satisfy every requirement.
func FuzzSolver(f *testing.F) {
	f.Add([]byte{0x00, 0x15, 0x24, 0x31, 0x4a, 0x52, 0x63, 0x77}, []byte{0x01, 0x12})
	f.Add([]byte{0x01, 0x16, 0x10, 0x25, 0x33, 0x40, 0x5f, 0x6e, 0x71, 0x0c}, []byte{0x00, 0x21})
	f.Add([]byte{0x07, 0x2b, 0x13, 0x3c, 0x0d, 0x4f, 0x52, 0x68}, []byte{0x03, 0x13, 0x22})
	f.Fuzz(func(t *testing.T, graph, requires []byte) {
		if len(graph) > 64 || len(requires) > 8 {
			return
		}
		first := solveFuzzGraph(t, graph, requires)
		if second := solveFuzzGraph(t, graph, requires); first != second {
			t.Fatalf("the solver is not deterministic:\n%s\n---\n%s", first, second)
		}
	})
}

// solveFuzzGraph decodes byte pairs into packages and links, solves, checks the solution, and
// returns the operations or problem text so two runs can be compared.
func solveFuzzGraph(t *testing.T, graph, requires []byte) string {
	repo, err := repository.NewArray()
	if err != nil {
		t.Fatal(err)
	}
	var current *packages.Package
	var all []*packages.Package
	for i := 0; i+1 < len(graph); i += 2 {
		head, body := graph[i], graph[i+1]
		if head&0x80 == 0 || current == nil {
			name, prettyVersion := fuzzNames[head&3], fuzzVersions[head>>2&3]
			if slices.ContainsFunc(all, func(pkg *packages.Package) bool {
				return pkg.Name() == name && pkg.PrettyVersion() == prettyVersion
			}) {
				continue
			}
			current = testPackage(t, name, prettyVersion)
			all = append(all, current)
			if err := repo.AddPackage(current); err != nil {
				t.Fatal(err)
			}
		}
		linkType := fuzzLinks[body>>6&3]
		target := fuzzNames[body>>4&3]
		links := current.Links(linkType)
		if target == current.Name() || slices.ContainsFunc(links, func(l *packages.Link) bool { return l.Target == target }) {
			continue
		}
		setLinks(current, linkType, append(links, link(current.Name(), target, fuzzConstraint(t, body), linkType))...)
	}

	locked := repository.NewLock()
	request := NewRequest(locked)
	requested := map[string]bool{}
	for _, b := range requires {
		name := fuzzNames[b>>4&3]
		if requested[name] {
			continue
		}
		requested[name] = true
		if err := request.RequireName(name, fuzzConstraint(t, b)); err != nil {
			t.Fatal(err)
		}
	}
	set := NewRepositorySet("dev", nil, nil, nil, nil, nil)
	for _, r := range []repository.Repository{repo, locked} {
		if err := set.AddRepository(r); err != nil {
			t.Fatal(err)
		}
	}
	pool, err := set.CreatePool(request, PoolOptions{})
	if err != nil {
		t.Fatal(err)
	}
	transaction, err := NewSolver(NewDefaultPolicy(false, false, nil), pool, nil).Solve(request, platform.IgnoreNothing())
	if problems, ok := errors.AsType[*SolverProblemsError](err); ok {
		return problems.PrettyString(ProblemContext{RepositorySet: set, Request: request, Pool: pool}, false)
	}
	if typeError, ok := errors.AsType[phpTypeError](err); ok {
		return typeError.Error()
	}
	if err != nil {
		t.Fatal(err)
	}
	result := transaction.ResultPackages()
	checkFuzzSolution(t, pool, request, result)
	var out string
	for _, operation := range transaction.Operations() {
		out += operation.Show(false) + "\n"
	}
	return out
}

func fuzzConstraint(t *testing.T, b byte) version.Constraint {
	normalized, err := version.Normalize(fuzzVersions[b>>2&3])
	if err != nil {
		t.Fatal(err)
	}
	return version.NewSingle(fuzzOps[b&3], normalized)
}

func checkFuzzSolution(t *testing.T, pool *Pool, request *Request, result []packages.Interface) {
	satisfied := func(name string, constraint version.Constraint) bool {
		return slices.ContainsFunc(result, func(pkg packages.Interface) bool { return pool.Match(pkg, name, constraint) })
	}
	names := map[string]bool{}
	for _, pkg := range result {
		if names[pkg.Name()] {
			t.Fatalf("the solution installs %s twice", pkg.Name())
		}
		names[pkg.Name()] = true
	}
	for _, require := range request.Requires() {
		if !satisfied(require.Name, require.Constraint) {
			t.Fatalf("the solution does not satisfy the request for %s %s", require.Name, require.Constraint)
		}
	}
	for _, pkg := range result {
		for _, require := range pkg.Links(packages.Require) {
			if !satisfied(require.Target, require.Constraint) {
				t.Fatalf("%s requires %s %s, which the solution lacks", describeFuzzPackage(pkg), require.Target, require.Constraint)
			}
		}
		for _, conflict := range pkg.Links(packages.Conflict) {
			if slices.ContainsFunc(result, func(other packages.Interface) bool {
				return other != pkg && other.Name() == conflict.Target && conflict.Constraint.Matches(version.NewSingle(version.OpEQ, other.Version()))
			}) {
				t.Fatalf("%s conflicts with an installed %s", describeFuzzPackage(pkg), conflict.Target)
			}
		}
	}
}

func describeFuzzPackage(pkg packages.Interface) string {
	return fmt.Sprintf("%s %s", pkg.Name(), pkg.PrettyVersion())
}
