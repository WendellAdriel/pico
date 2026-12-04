package parity

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/version"
)

type solverPackage struct {
	Name    string                       `json:"name"`
	Version string                       `json:"version"`
	Links   map[string]map[string]string `json:"links,omitempty"`
	Fix     bool                         `json:"fix,omitempty"`
	Lock    bool                         `json:"lock,omitempty"`
}

type solverCase struct {
	Packages         []solverPackage   `json:"packages"`
	Locked           []solverPackage   `json:"locked"`
	Requires         map[string]string `json:"requires"`
	MinimumStability string            `json:"minimumStability"`
	PreferStable     bool              `json:"preferStable"`
	PreferLowest     bool              `json:"preferLowest"`
	Optimize         bool              `json:"optimize"`
}

type solverOutcome struct {
	Operations []string `json:"operations,omitempty"`
	Problems   string   `json:"problems,omitempty"`
	Error      string   `json:"error,omitempty"`
}

var (
	solverNames       = []string{"a/a", "a/b", "b/a", "c/c", "d/d"}
	solverVersions    = []string{"1.0.0", "1.1.0", "1.2.0", "2.0.0", "2.1.0-beta1", "2.1.0-RC1", "3.0.0-alpha2", "dev-main"}
	solverConstraints = []string{"*", "*", "^1.0", "^1.0", "~1.1", "1.0.0", ">=1.1 <2.0", "!=1.1.0", "^2.0", "<2.0 || ^3.0", "dev-main", ">=2.1.0-beta1"}
	solverLinkTypes   = []string{packages.Require, packages.Require, packages.Require, packages.Conflict, packages.Replace, packages.Provide}
	solverStabilities = []string{"stable", "RC", "beta", "alpha", "dev", "dev"}
)

// TestSolverMatchesComposer solves generated package graphs with Pico and the pinned Composer
// and requires the same operations, problem text, or error for each.
func TestSolverMatchesComposer(t *testing.T) {
	oracle := pinnedOracle(t)
	cases := append(fixedSolverCases(), generateSolverCases(rand.New(rand.NewPCG(6, 2026)), 3000)...) // #nosec G404 -- seeded, repeatable test data.
	input := filepath.Join(t.TempDir(), "cases.json")
	data, err := json.Marshal(cases)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(input, data, 0o600); err != nil {
		t.Fatal(err)
	}
	// Warnings Composer's solver raises for some generated graphs go to stderr, whatever php.ini says.
	output, err := exec.CommandContext(context.Background(), oracle.PHP, "-d", "display_errors=stderr", filepath.Join("testdata", "solver.php"), oracle.Phar, input).Output() // #nosec G204 -- the pinned oracle and a test file.
	if err != nil {
		t.Fatalf("the Composer solver script failed: %v", err)
	}
	var want []solverOutcome
	if err := json.Unmarshal(output, &want); err != nil {
		t.Fatalf("decoding Composer's results: %v\n%.500s", err, output)
	}
	if len(want) != len(cases) {
		t.Fatalf("Composer returned %d results for %d cases", len(want), len(cases))
	}

	outcomes := map[string]int{}
	for i, c := range cases {
		got := solveWithPico(t, c)
		switch {
		case got.Problems != "":
			outcomes["problems"]++
		case got.Error != "":
			outcomes["error"]++
		default:
			outcomes["solved"]++
		}
		if !slices.Equal(got.Operations, want[i].Operations) || got.Problems != want[i].Problems || got.Error != want[i].Error {
			caseJSON, _ := json.Marshal(c)
			t.Errorf("case %d differs\ncase: %s\npico: %+v\ncomposer: %+v", i, caseJSON, got, want[i])
		}
	}
	t.Logf("outcomes: %v", outcomes)
	// A generator that only produces failures, or only successes, would compare little.
	if outcomes["solved"] < len(cases)/5 || outcomes["problems"] < len(cases)/5 {
		t.Errorf("unbalanced cases: %v", outcomes)
	}
}

// fixedSolverCases are graphs the generator does not reach that once rendered differently from Composer.
func fixedSolverCases() []solverCase {
	requires := func(target, constraint string) map[string]map[string]string {
		return map[string]map[string]string{packages.Require: {target: constraint}}
	}
	return []solverCase{{
		// One problem template shared by a package with several versions and a package with one:
		// Composer keeps the singular "require" for every package after the first plural one.
		Packages: []solverPackage{
			{Name: "x/x", Version: "1.0.0", Links: requires("a/a", "*")},
			{Name: "x/x", Version: "1.1.0", Links: requires("b/b", "*")},
			{Name: "a/a", Version: "1.0.0", Links: requires("c/c", "^2.0")},
			{Name: "a/a", Version: "1.1.0", Links: requires("c/c", "^2.0")},
			{Name: "b/b", Version: "1.0.0", Links: requires("c/c", "^2.0")},
			{Name: "c/c", Version: "1.0.0"},
		},
		Requires:         map[string]string{"x/x": "*"},
		MinimumStability: "stable",
	}}
}

