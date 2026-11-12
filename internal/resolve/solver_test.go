package resolve

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

// solverCase is SolverTest's fixture: a repository, a lock repository, and a request on them.
type solverCase struct {
	t       *testing.T
	set     *RepositorySet
	repo    *repository.Array
	locked  *repository.Lock
	request *Request
	pool    *Pool
	solver  *Solver
}

func newSolverCase(t *testing.T) *solverCase {
	repo, err := repository.NewArray()
	if err != nil {
		t.Fatal(err)
	}
	locked := repository.NewLock()
	return &solverCase{t: t, set: NewRepositorySet("stable", nil, nil, nil, nil, nil), repo: repo, locked: locked, request: NewRequest(locked)}
}

func testPackage(t *testing.T, name, prettyVersion string) *packages.Package {
	t.Helper()
	normalized, err := version.Normalize(prettyVersion)
	if err != nil {
		t.Fatal(err)
	}
	return packages.New(packages.KindComplete, name, normalized, prettyVersion)
}

func testAlias(t *testing.T, of *packages.Package, prettyVersion string) *packages.Alias {
	t.Helper()
	normalized, err := version.Normalize(prettyVersion)
	if err != nil {
		t.Fatal(err)
	}
	return packages.NewAlias(of, normalized, prettyVersion)
}

// vc is TestCase::getVersionConstraint.
func vc(t *testing.T, operator, v string) version.Constraint {
	t.Helper()
	op, err := version.ParseOp(operator)
	if err != nil {
		t.Fatal(err)
	}
	normalized, err := version.Normalize(v)
	if err != nil {
		t.Fatal(err)
	}
	c := version.NewSingle(op, normalized)
	c.SetPrettyString(operator + " " + v)
	return c
}

func setLinks(pkg *packages.Package, linkType string, links ...*packages.Link) {
	pkg.SetLinks(linkType, packages.Links(links))
}

func link(source, target string, constraint version.Constraint, linkType string) *packages.Link {
	return packages.NewLink(source, target, constraint, linkType, constraint.PrettyString())
}

