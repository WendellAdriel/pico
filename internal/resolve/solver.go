package resolve

import (
	"fmt"
	"time"

	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/ui"
)

type branch struct {
	// literals are the alternatives not tried yet; 0 marks one the minimization step took.
	literals []int
	level    int
}

// Solver is Composer's CDCL SAT solver over the pool's package literals.
type Solver struct {
	policy         Policy
	pool           *Pool
	io             IO
	rules          *RuleSet
	watchGraph     *watchGraph
	decisions      *Decisions
	fixed          map[int]bool
	propagateIndex int
	branches       []branch
	problems       []*Problem
	learnedPool    [][]*Rule
	learnedWhy     map[*Rule]int

	// learnedPositiveLiteral is Composer's testFlagLearnedPositiveLiteral, for tests.
	learnedPositiveLiteral bool
}

// NewSolver builds a solver for a pool. io may be nil.
func NewSolver(policy Policy, pool *Pool, io IO) *Solver {
	return &Solver{policy: policy, pool: pool, io: io}
}

// RuleSetSize is the number of rules of the last solve.
func (s *Solver) RuleSetSize() int { return s.rules.Len() }

// Pool is the solver's pool.
func (s *Solver) Pool() *Pool { return s.pool }

// SolverProblemsError is SolverProblemsException: the request has no solution, for these reasons.
type SolverProblemsError struct {
	Problems    []*Problem
	LearnedPool [][]*Rule
}

func (e *SolverProblemsError) Error() string { return "Failed resolving dependencies" }

// Solve finds the packages to install. It returns a *SolverProblemsError when there is no solution.
func (s *Solver) Solve(request *Request, filter platform.Filter) (transaction *LockTransaction, err error) {
	defer func() {
		if recovered := recover(); recovered != nil {
			switch failure := recovered.(type) {
			case solverBug:
				transaction, err = nil, failure
			case phpTypeError:
				transaction, err = nil, failure
			default:
				panic(recovered)
			}
		}
	}()
	s.fixed = map[int]bool{}
	for _, pkg := range request.FixedPackages() {
		s.fixed[pkg.ID()] = true
	}
	writeError(s.io, ui.Debug, "Generating rules")
	if s.rules, err = generateRules(s.pool, request, filter); err != nil {
		return nil, err
	}
	s.checkForRootRequireProblems(request, filter)
	// The rule generator skips locked packages a filter list dropped; this reports them.
	s.checkForFilterListRemovedLockedPackages(request)
	s.decisions = newDecisions(s.pool)
	s.watchGraph = newWatchGraph()
	s.learnedWhy = map[*Rule]int{}
	for _, rule := range s.rules.Rules() {
		s.watchGraph.insert(newWatchNode(rule))
	}
	s.makeAssertionRuleDecisions()

	writeError(s.io, ui.Debug, "Resolving dependencies through SAT")
	started := time.Now()
	s.runSat()
	writeError(s.io, ui.Debug, "")
	writeError(s.io, ui.Verbose, fmt.Sprintf("Dependency resolution completed in %.3f seconds", time.Since(started).Seconds()))
	if len(s.problems) > 0 {
		return nil, &SolverProblemsError{s.problems, s.learnedPool}
	}
	return newLockTransaction(s.pool, request.PresentMap(), request.FixedPackages(), s.decisions)
}

func (s *Solver) makeAssertionRuleDecisions() {
	decisionStart := s.decisions.Len() - 1
	for ruleIndex := 0; ruleIndex < s.rules.Len(); ruleIndex++ {
		rule := s.rules.RuleByID(ruleIndex)
		if !rule.IsAssertion() || rule.disabled {
			continue
		}
		literal := rule.literals[0]
		if !s.decisions.decided(literal) {
			s.decisions.decide(literal, 1, rule)
			continue
		}
		if s.decisions.satisfy(literal) {
			continue
		}
		if rule.ruleType == TypeLearned {
			rule.disable()
			continue
		}
		conflict := s.decisions.decisionRule(literal)
		problem := newProblem()
		problem.addRule(rule)
		problem.addRule(conflict)
		if conflict.ruleType == TypePackage {
			rule.disable()
			s.problems = append(s.problems, problem)
			continue
		}
		for _, assertRule := range s.rules.Rules(TypeRequest) {
			if assertRule.disabled || !assertRule.IsAssertion() || abs(literal) != abs(assertRule.literals[0]) {
				continue
			}
			problem.addRule(assertRule)
			assertRule.disable()
		}
		s.problems = append(s.problems, problem)
		s.decisions.resetToOffset(decisionStart)
		ruleIndex = -1
	}
}

