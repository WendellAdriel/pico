package cli

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/ui"
)

// CommandNotFoundError carries the alternatives Symfony offers when a name matches no command.
type CommandNotFoundError struct {
	Message      string
	Alternatives []string
	// Namespace is true when the namespace part of the name matched nothing or was ambiguous.
	Namespace bool
	card      ui.Card
}

func (e *CommandNotFoundError) Card() ui.Card { return e.card }

// notFoundCard words a failed lookup. Its Try lists the alternatives Pico can run.
func (r *registry) notFoundCard(title string, alternatives []string) ui.Card {
	card := ui.Card{Tone: ui.ToneError, Title: title}
	for _, alternative := range alternatives {
		if command, ok := r.byName[alternative]; ok && command.Run != nil {
			card.Try = append(card.Try, ui.Escape("pico "+alternative))
		}
	}
	if len(card.Try) == 0 {
		card.Try = []string{"<pico-name>pico list</pico-name> <pico-muted>shows every command</pico-muted>"}
	}
	return card
}

func (e *CommandNotFoundError) Error() string {
	return e.Message
}

// registry holds commands by name and by alias in registration order, as Symfony's Application does:
// each command is followed by its aliases. Suggestions keep that order.
type registry struct {
	commands []*Command
	byName   map[string]*Command
	order    []string
	// worded rewrites the commands' texts to name Pico the first time something shows them, so a run that
	// shows no help skips the work.
	worded sync.Once
}

// wording gives every command Pico's wording, once.
func (r *registry) wording() {
	r.worded.Do(func() {
		for _, c := range r.commands {
			*c = withPicoWording(*c)
		}
	})
}

func newRegistry(commands []*Command) *registry {
	r := &registry{commands: commands, byName: map[string]*Command{}}
	for _, c := range commands {
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			if _, taken := r.byName[name]; !taken {
				r.byName[name] = c
				r.order = append(r.order, name)
			}
		}
	}
	return r
}

// add registers a command after the built-in ones, as Application::add does.
func (r *registry) add(c *Command) {
	r.commands = append(r.commands, c)
	for _, name := range append([]string{c.Name}, c.Aliases...) {
		if _, taken := r.byName[name]; !taken {
			r.byName[name] = c
			r.order = append(r.order, name)
		}
	}
}

// find follows Symfony's Application::find: exact names and aliases, then unambiguous abbreviations.
func (r *registry) find(name string, width int) (*Command, error) {
	if c, ok := r.byName[name]; ok {
		return c, nil
	}
	all := r.order
	expr := abbreviationPattern(name)
	matches := grep(regexp.MustCompile("^"+expr), all)
	if len(matches) == 0 {
		matches = grep(regexp.MustCompile("(?i)^"+expr), all)
	}
	if len(matches) == 0 || len(grep(regexp.MustCompile("(?i)^"+expr+"$"), matches)) < 1 {
		if pos := strings.LastIndex(name, ":"); pos >= 0 {
			if _, err := r.findNamespace(name[:pos]); err != nil {
				return nil, err
			}
		}
		message := fmt.Sprintf(`Command "%s" is not defined.`, name)
		var visible []string
		for _, alternative := range findAlternatives(name, all) {
			if !r.byName[alternative].Hidden {
				visible = append(visible, alternative)
			}
		}
		return nil, &CommandNotFoundError{Message: message + didYouMean(visible), Alternatives: visible,
			card: r.notFoundCard("Pico has no "+ui.Escape(name)+" command", visible)}
	}

	if len(matches) > 1 {
		var kept []string
		for _, match := range matches {
			command := r.byName[match].Name
			if command == match || !slices.Contains(matches, command) {
				kept = appendUnique(kept, match)
			}
		}
		matches = kept
	}
	if len(matches) > 1 {
		maxLen := 0
		for _, match := range matches {
			maxLen = max(maxLen, len(match))
		}
		r.wording()
		var visible, suggestions []string
		for _, match := range matches {
			command := r.byName[match]
			if command.Hidden {
				continue
			}
			visible = append(visible, match)
			abbrev := match + strings.Repeat(" ", maxLen-len(match)) + " " + command.Description
			if usable := width - 10; len(abbrev) > usable && usable > 3 {
				abbrev = abbrev[:usable-3] + "..."
			}
			suggestions = append(suggestions, abbrev)
		}
		if len(visible) > 1 {
			return nil, &CommandNotFoundError{
				Message:      fmt.Sprintf("Command \"%s\" is ambiguous.\nDid you mean one of these?\n    %s.", name, strings.Join(suggestions, "\n    ")),
				Alternatives: visible,
				card:         r.notFoundCard(ui.Escape(name)+" matches several commands", visible),
			}
		}
		matches = visible
	}

	command := r.byName[matches[0]]
	if command.Hidden {
		return nil, &CommandNotFoundError{Message: fmt.Sprintf(`The command "%s" does not exist.`, name),
			card: r.notFoundCard("Pico has no "+ui.Escape(name)+" command", nil)}
	}
	return command, nil
}

// namespaces lists every namespace of visible commands and aliases, as Application::getNamespaces does.
func (r *registry) namespaces() []string {
	var all []string
	for _, c := range r.commands {
		if c.Hidden {
			continue
		}
		for _, name := range append([]string{c.Name}, c.Aliases...) {
			for _, namespace := range allNamespaces(name) {
				all = appendUnique(all, namespace)
			}
		}
	}
	return all
}

