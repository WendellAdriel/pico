package resolve

import (
	"fmt"
	"strconv"
)

// Decision is one literal the solver decided and the rule that made it.
type Decision struct {
	Literal int
	Reason  *Rule
}

// Decisions is the solver's assignment: for each package ID the level it was decided at, positive
// for install and negative for leave out, plus the queue of decisions in order.
type Decisions struct {
	pool   *Pool
	levels []int
	queue  []Decision
}

func newDecisions(pool *Pool) *Decisions {
	return &Decisions{pool: pool, levels: make([]int, pool.Count()+1)}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}

// solverBug is SolverBugException: a state the solver should never reach.
type solverBug struct{ message string }

func (e solverBug) Error() string {
	return e.message + "\nThis exception was most likely caused by a bug in Composer.\nPlease report the command you ran, the exact error you received, and your composer.json on https://github.com/composer/composer/issues - thank you!\n"
}

// phpTypeError is the TypeError PHP throws where upstream code reaches a state its types forbid.
type phpTypeError struct{ message string }

func (e phpTypeError) Error() string { return e.message }

func (d *Decisions) decide(literal, level int, why *Rule) {
	id := abs(literal)
	if previous := d.levels[id]; previous != 0 {
		panic(solverBug{fmt.Sprintf("Trying to decide %s on level %d, even though %s was previously decided as %d.",
			d.pool.LiteralToPrettyString(literal, nil), level, describePackage(d.pool.LiteralToPackage(literal)), previous)})
	}
	if literal > 0 {
		d.levels[id] = level
	} else {
		d.levels[id] = -level
	}
	d.queue = append(d.queue, Decision{literal, why})
}

func (d *Decisions) satisfy(literal int) bool {
	level := d.levels[abs(literal)]
	return literal > 0 && level > 0 || literal < 0 && level < 0
}

func (d *Decisions) conflict(literal int) bool {
	level := d.levels[abs(literal)]
	return level > 0 && literal < 0 || level < 0 && literal > 0
}

func (d *Decisions) decided(literal int) bool   { return d.levels[abs(literal)] != 0 }
func (d *Decisions) undecided(literal int) bool { return d.levels[abs(literal)] == 0 }

func (d *Decisions) decidedInstall(literal int) bool { return d.levels[abs(literal)] > 0 }

func (d *Decisions) decisionLevel(literal int) int { return abs(d.levels[abs(literal)]) }

func (d *Decisions) decisionRule(literal int) *Rule {
	id := abs(literal)
	for _, decision := range d.queue {
		if abs(decision.Literal) == id {
			return decision.Reason
		}
	}
	panic(solverBug{"Did not find a decision rule using " + strconv.Itoa(literal)})
}

func (d *Decisions) atOffset(offset int) Decision { return d.queue[offset] }

func (d *Decisions) validOffset(offset int) bool { return offset >= 0 && offset < len(d.queue) }

// lastReason fails like upstream when minimization reverts every decision, which Composer 2.11.2 reaches.
func (d *Decisions) lastReason() *Rule {
	if len(d.queue) == 0 {
		panic(phpTypeError{"Composer\\DependencyResolver\\Decisions::lastReason(): Return value must be of type Composer\\DependencyResolver\\Rule, null returned"})
	}
	return d.queue[len(d.queue)-1].Reason
}

func (d *Decisions) lastLiteral() int { return d.queue[len(d.queue)-1].Literal }

func (d *Decisions) resetToOffset(offset int) {
	for len(d.queue) > offset+1 {
		d.revertLast()
	}
}

func (d *Decisions) revertLast() {
	d.levels[abs(d.lastLiteral())] = 0
	d.queue = d.queue[:len(d.queue)-1]
}

// Len is the number of decisions.
func (d *Decisions) Len() int { return len(d.queue) }

// Queue lists the decisions in the order they were made.
func (d *Decisions) Queue() []Decision { return d.queue }

func (d *Decisions) String() string {
	s := "["
	for id, level := range d.levels {
		if id > 0 {
			s += strconv.Itoa(id) + ":" + strconv.Itoa(level) + ","
		}
	}
	return s + "]"
}
