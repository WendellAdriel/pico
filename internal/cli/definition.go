// Package cli is Pico's command line: Composer's commands, global options, and argument rules
// (Symfony Console 5.4 as bundled in the pinned Composer), with output kept apart from the renderer.
package cli

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/ui"
)

// consoleError is a message shown to people exactly as Composer words it, ending punctuation included.
// A color terminal shows Pico's title and body instead.
type consoleError struct {
	message string
	title   string
	body    []string
}

func (e *consoleError) Error() string {
	return e.message
}

func (e *consoleError) Card() ui.Card {
	if e.title == "" {
		return ui.Card{Tone: ui.ToneError, Title: "Check the command", Body: []string{ui.Escape(e.message)}}
	}
	return ui.Card{Tone: ui.ToneError, Title: e.title, Body: e.body}
}

// titled sets Pico's wording. Both texts are markup.
func (e *consoleError) titled(title string, body ...string) *consoleError {
	e.title, e.body = title, body
	return e
}

func consoleErrorf(format string, args ...any) *consoleError {
	return &consoleError{message: fmt.Sprintf(format, args...)}
}

// Argument is a positional argument. Default is nil, a string, or a []string.
type Argument struct {
	Name        string
	Required    bool
	Array       bool
	Description string
	Default     any
}

// Option is a named option. Shortcut holds Symfony's raw form, such as "v|vv|vvv".
// Default is nil, a bool, a string, or a []string.
type Option struct {
	Name          string
	Shortcut      string
	AcceptValue   bool
	ValueRequired bool
	Array         bool
	Negatable     bool
	Description   string
	Default       any
}

func (o Option) valueOptional() bool {
	return o.AcceptValue && !o.ValueRequired
}

func (o Option) shortcuts() []string {
	if o.Shortcut == "" {
		return nil
	}
	return strings.Split(o.Shortcut, "|")
}

type Definition struct {
	Arguments []Argument
	Options   []Option
}

func (d Definition) option(name string) (Option, bool) {
	for _, o := range d.Options {
		if o.Name == name {
			return o, true
		}
	}
	return Option{}, false
}

func (d Definition) optionForShortcut(shortcut string) (Option, bool) {
	for _, o := range d.Options {
		for _, s := range o.shortcuts() {
			if s == shortcut {
				return o, true
			}
		}
	}
	return Option{}, false
}

// negated returns the option that "--no-<name>" negates.
func (d Definition) negated(name string) (Option, bool) {
	for _, o := range d.Options {
		if o.Negatable && "no-"+o.Name == name {
			return o, true
		}
	}
	return Option{}, false
}

// withOptions returns d plus the options of extra, as Symfony's mergeApplicationDefinition does:
// an option both define keeps its place in d and takes extra's details.
func (d Definition) withOptions(extra []Option) Definition {
	merged := Definition{Arguments: d.Arguments, Options: append([]Option(nil), d.Options...)}
	for _, o := range extra {
		i := slices.IndexFunc(merged.Options, func(existing Option) bool { return existing.Name == o.Name })
		if i >= 0 {
			merged.Options[i] = o
			continue
		}
		merged.Options = append(merged.Options, o)
	}
	return merged
}

// synopsis follows Symfony's InputDefinition::getSynopsis.
func (d Definition) synopsis(short bool) string {
	var elements []string
	switch {
	case short && len(d.Options) > 0:
		elements = append(elements, "[options]")
	case !short:
		for _, o := range d.Options {
			value := ""
			if o.AcceptValue {
				value = " " + strings.ToUpper(o.Name)
				if o.valueOptional() {
					value = " [" + strings.ToUpper(o.Name) + "]"
				}
			}
			shortcut := ""
			if o.Shortcut != "" {
				shortcut = "-" + o.Shortcut + "|"
			}
			negation := ""
			if o.Negatable {
				negation = "|--no-" + o.Name
			}
			elements = append(elements, "["+shortcut+"--"+o.Name+value+negation+"]")
		}
	}
	if len(elements) > 0 && len(d.Arguments) > 0 {
		elements = append(elements, "[--]")
	}
	tail := ""
	for _, a := range d.Arguments {
		element := "<" + a.Name + ">"
		if a.Array {
			element += "..."
		}
		if !a.Required {
			element = "[" + element
			tail += "]"
		}
		elements = append(elements, element)
	}
	return strings.Join(elements, " ") + tail
}

// Command is one command. Run is nil for a Composer command Pico has not implemented yet.
type Command struct {
	Name        string
	Aliases     []string
	Description string
	Help        string
	Usages      []string
	Hidden      bool
	Definition  Definition
	Run         func(*Context) error
	// ignoreValidation is Symfony's ignoreValidationErrors: input the definition rejects still runs.
	ignoreValidation bool
	// scriptClass is the class name a script command's script is, which may be a command class.
	scriptClass string
	// classDescribed is set once the script's command class gave the command its own description.
	classDescribed bool
}

func (c Command) synopsis(short bool) string {
	return strings.TrimSpace(c.Name + " " + c.Definition.synopsis(short))
}

// processedHelp follows Symfony's Command::getProcessedHelp. self is how Pico was invoked and path is its full path.
func (c Command) processedHelp(self, path string) string {
	help := c.Help
	if help == "" {
		help = c.Description
	}
	return strings.NewReplacer(
		"%command.name%", c.Name,
		"%command.full_name%", programName(self)+" "+c.Name,
		"%pico.path%", path,
		"%pico.name%", filepath.Base(self),
	).Replace(help)
}