func generateSolverCases(rng *rand.Rand, count int) []solverCase {
	pick := func(list []string) string { return list[rng.IntN(len(list))] }
	makePackage := func(name string) solverPackage {
		pkg := solverPackage{Name: name, Version: pick(solverVersions)}
		for range rng.IntN(4) {
			linkType, target := pick(solverLinkTypes), pick(solverNames)
			if target == name {
				continue
			}
			if pkg.Links == nil {
				pkg.Links = map[string]map[string]string{}
			}
			if pkg.Links[linkType] == nil {
				pkg.Links[linkType] = map[string]string{}
			}
			pkg.Links[linkType][target] = pick(solverConstraints)
		}
		return pkg
	}
	cases := make([]solverCase, count)
	for i := range cases {
		c := solverCase{
			Requires:         map[string]string{},
			MinimumStability: pick(solverStabilities),
			PreferStable:     rng.IntN(2) == 0,
			PreferLowest:     rng.IntN(3) == 0,
			Optimize:         rng.IntN(2) == 0,
		}
		seen := map[string]bool{}
		for range 3 + rng.IntN(10) {
			pkg := makePackage(pick(solverNames))
			if key := pkg.Name + " " + pkg.Version; !seen[key] {
				seen[key] = true
				c.Packages = append(c.Packages, pkg)
			}
		}
		lockedNames := map[string]bool{}
		for range rng.IntN(3) {
			pkg := makePackage(pick(solverNames))
			if lockedNames[pkg.Name] {
				continue
			}
			lockedNames[pkg.Name] = true
			switch rng.IntN(3) {
			case 0:
				pkg.Fix = true
			case 1:
				pkg.Lock = true
			}
			c.Locked = append(c.Locked, pkg)
		}
		for range 1 + rng.IntN(3) {
			c.Requires[c.Packages[rng.IntN(len(c.Packages))].Name] = pick(solverConstraints)
		}
		cases[i] = c
	}
	return cases
}

func solveWithPico(t *testing.T, c solverCase) solverOutcome {
	t.Helper()
	repo, err := repository.NewArray()
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range c.Packages {
		if err := repo.AddPackage(newSolverPackage(t, spec)); err != nil {
			t.Fatal(err)
		}
	}
	locked := repository.NewLock()
	request := resolve.NewRequest(locked)
	for _, spec := range c.Locked {
		pkg := newSolverPackage(t, spec)
		if err := locked.AddPackage(pkg); err != nil {
			t.Fatal(err)
		}
		switch {
		case spec.Fix:
			request.FixPackage(pkg)
		case spec.Lock:
			request.LockPackage(pkg)
		}
	}
	// Composer iterates the decoded JSON object in document order, which json.Marshal sorts by key.
	for _, name := range slices.Sorted(maps.Keys(c.Requires)) {
		if err := request.RequireName(name, parseConstraint(t, c.Requires[name])); err != nil {
			t.Fatal(err)
		}
	}

	set := resolve.NewRepositorySet(c.MinimumStability, nil, nil, nil, nil, nil)
	for _, r := range []repository.Repository{repo, locked} {
		if err := set.AddRepository(r); err != nil {
			t.Fatal(err)
		}
	}
	policy := resolve.NewDefaultPolicy(c.PreferStable, c.PreferLowest, nil)
	options := resolve.PoolOptions{}
	if c.Optimize {
		options.Optimizer = resolve.NewPoolOptimizer(policy)
	}
	pool, err := set.CreatePool(request, options)
	if err != nil {
		return solverOutcome{Error: err.Error()}
	}
	transaction, err := resolve.NewSolver(policy, pool, nil).Solve(request, platform.IgnoreNothing())
	if problems, ok := errors.AsType[*resolve.SolverProblemsError](err); ok {
		return solverOutcome{Problems: problems.PrettyString(resolve.ProblemContext{RepositorySet: set, Request: request, Pool: pool}, false)}
	}
	if err != nil {
		return solverOutcome{Error: err.Error()}
	}
	var outcome solverOutcome
	for _, operation := range transaction.Operations() {
		outcome.Operations = append(outcome.Operations, operation.Show(false))
	}
	return outcome
}

func newSolverPackage(t *testing.T, spec solverPackage) *packages.Package {
	t.Helper()
	normalized, err := version.Normalize(spec.Version)
	if err != nil {
		t.Fatal(err)
	}
	pkg := packages.New(packages.KindComplete, spec.Name, normalized, spec.Version)
	for _, linkType := range []string{packages.Require, packages.Conflict, packages.Replace, packages.Provide} {
		targets := spec.Links[linkType]
		var links packages.Links
		for _, target := range slices.Sorted(maps.Keys(targets)) {
			links = append(links, packages.NewLink(spec.Name, target, parseConstraint(t, targets[target]), linkType, targets[target]))
		}
		pkg.SetLinks(linkType, links)
	}
	return pkg
}

func parseConstraint(t *testing.T, constraint string) version.Constraint {
	t.Helper()
	parsed, err := version.ParseConstraints(constraint)
	if err != nil {
		t.Fatal(err)
	}
	return parsed
}
