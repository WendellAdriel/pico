package resolve

import (
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/version"
)

// RuleReason says why a rule exists, as Rule::RULE_*.
type RuleReason int

// The rule reasons, with Composer's values.
const (
	ReasonRootRequire             RuleReason = 2
	ReasonFixed                   RuleReason = 3
	ReasonPackageConflict         RuleReason = 6
	ReasonPackageRequires         RuleReason = 7
	ReasonPackageSameName         RuleReason = 10
	ReasonLearned                 RuleReason = 12
	ReasonPackageAlias            RuleReason = 13
	ReasonPackageInverseAlias     RuleReason = 14
	ReasonLockedFilterListRemoved RuleReason = 15
)

// RuleType groups rules in a RuleSet, highest priority first, as RuleSet::TYPE_*.
type RuleType int

// The rule types.
const (
	TypePackage RuleType = 0
	TypeRequest RuleType = 1
	TypeLearned RuleType = 4
	// typeUnset is the type of a rule no rule set took yet; Composer's bitfield starts at 255.
	typeUnset RuleType = 255
)

var ruleTypes = []RuleType{TypePackage, TypeRequest, TypeLearned}

type ruleKind int

const (
	kindGeneric ruleKind = iota
	kindTwoLiterals
	kindMultiConflict
)

// Rule is a clause over package literals: a positive literal installs the package with that pool ID
// and a negative one leaves it out. A multi-conflict rule instead allows at most one of its packages.
type Rule struct {
	kind     ruleKind
	literals []int
	reason   RuleReason
	ruleType RuleType
	disabled bool

	// The reason data. Which fields are set depends on the reason.
	link        *packages.Link     // requires and conflicts
	packageName string             // root requires and same-name rules
	constraint  version.Constraint // root requires
	pkg         packages.Interface // fixed, alias and inverse alias rules
	learnedWhy  int                // learned rules: the index in the solver's learned pool
}

func newGenericRule(literals []int, reason RuleReason) *Rule {
	literals = slices.Clone(literals)
	slices.Sort(literals)
	return &Rule{kind: kindGeneric, literals: literals, reason: reason, ruleType: typeUnset}
}

func newRule2Literals(literal1, literal2 int, reason RuleReason) *Rule {
	if literal1 > literal2 {
		literal1, literal2 = literal2, literal1
	}
	return &Rule{kind: kindTwoLiterals, literals: []int{literal1, literal2}, reason: reason, ruleType: typeUnset}
}

func newMultiConflictRule(literals []int, reason RuleReason) *Rule {
	if len(literals) < 3 {
		panic("multi conflict rule requires at least 3 literals")
	}
	rule := newGenericRule(literals, reason)
	rule.kind = kindMultiConflict
	return rule
}

// Literals returns the rule's literals in ascending order. Callers must not change them.
func (r *Rule) Literals() []int { return r.literals }

// Reason is why the rule exists.
func (r *Rule) Reason() RuleReason { return r.reason }

// Type is the rule set group the rule belongs to.
func (r *Rule) Type() RuleType { return r.ruleType }

// Link is the require or conflict link of a package rule.
func (r *Rule) Link() *packages.Link { return r.link }

// Package is the package of a fixed or alias rule.
func (r *Rule) Package() packages.Interface { return r.pkg }

// PackageName is the name of a root require or same-name rule.
func (r *Rule) PackageName() string { return r.packageName }

// Constraint is the constraint of a root require rule.
func (r *Rule) Constraint() version.Constraint { return r.constraint }

// IsMultiConflict reports a rule that allows at most one of its packages.
func (r *Rule) IsMultiConflict() bool { return r.kind == kindMultiConflict }

// IsAssertion reports a rule with a single literal, which decides it outright.
func (r *Rule) IsAssertion() bool { return r.kind == kindGeneric && len(r.literals) == 1 }

// IsDisabled reports a rule the solver set aside.
func (r *Rule) IsDisabled() bool { return r.disabled }

func (r *Rule) disable() {
	if r.kind == kindMultiConflict {
		panic("Disabling multi conflict rules is not possible. Please contact composer at https://github.com/composer/composer to let us debug what lead to this situation.")
	}
	r.disabled = true
}

// requiredPackage is getRequiredPackage: the name the rule asks for, or "".
func (r *Rule) requiredPackage() string {
	switch r.reason {
	case ReasonRootRequire:
		return r.packageName
	case ReasonFixed, ReasonLockedFilterListRemoved:
		return r.pkg.Name()
	case ReasonPackageRequires:
		return r.link.Target
	}
	return ""
}

// hash is the rule set's duplicate key; rules of different kinds never share one.
func (r *Rule) hash() string {
	var b strings.Builder
	switch r.kind {
	case kindGeneric:
		b.WriteString("g:")
	case kindTwoLiterals:
		b.WriteString("2:")
	default:
		b.WriteString("c:")
	}
	for i, literal := range r.literals {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(literal))
	}
	return b.String()
}

func (r *Rule) String() string {
	var b strings.Builder
	if r.disabled {
		b.WriteString("disabled")
	}
	b.WriteByte('(')
	if r.kind == kindMultiConflict {
		b.WriteString("multi(")
	}
	for i, literal := range r.literals {
		if i > 0 {
			b.WriteByte('|')
		}
		b.WriteString(strconv.Itoa(literal))
	}
	if r.kind == kindMultiConflict {
		b.WriteByte(')')
	}
	b.WriteByte(')')
	return b.String()
}

// RuleSet holds the solver's rules by type, numbered in the order they were added.
type RuleSet struct {
	byType map[RuleType][]*Rule
	byID   []*Rule
	byHash map[string][]*Rule
}

func newRuleSet() *RuleSet {
	return &RuleSet{byType: map[RuleType][]*Rule{}, byHash: map[string][]*Rule{}}
}

// add stores a rule unless an equal one is already there.
func (s *RuleSet) add(rule *Rule, ruleType RuleType) {
	hash := rule.hash()
	for _, existing := range s.byHash[hash] {
		if slices.Equal(existing.literals, rule.literals) {
			return
		}
	}
	s.byType[ruleType] = append(s.byType[ruleType], rule)
	s.byID = append(s.byID, rule)
	rule.ruleType = ruleType
	s.byHash[hash] = append(s.byHash[hash], rule)
}

// Len is the number of rules.
func (s *RuleSet) Len() int { return len(s.byID) }

// RuleByID returns the rule added at a position.
func (s *RuleSet) RuleByID(id int) *Rule { return s.byID[id] }

// Rules lists the rules of the given types, or of all types, by type priority and then order added.
func (s *RuleSet) Rules(types ...RuleType) []*Rule {
	if len(types) == 0 {
		types = ruleTypes
	}
	types = slices.Clone(types)
	slices.Sort(types)
	var rules []*Rule
	for _, ruleType := range types {
		rules = append(rules, s.byType[ruleType]...)
	}
	return rules
}

func (s *RuleSet) String() string {
	var b strings.Builder
	b.WriteString("\n")
	for _, ruleType := range ruleTypes {
		name := map[RuleType]string{TypePackage: "PACKAGE", TypeRequest: "REQUEST", TypeLearned: "LEARNED"}[ruleType]
		b.WriteString(name + strings.Repeat(" ", max(0, 8-len(name))) + ": ")
		for _, rule := range s.byType[ruleType] {
			b.WriteString(rule.String() + "\n")
		}
		b.WriteString("\n\n")
	}
	return b.String()
}