func (c *solverCase) add(pkgs ...packages.Interface) {
	for _, pkg := range pkgs {
		if err := c.repo.AddPackage(pkg); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *solverCase) lock(pkgs ...packages.Interface) {
	for _, pkg := range pkgs {
		if err := c.locked.AddPackage(pkg); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *solverCase) require(name string, constraint version.Constraint) {
	if err := c.request.RequireName(name, constraint); err != nil {
		c.t.Fatal(err)
	}
}

func (c *solverCase) reposComplete() {
	for _, repo := range []repository.Repository{c.repo, c.locked} {
		if err := c.set.AddRepository(repo); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *solverCase) solve() (*LockTransaction, error) {
	pool, err := c.set.CreatePool(c.request, PoolOptions{})
	if err != nil {
		c.t.Fatal(err)
	}
	c.pool = pool
	c.solver = NewSolver(NewDefaultPolicy(false, false, nil), pool, nil)
	return c.solver.Solve(c.request, platform.IgnoreNothing())
}

type op struct {
	job      string
	pkg      packages.Interface
	from, to packages.Interface
}

func (o op) String() string {
	if o.job == "update" {
		return fmt.Sprintf("update %s => %s", describePackage(o.from), describePackage(o.to))
	}
	return o.job + " " + describePackage(o.pkg)
}

func (c *solverCase) check(expected ...op) {
	c.t.Helper()
	transaction, err := c.solve()
	if err != nil {
		c.t.Fatal(err)
	}
	var result []op
	for _, operation := range transaction.Operations() {
		switch o := operation.(type) {
		case UpdateOperation:
			result = append(result, op{job: "update", from: o.Initial, to: o.Target})
		case MarkAliasInstalledOperation:
			result = append(result, op{job: "markAliasInstalled", pkg: o.Package})
		case MarkAliasUninstalledOperation:
			result = append(result, op{job: "markAliasUninstalled", pkg: o.Package})
		case InstallOperation:
			result = append(result, op{job: "install", pkg: o.Package})
		case UninstallOperation:
			result = append(result, op{job: "remove", pkg: o.Package})
		}
	}
	if fmt.Sprint(result) != fmt.Sprint(expected) {
		c.t.Fatalf("operations\n got  %v\n want %v", result, expected)
	}
	if !slices.Equal(result, expected) {
		c.t.Fatalf("operations use other package instances: %v", result)
	}
}

func (c *solverCase) problems() *SolverProblemsError {
	c.t.Helper()
	_, err := c.solve()
	var problems *SolverProblemsError
	if !errors.As(err, &problems) {
		c.t.Fatalf("expected solver problems, got %v", err)
	}
	return problems
}

func (c *solverCase) prettyProblems(problems *SolverProblemsError) string {
	return problems.PrettyString(ProblemContext{RepositorySet: c.set, Request: c.request, Pool: c.pool, Environment: Environment{InTestSuite: true}}, false)
}

func matchAll(pretty string) version.Constraint {
	c := &version.MatchAll{}
	c.SetPrettyString(pretty)
	return c
}

func TestSolverInstallSingle(t *testing.T) {
	c := newSolverCase(t)
	a := testPackage(t, "a/a", "1.0")
	c.add(a)
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: a})
}

func TestSolverRemoveIfNotRequested(t *testing.T) {
	c := newSolverCase(t)
	a := testPackage(t, "a/a", "1.0")
	c.lock(a)
	c.reposComplete()
	c.check(op{job: "remove", pkg: a})
}

func TestInstallNonExistingPackageFails(t *testing.T) {
	c := newSolverCase(t)
	c.add(testPackage(t, "a/a", "1.0"))
	c.reposComplete()
	c.require("b/b", vc(t, "==", "1"))
	problems := c.problems()
	if len(problems.Problems) != 1 {
		t.Fatalf("got %d problems", len(problems.Problems))
	}
	got := problems.Problems[0].PrettyString(ProblemContext{RepositorySet: c.set, Request: c.request, Pool: c.pool})
	want := "\n    - Root composer.json requires b/b, it could not be found in any version, there may be a typo in the package name."
	if got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestSolverInstallSamePackageFromDifferentRepositories(t *testing.T) {
	c := newSolverCase(t)
	foo1, foo2 := testPackage(t, "foo/foo", "1"), testPackage(t, "foo/foo", "1")
	repo1, _ := repository.NewArray(foo1)
	repo2, _ := repository.NewArray(foo2)
	if err := c.set.AddRepository(repo1); err != nil {
		t.Fatal(err)
	}
	if err := c.set.AddRepository(repo2); err != nil {
		t.Fatal(err)
	}
	c.require("foo/foo", nil)
	c.check(op{job: "install", pkg: foo1})
}

func TestSolverInstallWithDeps(t *testing.T) {
	c := newSolverCase(t)
	a, b, newB := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "b/b", "1.1")
	c.add(a, b, newB)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, "<", "1.1"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: b}, op{job: "install", pkg: a})
}

func TestSolverInstallHonoursNotEqualOperator(t *testing.T) {
	c := newSolverCase(t)
	a := testPackage(t, "a/a", "1.0")
	b, b11, b12, b13 := testPackage(t, "b/b", "1.0"), testPackage(t, "b/b", "1.1"), testPackage(t, "b/b", "1.2"), testPackage(t, "b/b", "1.3")
	c.add(a, b, b11, b12, b13)
	setLinks(a, packages.Require, link("a/a", "b/b", version.NewMulti([]version.Constraint{
		vc(t, "<=", "1.3"), vc(t, "<>", "1.3"), vc(t, "!=", "1.2"),
	}, true), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: b11}, op{job: "install", pkg: a})
}