func (s *Solver) checkForRootRequireProblems(request *Request, filter platform.Filter) {
	for _, require := range request.Requires() {
		if filter.IsIgnored(require.Name) {
			continue
		}
		constraint := filter.FilterConstraint(require.Name, require.Constraint, true)
		if len(s.pool.WhatProvides(require.Name, constraint)) > 0 {
			continue
		}
		rule := newGenericRule(nil, ReasonRootRequire)
		rule.packageName, rule.constraint = require.Name, constraint
		problem := newProblem()
		problem.addRule(rule)
		s.problems = append(s.problems, problem)
	}
}

func (s *Solver) propagate(level int) *Rule {
	for s.decisions.validOffset(s.propagateIndex) {
		decision := s.decisions.atOffset(s.propagateIndex)
		conflict := s.watchGraph.propagateLiteral(decision.Literal, level, s.decisions)
		s.propagateIndex++
		if conflict != nil {
			return conflict
		}
	}
	return nil
}

func (s *Solver) revert(level int) {
	for s.decisions.Len() > 0 {
		literal := s.decisions.lastLiteral()
		if s.decisions.undecided(literal) || s.decisions.decisionLevel(literal) <= level {
			break
		}
		s.decisions.revertLast()
		s.propagateIndex = s.decisions.Len()
	}
	for len(s.branches) > 0 && s.branches[len(s.branches)-1].level >= level {
		s.branches = s.branches[:len(s.branches)-1]
	}
}

func (s *Solver) setPropagateLearn(level, literal int, rule *Rule) int {
	level++
	s.decisions.decide(literal, level, rule)
	for {
		rule = s.propagate(level)
		if rule == nil {
			return level
		}
		if level == 1 {
			s.analyzeUnsolvable(rule)
			return 0
		}
		learnLiteral, newLevel, newRule, why := s.analyze(level, rule)
		if newLevel <= 0 || newLevel >= level {
			panic(solverBug{fmt.Sprintf("Trying to revert to invalid level %d from level %d.", newLevel, level)})
		}
		level = newLevel
		s.revert(level)
		s.rules.add(newRule, TypeLearned)
		s.learnedWhy[newRule] = why
		node := newWatchNode(newRule)
		node.watch2OnHighest(s.decisions)
		s.watchGraph.insert(node)
		s.decisions.decide(learnLiteral, level, newRule)
	}
}

func (s *Solver) selectAndInstall(level int, decisionQueue []int, rule *Rule) int {
	literals := s.policy.SelectPreferredPackages(s.pool, decisionQueue, rule.requiredPackage())
	selected := literals[0]
	if len(literals) > 1 {
		s.branches = append(s.branches, branch{literals: append([]int(nil), literals[1:]...), level: level})
	}
	return s.setPropagateLearn(level, selected, rule)
}

