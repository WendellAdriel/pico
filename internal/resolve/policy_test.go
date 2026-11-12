package resolve

import (
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/version"
)

// Ported from Composer's DefaultPolicyTest.

type policyCase struct {
	t      *testing.T
	set    *RepositorySet
	repo   *repository.Array
	locked *repository.Lock
}

func newPolicyCase(t *testing.T) *policyCase {
	repo, err := repository.NewArray()
	if err != nil {
		t.Fatal(err)
	}
	return &policyCase{t: t, set: NewRepositorySet("dev", nil, nil, nil, nil, nil), repo: repo, locked: repository.NewLock()}
}

func (c *policyCase) add(repo *repository.Array, pkgs ...packages.Interface) {
	c.t.Helper()
	for _, pkg := range pkgs {
		if err := repo.AddPackage(pkg); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *policyCase) addRepositories(repos ...repository.Repository) {
	c.t.Helper()
	for _, repo := range repos {
		if err := c.set.AddRepository(repo); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c *policyCase) pool(names ...string) *Pool {
	c.t.Helper()
	pool, err := c.set.CreatePoolForPackages(names, c.locked)
	if err != nil {
		c.t.Fatal(err)
	}
	return pool
}

func ids(pkgs ...packages.Interface) []int {
	literals := make([]int, len(pkgs))
	for i, pkg := range pkgs {
		literals[i] = pkg.ID()
	}
	return literals
}

func assertSelected(t *testing.T, policy *DefaultPolicy, pool *Pool, literals []int, requiredPackage string, want []int) {
	t.Helper()
	if got := policy.SelectPreferredPackages(pool, literals, requiredPackage); !slices.Equal(got, want) {
		t.Errorf("selected %v, want %v", got, want)
	}
}

func TestPolicySelectSingle(t *testing.T) {
	c := newPolicyCase(t)
	a := testPackage(t, "A", "1.0")
	c.add(c.repo, a)
	c.addRepositories(c.repo)
	pool := c.pool("A")
	assertSelected(t, NewDefaultPolicy(false, false, nil), pool, ids(a), "", ids(a))
}

func TestPolicySelectNewest(t *testing.T) {
	for _, test := range []struct {
		name                    string
		older, newer            string
		preferStable, preferLow bool
		wantOlder               bool
	}{
		{"newest", "1.0", "2.0", false, false, false},
		{"newest picks latest", "1.0.0", "1.0.1-alpha", false, false, false},
		{"prefer stable picks latest stable", "1.0.0", "1.0.1-alpha", true, false, true},
		{"lowest", "1.0", "2.0", false, true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := newPolicyCase(t)
			older, newer := testPackage(t, "A", test.older), testPackage(t, "A", test.newer)
			c.add(c.repo, older, newer)
			c.addRepositories(c.repo)
			pool := c.pool("A")
			want := ids(newer)
			if test.wantOlder {
				want = ids(older)
			}
			assertSelected(t, NewDefaultPolicy(test.preferStable, test.preferLow, nil), pool, ids(older, newer), "", want)
		})
	}
}

func TestPolicySelectLowestWithPreferDevOverPrerelease(t *testing.T) {
	for _, stability := range []string{"alpha1", "beta1", "RC1"} {
		t.Run(stability, func(t *testing.T) {
			t.Setenv("COMPOSER_PREFER_DEV_OVER_PRERELEASE", "1")
			c := newPolicyCase(t)
			dev, prerelease := testPackage(t, "A", "dev-master"), testPackage(t, "A", "1.0.0-"+stability)
			c.add(c.repo, dev, prerelease)
			c.addRepositories(c.repo)
			pool := c.pool("A")
			assertSelected(t, NewDefaultPolicy(true, true, nil), pool, ids(dev, prerelease), "", ids(dev))
		})
	}
}

func TestPolicySelectLowestPrefersPrereleaseOverDev(t *testing.T) {
	for _, stability := range []string{"alpha1", "beta1", "RC1"} {
		t.Run(stability, func(t *testing.T) {
			c := newPolicyCase(t)
			dev, prerelease := testPackage(t, "A", "dev-master"), testPackage(t, "A", "1.0.0-"+stability)
			c.add(c.repo, dev, prerelease)
			c.addRepositories(c.repo)
			pool := c.pool("A")
			assertSelected(t, NewDefaultPolicy(true, true, nil), pool, ids(prerelease, dev), "", ids(prerelease))
		})
	}
}

func TestPolicySelectLowestWithPreferStableStillPrefersStable(t *testing.T) {
	t.Setenv("COMPOSER_PREFER_DEV_OVER_PRERELEASE", "1")
	c := newPolicyCase(t)
	stable, dev := testPackage(t, "A", "1.0.0"), testPackage(t, "A", "dev-master")
	c.add(c.repo, stable, dev)
	c.addRepositories(c.repo)
	pool := c.pool("A")
	assertSelected(t, NewDefaultPolicy(true, true, nil), pool, ids(stable, dev), "", ids(stable))
}

func TestPolicySelectNewestWithDevPicksNonDev(t *testing.T) {
	c := newPolicyCase(t)
	dev, stable := testPackage(t, "A", "dev-foo"), testPackage(t, "A", "1.0.0")
	c.add(c.repo, dev, stable)
	c.addRepositories(c.repo)
	pool := c.pool("A")
	assertSelected(t, NewDefaultPolicy(false, false, nil), pool, ids(dev, stable), "", ids(stable))
}

func TestPolicyPreferredVersions(t *testing.T) {
	preferred := map[string]string{"a": "1.1.0.0"}

	c := newPolicyCase(t)
	a1, a2, a2b, a3 := testPackage(t, "A", "1.0.0"), testPackage(t, "A", "1.1.0"), testPackage(t, "A", "1.1.0"), testPackage(t, "A", "1.2.0")
	c.add(c.repo, a1, a2, a2b, a3)
	c.addRepositories(c.repo)
	pool := c.pool("A")
	assertSelected(t, NewDefaultPolicy(false, false, preferred), pool, ids(a1, a2, a2b, a3), "", ids(a2, a2b))

	for _, test := range []struct {
		name         string
		preferLowest bool
	}{{"picks newest otherwise", false}, {"picks lowest with prefer-lowest", true}} {
		t.Run(test.name, func(t *testing.T) {
			c := newPolicyCase(t)
			low, high := testPackage(t, "A", "1.0.0"), testPackage(t, "A", "1.2.0")
			c.add(c.repo, low, high)
			c.addRepositories(c.repo)
			pool := c.pool("A")
			want := ids(high)
			if test.preferLowest {
				want = ids(low)
			}
			assertSelected(t, NewDefaultPolicy(false, test.preferLowest, preferred), pool, ids(low, high), "", want)
		})
	}
}

func TestPolicyRepositoryOrderingAffectsPriority(t *testing.T) {
	c := newPolicyCase(t)
	repo1, _ := repository.NewArray()
	repo2, _ := repository.NewArray()
	p1, p2 := testPackage(t, "A", "1.0"), testPackage(t, "A", "1.1")
	p3, p4 := testPackage(t, "A", "1.1"), testPackage(t, "A", "1.2")
	c.add(repo1, p1, p2)
	c.add(repo2, p3, p4)
	c.addRepositories(repo1, repo2)
	pool := c.pool("A")
	// Like upstream, the literals are captured once; repo2's shadowed packages keep id -1.
	literals := ids(p1, p2, p3, p4)
	policy := NewDefaultPolicy(false, false, nil)
	assertSelected(t, policy, pool, literals, "", ids(p2))

	c.set = NewRepositorySet("dev", nil, nil, nil, nil, nil)
	c.addRepositories(repo2, repo1)
	pool = c.pool("A")
	assertSelected(t, policy, pool, literals, "", ids(p4))
}

func TestPolicySelectLocalReposFirst(t *testing.T) {
	c := newPolicyCase(t)
	important, _ := repository.NewArray()
	a := testPackage(t, "A", "dev-master")
	aAlias := packages.NewAlias(a, "2.1.9999999.9999999-dev", "2.1.x-dev")
	c.add(c.repo, a, aAlias)
	aImportant := testPackage(t, "A", "dev-feature-a")
	aAliasImportant := packages.NewAlias(aImportant, "2.1.9999999.9999999-dev", "2.1.x-dev")
	a2Important := testPackage(t, "A", "dev-master")
	a2AliasImportant := packages.NewAlias(a2Important, "2.1.9999999.9999999-dev", "2.1.x-dev")
	c.add(important, aImportant, aAliasImportant, a2Important, a2AliasImportant)
	aAliasImportant.RootPackageAlias = true
	c.addRepositories(important, c.repo, c.locked)
	pool := c.pool("A")

	provided := pool.WhatProvides("a", version.NewSingle(version.OpEQ, "2.1.9999999.9999999-dev"))
	if len(provided) == 0 {
		t.Fatal("no package provides a 2.1.x-dev")
	}
	assertSelected(t, NewDefaultPolicy(false, false, nil), pool, ids(provided...), "", ids(aAliasImportant))
}

func TestPolicySelectAllProviders(t *testing.T) {
	c := newPolicyCase(t)
	a, b := testPackage(t, "A", "1.0"), testPackage(t, "B", "2.0")
	setLinks(a, packages.Provide, link("A", "X", vc(t, "==", "1.0"), packages.Provide))
	setLinks(b, packages.Provide, link("B", "X", vc(t, "==", "1.0"), packages.Provide))
	c.add(c.repo, a, b)
	c.addRepositories(c.repo)
	pool := c.pool("A", "B")
	assertSelected(t, NewDefaultPolicy(false, false, nil), pool, ids(a, b), "", ids(a, b))
}

func TestPolicyPreferNonReplacingFromSameRepo(t *testing.T) {
	c := newPolicyCase(t)
	a, b := testPackage(t, "A", "1.0"), testPackage(t, "B", "2.0")
	setLinks(b, packages.Replace, link("B", "A", vc(t, "==", "1.0"), packages.Replace))
	c.add(c.repo, a, b)
	c.addRepositories(c.repo)
	pool := c.pool("A", "B")
	assertSelected(t, NewDefaultPolicy(false, false, nil), pool, ids(a, b), "", ids(a, b))
}

func TestPolicyPreferReplacingPackageFromSameVendor(t *testing.T) {
	c := newPolicyCase(t)
	b, a := testPackage(t, "vendor-b/replacer", "1.0"), testPackage(t, "vendor-a/replacer", "1.0")
	setLinks(a, packages.Replace, link("vendor-a/replacer", "vendor-a/package", vc(t, "==", "1.0"), packages.Replace))
	setLinks(b, packages.Replace, link("vendor-b/replacer", "vendor-a/package", vc(t, "==", "1.0"), packages.Replace))
	c.add(c.repo, b, a)
	c.addRepositories(c.repo)
	pool := c.pool("vendor-a/replacer", "vendor-b/replacer")
	assertSelected(t, NewDefaultPolicy(false, false, nil), pool, ids(a, b), "vendor-a/package", ids(a, b))
}