func TestSolverInstallWithDepsInOrder(t *testing.T) {
	c := newSolverCase(t)
	a, b, cc := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "c/c", "1.0")
	c.add(a, b, cc)
	setLinks(b, packages.Require, link("b/b", "a/a", vc(t, ">=", "1.0"), packages.Require), link("b/b", "c/c", vc(t, ">=", "1.0"), packages.Require))
	setLinks(cc, packages.Require, link("c/c", "a/a", vc(t, ">=", "1.0"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.require("b/b", nil)
	c.require("c/c", nil)
	c.check(op{job: "install", pkg: a}, op{job: "install", pkg: cc}, op{job: "install", pkg: b})
}

func phpExtCase(t *testing.T, extFor80First bool, requirePHPFirst bool) (*solverCase, *packages.Package, *packages.Package, *packages.Package, *packages.Package) {
	c := newSolverCase(t)
	php74, php80 := testPackage(t, "ourcustom/PHP", "7.4.23"), testPackage(t, "ourcustom/PHP", "8.0.10")
	ext74, ext80 := testPackage(t, "ourcustom/ext-foobar", "1.0"), testPackage(t, "ourcustom/ext-foobar", "1.0")
	if extFor80First {
		c.add(php74, php80, ext80, ext74)
	} else {
		c.add(php74, php80, ext74, ext80)
	}
	setLinks(ext74, packages.Require, link("ourcustom/ext-foobar", "ourcustom/PHP", version.NewMulti([]version.Constraint{vc(t, ">=", "7.4.0"), vc(t, "<", "7.5.0")}, true), packages.Require))
	setLinks(ext80, packages.Require, link("ourcustom/ext-foobar", "ourcustom/PHP", version.NewMulti([]version.Constraint{vc(t, ">=", "8.0.0"), vc(t, "<", "8.1.0")}, true), packages.Require))
	c.reposComplete()
	return c, php74, php80, ext74, ext80
}

func TestSolverMultiPackageNameVersionResolutionDependsOnRequireOrder(t *testing.T) {
	c, php74, php80, ext74, ext80 := phpExtCase(t, false, true)
	c.require("ourcustom/PHP", nil)
	c.require("ourcustom/ext-foobar", nil)
	c.check(op{job: "install", pkg: php80}, op{job: "install", pkg: ext80})

	c.request = NewRequest(c.locked)
	c.require("ourcustom/ext-foobar", nil)
	c.require("ourcustom/PHP", nil)
	c.check(op{job: "install", pkg: php74}, op{job: "install", pkg: ext74})
}

func TestSolverMultiPackageNameVersionResolutionIsIndependentOfRequireOrderIfOrderedDescendingByRequirement(t *testing.T) {
	c, _, php80, _, ext80 := phpExtCase(t, true, true)
	c.require("ourcustom/PHP", nil)
	c.require("ourcustom/ext-foobar", nil)
	c.check(op{job: "install", pkg: php80}, op{job: "install", pkg: ext80})

	c.request = NewRequest(c.locked)
	c.require("ourcustom/ext-foobar", nil)
	c.require("ourcustom/PHP", nil)
	c.check(op{job: "install", pkg: php80}, op{job: "install", pkg: ext80})
}

func TestSolverFixLocked(t *testing.T) {
	c := newSolverCase(t)
	a := testPackage(t, "a/a", "1.0")
	c.lock(a)
	c.reposComplete()
	c.request.FixPackage(a)
	c.check()
}

func TestSolverFixLockedWithAlternative(t *testing.T) {
	c := newSolverCase(t)
	c.add(testPackage(t, "a/a", "1.0"))
	a := testPackage(t, "a/a", "1.0")
	c.lock(a)
	c.reposComplete()
	c.request.FixPackage(a)
	c.check()
}

func TestSolverUpdateDoesOnlyUpdate(t *testing.T) {
	c := newSolverCase(t)
	a, b, newB := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "b/b", "1.1")
	c.lock(a, b)
	c.add(newB)
	c.reposComplete()
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0.0.0"), packages.Require))
	c.request.FixPackage(a)
	c.require("b/b", vc(t, "=", "1.1.0.0"))
	c.check(op{job: "update", from: b, to: newB})
}

func TestSolverUpdateSingle(t *testing.T) {
	c := newSolverCase(t)
	a, newA := testPackage(t, "a/a", "1.0"), testPackage(t, "a/a", "1.1")
	c.lock(a)
	c.add(newA)
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "update", from: a, to: newA})
}