// analyze is the conflict analysis: it walks the decisions back from the conflict to the first unique
// implication point and returns the literal to learn, the level to go back to and the learned rule.
func (s *Solver) analyze(level int, rule *Rule) (int, int, *Rule, int) {
	analyzedRule := rule
	ruleLevel, num, l1num := 1, 0, 0
	seen := map[int]bool{}
	learnedLiteral, hasLearned := 0, false
	var otherLearned []int
	decisionID := s.decisions.Len()
	s.learnedPool = append(s.learnedPool, nil)
	last := len(s.learnedPool) - 1

	classify := func(literal int) {
		switch l := s.decisions.decisionLevel(literal); l {
		case 1:
			l1num++
		case level:
			num++
		default:
			otherLearned = append(otherLearned, literal)
			ruleLevel = max(ruleLevel, l)
		}
	}

outer:
	for {
		s.learnedPool[last] = append(s.learnedPool[last], rule)
		for _, literal := range rule.literals {
			if rule.IsMultiConflict() && !s.decisions.decided(literal) {
				continue
			}
			if s.decisions.satisfy(literal) || seen[abs(literal)] {
				continue
			}
			seen[abs(literal)] = true
			classify(literal)
		}

		for l1retry := true; l1retry; {
			l1retry = false
			if num == 0 {
				l1num--
				if l1num == 0 {
					break outer
				}
			}
			var literal int
			for {
				if decisionID <= 0 {
					panic(solverBug{fmt.Sprintf("Reached invalid decision id %d while looking through %s for a literal present in the analyzed rule %s.", decisionID, rule, analyzedRule)})
				}
				decisionID--
				literal = s.decisions.atOffset(decisionID).Literal
				if seen[abs(literal)] {
					break
				}
			}
			delete(seen, abs(literal))

			if num != 0 {
				num--
				if num == 0 {
					if literal < 0 {
						s.learnedPositiveLiteral = true
					}
					learnedLiteral, hasLearned = -literal, true
					if l1num == 0 {
						break outer
					}
					for _, other := range otherLearned {
						delete(seen, abs(other))
					}
					l1num++
					l1retry = true
					continue
				}
			}
			reason := s.decisions.atOffset(decisionID).Reason
			if !reason.IsMultiConflict() {
				continue
			}
			for _, ruleLiteral := range reason.literals {
				if !seen[abs(ruleLiteral)] && s.decisions.satisfy(-ruleLiteral) {
					s.learnedPool[last] = append(s.learnedPool[last], reason)
					classify(ruleLiteral)
					seen[abs(ruleLiteral)] = true
					break
				}
			}
			l1retry = true
		}
		rule = s.decisions.atOffset(decisionID).Reason
	}

	if !hasLearned {
		panic(solverBug{fmt.Sprintf("Did not find a learnable literal in analyzed rule %s.", analyzedRule)})
	}
	newRule := newGenericRule(append([]int{learnedLiteral}, otherLearned...), ReasonLearned)
	newRule.learnedWhy = last
	return learnedLiteral, ruleLevel, newRule, last
}

func (s *Solver) analyzeUnsolvableRule(problem *Problem, conflictRule *Rule, ruleSeen map[*Rule]bool) {
	ruleSeen[conflictRule] = true
	if conflictRule.ruleType == TypeLearned {
		for _, problemRule := range s.learnedPool[s.learnedWhy[conflictRule]] {
			if !ruleSeen[problemRule] {
				s.analyzeUnsolvableRule(problem, problemRule, ruleSeen)
			}
		}
		return
	}
	if conflictRule.ruleType == TypePackage {
		return
	}
	problem.nextSection()
	problem.addRule(conflictRule)
}

func (s *Solver) analyzeUnsolvable(conflictRule *Rule) {
	problem := newProblem()
	problem.addRule(conflictRule)
	ruleSeen := map[*Rule]bool{}
	s.analyzeUnsolvableRule(problem, conflictRule, ruleSeen)
	s.problems = append(s.problems, problem)

	seen := map[int]bool{}
	markUnsatisfied := func(literals []int) {
		for _, literal := range literals {
			if !s.decisions.satisfy(literal) {
				seen[abs(literal)] = true
			}
		}
	}
	markUnsatisfied(conflictRule.literals)
	for i := s.decisions.Len() - 1; i >= 0; i-- {
		decision := s.decisions.atOffset(i)
		if !seen[abs(decision.Literal)] {
			continue
		}
		problem.addRule(decision.Reason)
		s.analyzeUnsolvableRule(problem, decision.Reason, ruleSeen)
		markUnsatisfied(decision.Reason.literals)
	}
}

// requestRulesStep is step 2 of the main loop: decide the root requires and fixed packages. It
// returns the new level and whether the loop must restart.
func (s *Solver) requestRulesStep(level int) (int, bool, bool) {
	requestRules := s.rules.Rules(TypeRequest)
	for i, rule := range requestRules {
		if rule.disabled {
			continue
		}
		var decisionQueue []int
		noneSatisfied := true
		for _, literal := range rule.literals {
			if s.decisions.satisfy(literal) {
				noneSatisfied = false
				break
			}
			if literal > 0 && s.decisions.undecided(literal) {
				decisionQueue = append(decisionQueue, literal)
			}
		}
		if !noneSatisfied || len(decisionQueue) == 0 {
			continue
		}
		var pruned []int
		for _, literal := range decisionQueue {
			if s.fixed[abs(literal)] {
				pruned = append(pruned, literal)
			}
		}
		if len(pruned) > 0 {
			decisionQueue = pruned
		}
		oldLevel := level
		level = s.selectAndInstall(level, decisionQueue, rule)
		if level == 0 {
			return 0, false, true
		}
		if level <= oldLevel {
			// The loop restarts when the rule that backtracked was not the last request rule.
			return level, i+1 < len(requestRules), false
		}
	}
	return level, false, false
}