func (r *registry) findNamespace(namespace string) (string, error) {
	all := r.namespaces()
	found := grep(regexp.MustCompile("^"+abbreviationPattern(namespace)), all)
	if len(found) == 0 {
		alternatives := findAlternatives(namespace, all)
		return "", &CommandNotFoundError{
			Message:      fmt.Sprintf(`There are no commands defined in the "%s" namespace.`, namespace) + didYouMean(alternatives),
			Alternatives: alternatives,
			Namespace:    true,
			card:         r.notFoundCard("Pico has no "+ui.Escape(namespace)+" commands", nil),
		}
	}
	exact := slices.Contains(found, namespace)
	if len(found) > 1 && !exact {
		return "", &CommandNotFoundError{
			Message:      fmt.Sprintf("The namespace \"%s\" is ambiguous.\nDid you mean one of these?\n    %s.", namespace, strings.Join(found, "\n    ")),
			Alternatives: found,
			Namespace:    true,
			card:         r.notFoundCard(ui.Escape(namespace)+" matches several command groups", nil),
		}
	}
	if exact {
		return namespace, nil
	}
	return found[0], nil
}

func allNamespaces(name string) []string {
	parts := strings.Split(name, ":")
	parts = parts[:len(parts)-1]
	var namespaces []string
	for i := range parts {
		namespaces = append(namespaces, strings.Join(parts[:i+1], ":"))
	}
	return namespaces
}

// abbreviationPattern lets each colon-separated part of a name match the start of a word.
func abbreviationPattern(name string) string {
	parts := strings.Split(name, ":")
	for i, part := range parts {
		parts[i] = regexp.QuoteMeta(part)
	}
	return strings.Join(parts, "[^:]*:") + "[^:]*"
}

func grep(pattern *regexp.Regexp, values []string) []string {
	var matched []string
	for _, v := range values {
		if pattern.MatchString(v) {
			matched = append(matched, v)
		}
	}
	return matched
}

func appendUnique(values []string, value string) []string {
	if slices.Contains(values, value) {
		return values
	}
	return append(values, value)
}

func didYouMean(alternatives []string) string {
	switch len(alternatives) {
	case 0:
		return ""
	case 1:
		return "\n\nDid you mean this?\n    " + alternatives[0]
	default:
		return "\n\nDid you mean one of these?\n    " + strings.Join(alternatives, "\n    ")
	}
}

// findAlternatives follows Symfony's Application::findAlternatives, scoring names by Levenshtein distance.
func findAlternatives(name string, collection []string) []string {
	const threshold = 1000
	alternatives := map[string]int{}
	for i, subname := range strings.Split(name, ":") {
		for _, item := range collection {
			parts := strings.Split(item, ":")
			current, exists := alternatives[item]
			if i >= len(parts) {
				if exists {
					alternatives[item] = current + threshold
				}
				continue
			}
			distance := levenshtein(subname, parts[i])
			switch {
			case float64(distance) <= float64(len(subname))/3 || (subname != "" && strings.Contains(parts[i], subname)):
				alternatives[item] = current + distance
			case exists:
				alternatives[item] = current + threshold
			}
		}
	}
	for _, item := range collection {
		distance := levenshtein(name, item)
		if float64(distance) <= float64(len(name))/3 || strings.Contains(item, name) {
			if current, exists := alternatives[item]; exists {
				alternatives[item] = current - distance
			} else {
				alternatives[item] = distance
			}
		}
	}
	var names []string
	for item, score := range alternatives {
		if score < 2*threshold {
			names = append(names, item)
		}
	}
	slices.SortFunc(names, naturalCaseCompare)
	return names
}

// levenshtein counts byte edits, as PHP's levenshtein does.
func levenshtein(a, b string) int {
	previous := make([]int, len(b)+1)
	for j := range previous {
		previous[j] = j
	}
	for i := 1; i <= len(a); i++ {
		current := make([]int, len(b)+1)
		current[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			current[j] = min(previous[j]+1, current[j-1]+1, previous[j-1]+cost)
		}
		previous = current
	}
	return previous[len(b)]
}

// naturalCaseCompare orders names as PHP's ksort with SORT_NATURAL | SORT_FLAG_CASE does for command names.
func naturalCaseCompare(a, b string) int {
	a, b = strings.ToLower(a), strings.ToLower(b)
	for a != "" && b != "" {
		if isDigit(a[0]) && isDigit(b[0]) {
			numberA, restA := leadingNumber(a)
			numberB, restB := leadingNumber(b)
			if c := compareNumbers(numberA, numberB); c != 0 {
				return c
			}
			a, b = restA, restB
			continue
		}
		if a[0] != b[0] {
			return int(a[0]) - int(b[0])
		}
		a, b = a[1:], b[1:]
	}
	return len(a) - len(b)
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func leadingNumber(s string) (string, string) {
	i := 0
	for i < len(s) && isDigit(s[i]) {
		i++
	}
	return strings.TrimLeft(s[:i], "0"), s[i:]
}

func compareNumbers(a, b string) int {
	if len(a) != len(b) {
		return len(a) - len(b)
	}
	return strings.Compare(a, b)
}
