package resolve

import (
	"fmt"

	"github.com/WendellAdriel/pico/internal/packages"
)

// describePackage is a package's PHP string form: its unique name, plus the alias note for aliases.
func describePackage(pkg packages.Interface) string {
	if s, ok := pkg.(fmt.Stringer); ok {
		return s.String()
	}
	return packages.UniqueName(pkg)
}

// watchNode watches two literals of a rule, or all literals of a multi-conflict rule.
type watchNode struct {
	rule   *Rule
	watch1 int
	watch2 int
}

func newWatchNode(rule *Rule) *watchNode {
	node := &watchNode{rule: rule}
	if len(rule.literals) > 0 {
		node.watch1 = rule.literals[0]
	}
	if len(rule.literals) > 1 {
		node.watch2 = rule.literals[1]
	}
	return node
}

// watch2OnHighest watches the literal decided last, so the rule is checked again first on backtrack.
func (n *watchNode) watch2OnHighest(decisions *Decisions) {
	if len(n.rule.literals) < 3 || n.rule.IsMultiConflict() {
		return
	}
	watchLevel := 0
	for _, literal := range n.rule.literals {
		if level := decisions.decisionLevel(literal); level > watchLevel {
			n.watch2 = literal
			watchLevel = level
		}
	}
}

func (n *watchNode) otherWatch(literal int) int {
	if n.watch1 == literal {
		return n.watch2
	}
	return n.watch1
}

func (n *watchNode) moveWatch(from, to int) {
	if n.watch1 == from {
		n.watch1 = to
	} else {
		n.watch2 = to
	}
}

// watchEntry is an element of a watch chain, a doubly linked list as Composer's RuleWatchChain.
type watchEntry struct {
	node       *watchNode
	prev, next *watchEntry
}

type watchChain struct{ head *watchEntry }

func (c *watchChain) unshift(node *watchNode) {
	entry := &watchEntry{node: node, next: c.head}
	if c.head != nil {
		c.head.prev = entry
	}
	c.head = entry
}

func (c *watchChain) remove(entry *watchEntry) {
	if entry.prev != nil {
		entry.prev.next = entry.next
	} else {
		c.head = entry.next
	}
	if entry.next != nil {
		entry.next.prev = entry.prev
	}
}

// watchGraph finds the rules to check when a literal is decided, through the literals they watch.
type watchGraph struct {
	chains map[int]*watchChain
}

func newWatchGraph() *watchGraph { return &watchGraph{chains: map[int]*watchChain{}} }

func (g *watchGraph) chain(literal int) *watchChain {
	chain := g.chains[literal]
	if chain == nil {
		chain = &watchChain{}
		g.chains[literal] = chain
	}
	return chain
}

func (g *watchGraph) insert(node *watchNode) {
	if node.rule.IsAssertion() {
		return
	}
	if node.rule.IsMultiConflict() {
		for _, literal := range node.rule.literals {
			g.chain(literal).unshift(node)
		}
		return
	}
	g.chain(node.watch1).unshift(node)
	g.chain(node.watch2).unshift(node)
}

// propagateLiteral decides what the decided literal forces through the rules watching its inverse and
// returns the first rule that cannot hold, if any.
func (g *watchGraph) propagateLiteral(decidedLiteral, level int, decisions *Decisions) *Rule {
	literal := -decidedLiteral
	chain := g.chains[literal]
	if chain == nil {
		return nil
	}
	for entry := chain.head; entry != nil; {
		node := entry.node
		rule := node.rule
		if rule.IsMultiConflict() {
			for _, other := range rule.literals {
				if literal != other && !decisions.satisfy(other) {
					if decisions.conflict(other) {
						return rule
					}
					decisions.decide(other, level, rule)
				}
			}
			entry = entry.next
			continue
		}
		otherWatch := node.otherWatch(literal)
		if !rule.disabled && !decisions.satisfy(otherWatch) {
			alternative, found := 0, false
			for _, ruleLiteral := range rule.literals {
				if ruleLiteral != literal && ruleLiteral != otherWatch && !decisions.conflict(ruleLiteral) {
					alternative, found = ruleLiteral, true
					break
				}
			}
			if found {
				next := entry.next
				node.moveWatch(literal, alternative)
				chain.remove(entry)
				g.chain(alternative).unshift(node)
				entry = next
				continue
			}
			if decisions.conflict(otherWatch) {
				return rule
			}
			decisions.decide(otherWatch, level, rule)
		}
		entry = entry.next
	}
	return nil
}