func (s *Solver) runSat() {
	s.propagateIndex = 0
	level := 1
	systemLevel := level + 1
	for {
		if level == 1 {
			if conflict := s.propagate(level); conflict != nil {
				s.analyzeUnsolvable(conflict)
				return
			}
		}
		if level < systemLevel {
			var restart, done bool
			level, restart, done = s.requestRulesStep(level)
			if done {
				return
			}
			systemLevel = level + 1
			if restart {
				continue
			}
		}
		if level < systemLevel {
			systemLevel = level
		}

		rulesCount := s.rules.Len()
		pass := 1
		writeError(s.io, ui.Debug, "Looking at all rules.")
		for i, n := 0, 0; n < rulesCount; i, n = i+1, n+1 {
			if i == rulesCount {
				// Composer overwrites this line on each later pass.
				message := fmt.Sprintf("Something's changed, looking at all rules again (pass #%d)", pass)
				if status, ok := s.io.(statusWriter); ok {
					status.StatusErrorAt(ui.Debug, message)
				} else {
					writeError(s.io, ui.Debug, message)
				}
				i = 0
				pass++
			}
			rule := s.rules.RuleByID(i)
			if rule.disabled {
				continue
			}
			decisionQueue, fulfilled := s.unfulfilledPositiveLiterals(rule)
			if fulfilled || len(decisionQueue) < 2 {
				continue
			}
			level = s.selectAndInstall(level, decisionQueue, rule)
			if level == 0 {
				return
			}
			rulesCount = s.rules.Len()
			n = -1
		}
		if level < systemLevel {
			continue
		}

		if lastLiteral, lastLevel, ok := s.minimizationCandidate(); ok {
			level = lastLevel
			s.revert(level)
			why := s.decisions.lastReason()
			level = s.setPropagateLearn(level, lastLiteral, why)
			if level == 0 {
				return
			}
			continue
		}
		return
	}
}

// unfulfilledPositiveLiterals returns the undecided positive literals of a rule whose negative literals
// are all installed and positive ones not installed; fulfilled reports any other rule.
func (s *Solver) unfulfilledPositiveLiterals(rule *Rule) ([]int, bool) {
	var queue []int
	for _, literal := range rule.literals {
		if literal <= 0 {
			if !s.decisions.decidedInstall(literal) {
				return nil, true
			}
			continue
		}
		if s.decisions.decidedInstall(literal) {
			return nil, true
		}
		if s.decisions.undecided(literal) {
			queue = append(queue, literal)
		}
	}
	return queue, false
}

// minimizationCandidate finds a branch alternative decided at a deeper level than its branch, takes it
// off the branch and returns it with the branch level.
func (s *Solver) minimizationCandidate() (int, int, bool) {
	lastLiteral, lastLevel, lastIndex, lastOffset, found := 0, 0, 0, 0, false
	for i := len(s.branches) - 1; i >= 0; i-- {
		for offset, literal := range s.branches[i].literals {
			if literal > 0 && s.decisions.decisionLevel(literal) > s.branches[i].level+1 {
				lastLiteral, lastLevel, lastIndex, lastOffset, found = literal, s.branches[i].level, i, offset, true
			}
		}
	}
	if found {
		s.branches[lastIndex].literals[lastOffset] = 0
	}
	return lastLiteral, lastLevel, found
}

// checkForFilterListRemovedLockedPackages reports the locked packages a filter list dropped from the pool.
func (s *Solver) checkForFilterListRemovedLockedPackages(request *Request) {
	for _, pkg := range request.LockedPackages() {
		reason := s.pool.PolicyRemovalReason(pkg.Name(), pkg.Version())
		if reason == nil || reason.Type != RemovedFilterList {
			continue
		}
		rule := newGenericRule(nil, ReasonLockedFilterListRemoved)
		rule.pkg = pkg
		problem := newProblem()
		problem.addRule(rule)
		s.problems = append(s.problems, problem)
	}
}