func TestSolverUpdateAll(t *testing.T) {
	c := newSolverCase(t)
	a, b, newA, newB := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "a/a", "1.1"), testPackage(t, "b/b", "1.1")
	c.lock(a, b)
	c.add(newA, newB)
	setLinks(a, packages.Require, link("a/a", "b/b", &version.MatchAll{}, packages.Require))
	setLinks(newA, packages.Require, link("a/a", "b/b", &version.MatchAll{}, packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "update", from: b, to: newB}, op{job: "update", from: a, to: newA})
}

func TestSolverUpdateCurrent(t *testing.T) {
	c := newSolverCase(t)
	c.lock(testPackage(t, "a/a", "1.0"))
	c.add(testPackage(t, "a/a", "1.0"))
	c.reposComplete()
	c.require("a/a", nil)
	c.check()
}

func TestSolverUpdateOnlyUpdatesSelectedPackage(t *testing.T) {
	c := newSolverCase(t)
	a, b, newA, newB := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "a/a", "1.1"), testPackage(t, "b/b", "1.1")
	c.lock(a, b)
	c.add(newA, newB)
	c.reposComplete()
	c.require("a/a", nil)
	c.request.FixPackage(b)
	c.check(op{job: "update", from: a, to: newA})
}

func TestSolverUpdateConstrained(t *testing.T) {
	c := newSolverCase(t)
	a, newA := testPackage(t, "a/a", "1.0"), testPackage(t, "a/a", "1.2")
	c.lock(a)
	c.add(newA, testPackage(t, "a/a", "2.0"))
	c.reposComplete()
	c.require("a/a", vc(t, "<", "2.0.0.0"))
	c.check(op{job: "update", from: a, to: newA})
}

func TestSolverUpdateFullyConstrainedPrunesInstalledPackages(t *testing.T) {
	c := newSolverCase(t)
	a, b, newA := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "a/a", "1.2")
	c.lock(a, b)
	c.add(newA, testPackage(t, "a/a", "2.0"))
	c.reposComplete()
	c.require("a/a", vc(t, "<", "2.0.0.0"))
	c.check(op{job: "remove", pkg: b}, op{job: "update", from: a, to: newA})
}

func TestSolverAllJobs(t *testing.T) {
	c := newSolverCase(t)
	d, oldC := testPackage(t, "d/d", "1.0"), testPackage(t, "c/c", "1.0")
	c.lock(d, oldC)
	a, b, newB, cc := testPackage(t, "a/a", "2.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "b/b", "1.1"), testPackage(t, "c/c", "1.1")
	c.add(a, b, newB, cc, testPackage(t, "d/d", "1.0"))
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, "<", "1.1"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.require("c/c", nil)
	c.check(op{job: "remove", pkg: d}, op{job: "install", pkg: b}, op{job: "install", pkg: a}, op{job: "update", from: oldC, to: cc})
}

func TestSolverThreeAlternativeRequireAndConflict(t *testing.T) {
	c := newSolverCase(t)
	a, middleB, newB, oldB := testPackage(t, "a/a", "2.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "b/b", "1.1"), testPackage(t, "b/b", "0.9")
	c.add(a, middleB, newB, oldB)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, "<", "1.1"), packages.Require))
	setLinks(a, packages.Conflict, link("a/a", "b/b", vc(t, "<", "1.0"), packages.Conflict))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: middleB}, op{job: "install", pkg: a})
}

func TestSolverObsolete(t *testing.T) {
	c := newSolverCase(t)
	a, b := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0")
	c.lock(a)
	c.add(b)
	setLinks(b, packages.Replace, packages.NewLink("b/b", "a/a", &version.MatchAll{}, "relates to", ""))
	c.reposComplete()
	c.require("b/b", nil)
	c.check(op{job: "remove", pkg: a}, op{job: "install", pkg: b})
}

func TestInstallOneOfTwoAlternatives(t *testing.T) {
	c := newSolverCase(t)
	a, a2 := testPackage(t, "a/a", "1.0"), testPackage(t, "a/a", "1.0")
	c.add(a, a2)
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: a})
}

