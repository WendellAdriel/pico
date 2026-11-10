package version

import (
	"encoding/json"
	"os"
	"sync"
	"testing"
)

// The PHPUnit data providers of composer/semver at the commit Composer's lock pins, dumped by
// testdata/semver/generate.php. Each test below follows the PHPUnit test that uses the provider.
type semverCases struct {
	Commit    string                    `json:"commit"`
	Providers map[string][]providerCase `json:"providers"`
}

type providerCase struct {
	Name string            `json:"name"`
	Args []json.RawMessage `json:"args"`
}

var loadCases = sync.OnceValues(func() (semverCases, error) {
	var cases semverCases
	data, err := os.ReadFile("testdata/semver/cases.json")
	if err != nil {
		return cases, err
	}
	err = json.Unmarshal(data, &cases)
	return cases, err
})

func provider(t *testing.T, name string) []providerCase {
	t.Helper()
	cases, err := loadCases()
	if err != nil {
		t.Fatal(err)
	}
	rows, ok := cases.Providers[name]
	if !ok || len(rows) == 0 {
		t.Fatalf("no provider %s", name)
	}
	return rows
}

func (c providerCase) arg(t *testing.T, i int, target any) {
	t.Helper()
	if err := json.Unmarshal(c.Args[i], target); err != nil {
		t.Fatalf("%s arg %d: %v", c.Name, i, err)
	}
}

func (c providerCase) str(t *testing.T, i int) string {
	t.Helper()
	var s string
	c.arg(t, i, &s)
	return s
}

func (c providerCase) boolean(t *testing.T, i int) bool {
	t.Helper()
	var b bool
	c.arg(t, i, &b)
	return b
}

// exported is a constraint or bound as generate.php writes it.
type exported struct {
	Class       string     `json:"class"`
	Operator    string     `json:"operator"`
	Version     string     `json:"version"`
	Inclusive   bool       `json:"inclusive"`
	Conjunctive bool       `json:"conjunctive"`
	Constraints []exported `json:"constraints"`
	String      string     `json:"string"`
}

func (e exported) constraint(t *testing.T) Constraint {
	t.Helper()
	switch e.Class {
	case "Constraint":
		op, err := ParseOp(e.Operator)
		if err != nil {
			t.Fatal(err)
		}
		return NewSingle(op, e.Version)
	case "MultiConstraint":
		parts := make([]Constraint, len(e.Constraints))
		for i, part := range e.Constraints {
			parts[i] = part.constraint(t)
		}
		return NewMulti(parts, e.Conjunctive)
	case "MatchAllConstraint":
		return &MatchAll{}
	case "MatchNoneConstraint":
		return &MatchNone{}
	}
	t.Fatalf("unknown class %q", e.Class)
	return nil
}

func (e exported) bound() Bound { return Bound{e.Version, e.Inclusive} }

func (c providerCase) constraint(t *testing.T, i int) Constraint {
	t.Helper()
	var e exported
	c.arg(t, i, &e)
	return e.constraint(t)
}

// constraintOrString is an argument that is either a constraint string to parse or a constraint object.
func (c providerCase) constraintOrString(t *testing.T, i int) Constraint {
	t.Helper()
	var s string
	if json.Unmarshal(c.Args[i], &s) == nil {
		return mustParse(t, s)
	}
	return c.constraint(t, i)
}

func mustParse(t *testing.T, constraints string) Constraint {
	t.Helper()
	parsed, err := ParseConstraints(constraints)
	if err != nil {
		t.Fatalf("parse %q: %v", constraints, err)
	}
	return parsed
}

func matchCompiled(c Constraint, operator, version string) bool {
	op, err := ParseOp(operator)
	if err != nil {
		panic(err)
	}
	return c.compile(op).eval(version, isBranch(version))
}

func TestCasesComeFromThePinnedSemver(t *testing.T) {
	cases, err := loadCases()
	if err != nil {
		t.Fatal(err)
	}
	// composer/semver 3.6.0 in the composer.lock of Composer 2.11.2.
	if cases.Commit != "d92543b7ede9c4ec6b59853cefb061e39866d2cf" {
		t.Fatalf("cases from %s", cases.Commit)
	}
}
