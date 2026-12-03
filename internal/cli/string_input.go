package cli

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
)

const quotedString = `(?:"([^"\\]*(?:\\.[^"\\]*)*)"|'([^'\\]*(?:\\.[^'\\]*)*)')`

var (
	inputSpace         = lazyregexp.New(`^\s+`)
	inputQuotedOption  = lazyregexp.New(`^([^="'\s]+?)(=?)(` + quotedString + `+)`)
	inputQuoted        = lazyregexp.New(`^` + quotedString)
	inputUnquotedWords = lazyregexp.New(`^([^\s\\]+?)`)
	quotePairs         = strings.NewReplacer(`"'`, "", `'"`, "", `''`, "", `""`, "")
)

// tokenizeStringInput is Symfony 5.4's StringInput::tokenize: it splits a command line the way global's
// rerun reads it.
func tokenizeStringInput(input string) ([]string, error) {
	var tokens []string
	var token *strings.Builder
	add := func(s string) {
		if token == nil {
			token = &strings.Builder{}
		}
		token.WriteString(s)
	}
	for cursor := 0; cursor < len(input); {
		rest := input[cursor:]
		if rest[0] == '\\' {
			if cursor+1 < len(input) {
				add(input[cursor+1 : cursor+2])
			} else {
				add("")
			}
			cursor += 2
			continue
		}
		var match []string
		switch {
		case inputSpace.MatchString(rest):
			match = inputSpace.FindStringSubmatch(rest)
			if token != nil {
				tokens = append(tokens, token.String())
				token = nil
			}
		case inputQuotedOption.MatchString(rest):
			match = inputQuotedOption.FindStringSubmatch(rest)
			quoted := match[3]
			add(match[1] + match[2] + stripCSlashes(quotePairs.Replace(quoted[1:len(quoted)-1])))
		case inputQuoted.MatchString(rest):
			match = inputQuoted.FindStringSubmatch(rest)
			add(stripCSlashes(match[0][1 : len(match[0])-1]))
		case inputUnquotedWords.MatchString(rest):
			match = inputUnquotedWords.FindStringSubmatch(rest)
			add(match[1])
		default:
			return nil, fmt.Errorf(`Unable to parse input near "... %s ...".`, rest[:min(10, len(rest))])
		}
		cursor += len(match[0])
	}
	if token != nil {
		tokens = append(tokens, token.String())
	}
	return tokens, nil
}

// stripCSlashes is PHP's stripcslashes: it decodes C escapes, octal and hex bytes, and drops other
// backslashes.
func stripCSlashes(s string) string {
	var out strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			out.WriteByte(s[i])
			continue
		}
		i++
		switch c := s[i]; c {
		case 'n':
			out.WriteByte('\n')
		case 't':
			out.WriteByte('\t')
		case 'r':
			out.WriteByte('\r')
		case 'a':
			out.WriteByte('\a')
		case 'v':
			out.WriteByte('\v')
		case 'b':
			out.WriteByte('\b')
		case 'f':
			out.WriteByte('\f')
		case 'x':
			end := i + 1
			for end < len(s) && end < i+3 && strings.ContainsRune("0123456789abcdefABCDEF", rune(s[end])) {
				end++
			}
			if end == i+1 {
				out.WriteByte('x')
				continue
			}
			n, _ := strconv.ParseUint(s[i+1:end], 16, 8)
			out.WriteByte(byte(n))
			i = end - 1
		default:
			if c >= '0' && c <= '7' {
				end := i
				for end < len(s) && end < i+3 && s[end] >= '0' && s[end] <= '7' {
					end++
				}
				n, _ := strconv.ParseUint(s[i:end], 8, 16)
				out.WriteByte(byte(n)) // #nosec G115 -- PHP's stripcslashes keeps the low byte of \777 too.
				i = end - 1
				continue
			}
			out.WriteByte(c)
		}
	}
	return out.String()
}