func TestInstallProvider(t *testing.T) {
	c := newSolverCase(t)
	a, q := testPackage(t, "a/a", "1.0"), testPackage(t, "q/q", "1.0")
	c.add(a, q)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(q, packages.Provide, link("q/q", "b/b", vc(t, "=", "1.0"), packages.Provide))
	c.reposComplete()
	c.require("a/a", nil)
	_ = c.problems()
}

func TestSkipReplacerOfExistingPackage(t *testing.T) {
	c := newSolverCase(t)
	a, q, b := testPackage(t, "a/a", "1.0"), testPackage(t, "q/q", "1.0"), testPackage(t, "b/b", "1.0")
	c.add(a, q, b)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(q, packages.Replace, link("q/q", "b/b", vc(t, ">=", "1.0"), packages.Replace))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: b}, op{job: "install", pkg: a})
}

func TestNoInstallReplacerOfMissingPackage(t *testing.T) {
	c := newSolverCase(t)
	a, q := testPackage(t, "a/a", "1.0"), testPackage(t, "q/q", "1.0")
	c.add(a, q)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(q, packages.Replace, link("q/q", "b/b", vc(t, ">=", "1.0"), packages.Replace))
	c.reposComplete()
	c.require("a/a", nil)
	_ = c.problems()
}

func TestSkipReplacedPackageIfReplacerIsSelected(t *testing.T) {
	c := newSolverCase(t)
	a, q, b := testPackage(t, "a/a", "1.0"), testPackage(t, "q/q", "1.0"), testPackage(t, "b/b", "1.0")
	c.add(a, q, b)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(q, packages.Replace, link("q/q", "b/b", vc(t, ">=", "1.0"), packages.Replace))
	c.reposComplete()
	c.require("a/a", nil)
	c.require("q/q", nil)
	c.check(op{job: "install", pkg: q}, op{job: "install", pkg: a})
}

func TestPickOlderIfNewerConflicts(t *testing.T) {
	c := newSolverCase(t)
	x := testPackage(t, "x/x", "1.0")
	c.add(x)
	setLinks(x, packages.Require, link("x/x", "a/a", vc(t, ">=", "2.0.0.0"), packages.Require), link("x/x", "b/b", vc(t, ">=", "2.0.0.0"), packages.Require))
	a, newA, newB := testPackage(t, "a/a", "2.0.0"), testPackage(t, "a/a", "2.1.0"), testPackage(t, "b/b", "2.1.0")
	c.add(a, newA, newB)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "2.0.0.0"), packages.Require))
	setLinks(newA, packages.Require, link("a/a", "b/b", vc(t, ">=", "2.2.0.0"), packages.Require))
	s := testPackage(t, "s/s", "2.0.0")
	c.add(s)
	setLinks(s, packages.Replace, link("s/s", "a/a", vc(t, ">=", "2.0.0.0"), packages.Replace), link("s/s", "b/b", vc(t, ">=", "2.0.0.0"), packages.Replace))
	c.reposComplete()
	c.require("x/x", nil)
	c.check(op{job: "install", pkg: newB}, op{job: "install", pkg: a}, op{job: "install", pkg: x})
}

func TestInstallCircularRequire(t *testing.T) {
	c := newSolverCase(t)
	a, b1, b2 := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "0.9"), testPackage(t, "b/b", "1.1")
	c.add(a, b1, b2)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(b2, packages.Require, link("b/b", "a/a", vc(t, ">=", "1.0"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: b2}, op{job: "install", pkg: a})
}

