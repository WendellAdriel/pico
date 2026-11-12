package resolve

// Problem is one reason the request cannot be solved: the rules involved, grouped in sections.
type Problem struct {
	seen     map[*Rule]bool
	sections [][]*Rule
	section  int
}

func newProblem() *Problem { return &Problem{seen: map[*Rule]bool{}} }

func (p *Problem) addRule(rule *Rule) {
	if p.seen[rule] {
		return
	}
	p.seen[rule] = true
	for len(p.sections) <= p.section {
		p.sections = append(p.sections, nil)
	}
	p.sections[p.section] = append(p.sections[p.section], rule)
}

func (p *Problem) nextSection() { p.section++ }

// Rules lists the problem's rules, the last section first, as getPrettyString merges them.
func (p *Problem) Rules() []*Rule {
	var rules []*Rule
	for i := len(p.sections) - 1; i >= 0; i-- {
		rules = append(rules, p.sections[i]...)
	}
	return rules
}