func TestInstallAlternativeWithCircularRequire(t *testing.T) {
	c := newSolverCase(t)
	a, b, cc, d := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "c/c", "1.0"), testPackage(t, "d/d", "1.0")
	c.add(a, b, cc, d)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(b, packages.Require, link("b/b", "virtual/virtual", vc(t, ">=", "1.0"), packages.Require))
	setLinks(cc, packages.Provide, link("c/c", "virtual/virtual", vc(t, "==", "1.0"), packages.Provide))
	setLinks(d, packages.Provide, link("d/d", "virtual/virtual", vc(t, "==", "1.0"), packages.Provide))
	setLinks(cc, packages.Require, link("c/c", "a/a", vc(t, "==", "1.0"), packages.Require))
	setLinks(d, packages.Require, link("d/d", "a/a", vc(t, "==", "1.0"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.require("c/c", nil)
	c.check(op{job: "install", pkg: b}, op{job: "install", pkg: a}, op{job: "install", pkg: cc})
}

func TestUseReplacerIfNecessary(t *testing.T) {
	c := newSolverCase(t)
	a, b, d, d2 := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "d/d", "1.0"), testPackage(t, "d/d", "1.1")
	c.add(a, b, d, d2)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require), link("a/a", "c/c", vc(t, ">=", "1.0"), packages.Require))
	for _, replacer := range []*packages.Package{d, d2} {
		setLinks(replacer, packages.Replace, link("d/d", "b/b", vc(t, ">=", "1.0"), packages.Replace), link("d/d", "c/c", vc(t, ">=", "1.0"), packages.Replace))
	}
	c.reposComplete()
	c.require("a/a", nil)
	c.require("d/d", nil)
	c.check(op{job: "install", pkg: d2}, op{job: "install", pkg: a})
}

func TestIssue265(t *testing.T) {
	c := newSolverCase(t)
	a1, a2, a3 := testPackage(t, "a/a", "2.0.999999-dev"), testPackage(t, "a/a", "2.1-dev"), testPackage(t, "a/a", "2.2-dev")
	b1, b2 := testPackage(t, "b/b", "2.0.10"), testPackage(t, "b/b", "2.0.9")
	cc, d := testPackage(t, "c/c", "2.0-dev"), testPackage(t, "d/d", "2.0.9")
	c.add(a1, a2, a3, b1, b2, cc, d)
	setLinks(cc, packages.Require, link("c/c", "a/a", vc(t, ">=", "2.0"), packages.Require), link("c/c", "d/d", vc(t, ">=", "2.0"), packages.Require))
	setLinks(d, packages.Require, link("d/d", "a/a", vc(t, ">=", "2.1"), packages.Require), link("d/d", "b/b", vc(t, ">=", "2.0-dev"), packages.Require))
	setLinks(b1, packages.Require, link("b/b", "a/a", vc(t, "==", "2.1.0.0-dev"), packages.Require))
	setLinks(b2, packages.Require, link("b/b", "a/a", vc(t, "==", "2.1.0.0-dev"), packages.Require))
	setLinks(b2, packages.Replace, link("b/b", "d/d", vc(t, "==", "2.0.9.0"), packages.Replace))
	c.reposComplete()
	c.require("c/c", vc(t, "==", "2.0.0.0-dev"))
	_ = c.problems()
}

func TestConflictResultEmpty(t *testing.T) {
	c := newSolverCase(t)
	a, b := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0")
	c.add(a, b)
	setLinks(a, packages.Conflict, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Conflict))
	c.reposComplete()
	c.require("a/a", matchAll("*"))
	c.require("b/b", matchAll("*"))
	problems := c.problems()
	want := "\n  Problem 1\n" +
		"    - Root composer.json requires a/a * -> satisfiable by a/a[1.0].\n" +
		"    - Root composer.json requires b/b * -> satisfiable by b/b[1.0].\n" +
		"    - a/a 1.0 conflicts with b/b 1.0.\n"
	assertText(t, c.prettyProblems(problems), want)
}

func TestUnsatisfiableRequires(t *testing.T) {
	c := newSolverCase(t)
	a, b := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0")
	c.add(a, b)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "2.0"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	want := "\n  Problem 1\n" +
		"    - Root composer.json requires a/a * -> satisfiable by a/a[1.0].\n" +
		"    - a/a 1.0 requires b/b >= 2.0 -> found b/b[1.0] but it does not match the constraint.\n"
	assertText(t, c.prettyProblems(c.problems()), want)
}

func TestRequireMismatchException(t *testing.T) {
	c := newSolverCase(t)
	a, b, b2, cc, d := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0"), testPackage(t, "b/b", "0.9"), testPackage(t, "c/c", "1.0"), testPackage(t, "d/d", "1.0")
	c.add(a, b, b2, cc, d)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, ">=", "1.0"), packages.Require))
	setLinks(b, packages.Require, link("b/b", "c/c", vc(t, ">=", "1.0"), packages.Require))
	setLinks(cc, packages.Require, link("c/c", "d/d", vc(t, ">=", "1.0"), packages.Require))
	setLinks(d, packages.Require, link("d/d", "b/b", vc(t, "<", "1.0"), packages.Require))
	c.reposComplete()
	c.require("a/a", matchAll("*"))
	want := "\n  Problem 1\n" +
		"    - Root composer.json requires a/a * -> satisfiable by a/a[1.0].\n" +
		"    - a/a 1.0 requires b/b >= 1.0 -> satisfiable by b/b[1.0].\n" +
		"    - b/b 1.0 requires c/c >= 1.0 -> satisfiable by c/c[1.0].\n" +
		"    - c/c 1.0 requires d/d >= 1.0 -> satisfiable by d/d[1.0].\n" +
		"    - d/d 1.0 requires b/b < 1.0 -> satisfiable by b/b[0.9].\n" +
		"    - You can only install one version of a package, so only one of these can be installed: b/b[0.9, 1.0].\n"
	assertText(t, c.prettyProblems(c.problems()), want)
}

func TestLearnLiteralsWithSortedRuleLiterals(t *testing.T) {
	c := newSolverCase(t)
	twig2, twig16, twig15 := testPackage(t, "twig/twig", "2.0"), testPackage(t, "twig/twig", "1.6"), testPackage(t, "twig/twig", "1.5")
	symfony, bridge := testPackage(t, "symfony/symfony", "2.0"), testPackage(t, "symfony/twig-bridge", "2.0")
	c.add(twig2, twig16, twig15, symfony, bridge)
	setLinks(bridge, packages.Require, link("symfony/twig-bridge", "twig/twig", vc(t, "<", "2.0"), packages.Require))
	setLinks(symfony, packages.Replace, link("symfony/symfony", "symfony/twig-bridge", vc(t, "==", "2.0"), packages.Replace))
	c.reposComplete()
	c.require("symfony/twig-bridge", nil)
	c.require("twig/twig", nil)
	c.check(op{job: "install", pkg: twig16}, op{job: "install", pkg: bridge})
}

func TestInstallRecursiveAliasDependencies(t *testing.T) {
	c := newSolverCase(t)
	a, b, a2 := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "2.0"), testPackage(t, "a/a", "2.0")
	c.add(a, b, a2)
	setLinks(a2, packages.Require, packages.NewLink("a/a", "b/b", vc(t, "==", "2.0"), packages.Require, "== 2.0"))
	setLinks(b, packages.Require, link("b/b", "a/a", vc(t, ">=", "2.0"), packages.Require))
	a2Alias := testAlias(t, a2, "1.1")
	c.add(a2Alias)
	c.reposComplete()
	c.require("a/a", vc(t, "==", "1.1.0.0"))
	c.check(op{job: "install", pkg: b}, op{job: "install", pkg: a2}, op{job: "markAliasInstalled", pkg: a2Alias})
}

func TestInstallDevAlias(t *testing.T) {
	c := newSolverCase(t)
	a, b := testPackage(t, "a/a", "2.0"), testPackage(t, "b/b", "1.0")
	c.add(a, b)
	setLinks(b, packages.Require, link("b/b", "a/a", vc(t, "<", "2.0"), packages.Require))
	aAlias := testAlias(t, a, "1.1")
	c.add(aAlias)
	c.reposComplete()
	c.require("a/a", vc(t, "==", "2.0"))
	c.require("b/b", nil)
	c.check(op{job: "install", pkg: a}, op{job: "markAliasInstalled", pkg: aAlias}, op{job: "install", pkg: b})
}

func TestInstallRootAliasesIfAliasOfIsInstalled(t *testing.T) {
	c := newSolverCase(t)
	a := testPackage(t, "a/a", "1.0")
	aAlias := testAlias(t, a, "1.1")
	aAlias.RootPackageAlias = true
	b := testPackage(t, "b/b", "1.0")
	bAlias := testAlias(t, b, "1.1")
	bAlias.RootPackageAlias = true
	cc := testPackage(t, "c/c", "1.0")
	cAlias := testAlias(t, cc, "1.1")
	c.add(a, aAlias, b, bAlias, cc, cAlias)
	c.reposComplete()
	c.require("a/a", vc(t, "==", "1.1"))
	c.require("b/b", vc(t, "==", "1.0"))
	c.require("c/c", vc(t, "==", "1.0"))
	c.check(op{job: "install", pkg: a}, op{job: "markAliasInstalled", pkg: aAlias},
		op{job: "install", pkg: b}, op{job: "markAliasInstalled", pkg: bAlias},
		op{job: "install", pkg: cc}, op{job: "markAliasInstalled", pkg: cAlias})
}

func TestLearnPositiveLiteral(t *testing.T) {
	c := newSolverCase(t)
	a, b := testPackage(t, "a/a", "1.0"), testPackage(t, "b/b", "1.0")
	c1, c2 := testPackage(t, "c/c", "1.0"), testPackage(t, "c/c", "2.0")
	d, e := testPackage(t, "d/d", "1.0"), testPackage(t, "e/e", "1.0")
	f1, f2 := testPackage(t, "f/f", "1.0"), testPackage(t, "f/f", "2.0")
	g1, g2, g3 := testPackage(t, "g/g", "1.0"), testPackage(t, "g/g", "2.0"), testPackage(t, "g/g", "3.0")
	c.add(a, b, c1, c2, d, e, f1, f2, g1, g2, g3)
	setLinks(a, packages.Require, link("a/a", "b/b", vc(t, "==", "1.0"), packages.Require), link("a/a", "c/c", vc(t, ">=", "1.0"), packages.Require), link("a/a", "d/d", vc(t, "==", "1.0"), packages.Require))
	setLinks(b, packages.Require, link("b/b", "e/e", vc(t, "==", "1.0"), packages.Require))
	setLinks(c1, packages.Require, link("c/c", "f/f", vc(t, "==", "1.0"), packages.Require))
	setLinks(c2, packages.Require, link("c/c", "f/f", vc(t, "==", "1.0"), packages.Require), link("c/c", "g/g", vc(t, ">=", "1.0"), packages.Require))
	setLinks(d, packages.Require, link("d/d", "f/f", vc(t, ">=", "1.0"), packages.Require))
	setLinks(e, packages.Require, link("e/e", "g/g", vc(t, "<=", "2.0"), packages.Require))
	c.reposComplete()
	c.require("a/a", nil)
	c.check(op{job: "install", pkg: f1}, op{job: "install", pkg: d}, op{job: "install", pkg: g2}, op{job: "install", pkg: c2},
		op{job: "install", pkg: e}, op{job: "install", pkg: b}, op{job: "install", pkg: a})
	if !c.solver.learnedPositiveLiteral {
		t.Fatal("the solver did not learn a positive literal from a negative decision")
	}
}

func assertText(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Fatalf("text differs\n got: %s\nwant: %s", strings.ReplaceAll(got, "\n", "⏎\n"), strings.ReplaceAll(want, "\n", "⏎\n"))
	}
}

// Composer 2.11.2 throws a TypeError on this graph when minimization reverts every decision.
func TestSolverMinimizationRevertingEveryDecisionFailsLikeComposer(t *testing.T) {
	c := newSolverCase(t)
	c.set = NewRepositorySet("dev", nil, nil, nil, nil, nil)
	a1, a2, b2 := testPackage(t, "a/a", "1.0.0"), testPackage(t, "a/a", "2.0.0"), testPackage(t, "b/b", "2.0.0")
	setLinks(a1, packages.Provide, link("a/a", "b/b", vc(t, ">=", "1.1.0"), packages.Provide))
	setLinks(b2, packages.Conflict, link("b/b", "a/a", vc(t, "<", "1.0.0"), packages.Conflict))
	c.add(a1, a2, b2)
	c.reposComplete()
	c.require("b/b", vc(t, "==", "2.0.0"))
	c.require("a/a", vc(t, ">=", "1.0.0"))

	_, err := c.solve()
	want := `Composer\DependencyResolver\Decisions::lastReason(): Return value must be of type Composer\DependencyResolver\Rule, null returned`
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}
