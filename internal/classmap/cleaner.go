package classmap

import "strings"

// typeKeywords are the declarations PhpFileCleaner and the parser look for. enum always counts: Pico
// scans as PHP 8.1 and later do on every PHP, a deliberate difference (decision 0018).
var typeKeywords = []string{"class", "interface", "trait", "enum"}

// rejectBytes are the bytes clean stops at: the starts of strings, comments, heredocs and closing
// tags, and the initials of the keywords.
var rejectBytes = func() (set [256]bool) {
	for _, c := range []byte("?\"'`</#" + "cite") {
		set[c] = true
	}
	return set
}()

// cleaner is PhpFileCleaner: strings and heredocs become null and comments go, so the class pattern
// only sees code. With a single declaration in the file it stops right after it. raw means the contents
// are the file itself rather than php_strip_whitespace output, so # comments are still there.
type cleaner struct {
	contents   string
	index      int
	maxMatches int
	raw        bool
}

func (c *cleaner) clean() string {
	var out strings.Builder
	if c.maxMatches > 1 {
		out.Grow(len(c.contents))
	}
	n := len(c.contents)
	for c.index < n {
		c.skipToPHP()
		out.WriteString("<?")
	code:
		for c.index < n {
			char := c.contents[c.index]
			switch {
			case char == '?' && c.peek('>'):
				out.WriteString("?>")
				c.index += 2
				break code
			case char == '"' || char == '\'' || char == '`':
				c.skipString(char)
				out.WriteString("null")
				continue
			case char == '<' && c.peek('<'):
				if label, length := heredocOpening(c.contents[c.index:]); length > 0 {
					c.index += length
					c.skipHeredoc(label)
					out.WriteString("null")
					continue
				}
			case char == '#' && c.raw && !c.peek('['):
				c.skipToNewline(true)
				continue
			case char == '/' && c.peek('/'):
				c.skipToNewline(c.raw)
				continue
			case char == '/' && c.peek('*'):
				c.skipComment()
				continue
			}
			if c.maxMatches == 1 {
				if match := c.declarationAt(); match != "" {
					out.WriteString(match)
					return out.String()
				}
			}
			c.index++
			skip := c.index
			for skip < n && !rejectBytes[c.contents[skip]] {
				skip++
			}
			skip -= c.index
			out.WriteByte(char)
			out.WriteString(c.contents[c.index : c.index+skip])
			c.index += skip
		}
	}
	return out.String()
}

// declarationAt matches {.\b(?<![\$:>])type\s++name}Ais one byte before the index, for a lowercase
// keyword starting at the index.
func (c *cleaner) declarationAt() string {
	for _, keyword := range typeKeywords {
		if keyword[0] != c.contents[c.index] || !strings.HasPrefix(c.contents[c.index:], keyword) {
			continue
		}
		before := c.index - 1
		if before < 0 || isWordByte(c.contents[before]) || strings.IndexByte(`$:>`, c.contents[before]) >= 0 {
			continue
		}
		end := c.index + len(keyword)
		spaces := end
		for spaces < len(c.contents) && isPCRESpace(c.contents[spaces]) {
			spaces++
		}
		if spaces == end || spaces >= len(c.contents) || !isNameStart(c.contents[spaces]) {
			continue
		}
		name := spaces + 1
		for name < len(c.contents) && isNameChar(c.contents[name]) {
			name++
		}
		return c.contents[before:name]
	}
	return ""
}

func (c *cleaner) skipToPHP() {
	for c.index < len(c.contents) {
		if c.contents[c.index] == '<' && c.peek('?') {
			c.index += 2
			return
		}
		c.index++
	}
}

func (c *cleaner) skipString(delimiter byte) {
	c.index++
	for c.index < len(c.contents) {
		c.index += strcspn(c.contents[c.index:], "\\"+string(delimiter))
		if c.index >= len(c.contents) {
			return
		}
		if c.contents[c.index] == '\\' && (c.peek('\\') || c.peek(delimiter)) {
			c.index += 2
			continue
		}
		if c.contents[c.index] == delimiter {
			c.index++
			return
		}
		c.index++
	}
}

func (c *cleaner) skipComment() {
	c.index += 2
	for c.index < len(c.contents) {
		c.index += strcspn(c.contents[c.index:], "*")
		if c.peek('/') {
			c.index += 2
			return
		}
		c.index++
	}
}

// skipToNewline moves to the end of the line. A comment in raw PHP also ends before ?>.
func (c *cleaner) skipToNewline(comment bool) {
	reject := "\r\n"
	if comment {
		reject += "?"
	}
	for {
		c.index += strcspn(c.contents[c.index:], reject)
		if !comment || c.index >= len(c.contents) || c.contents[c.index] != '?' || c.peek('>') {
			return
		}
		c.index++
	}
}

func (c *cleaner) skipHeredoc(label string) {
	for c.index < len(c.contents) {
		switch char := c.contents[c.index]; {
		case char == '\t' || char == ' ':
			c.index++
			continue
		case char == label[0] && strings.HasPrefix(c.contents[c.index:], label):
			after := c.index + len(label)
			if after >= len(c.contents) || !isHeredocLabelChar(c.contents[after]) {
				c.index = after
				return
			}
		}
		c.skipToNewline(false)
		for c.index < len(c.contents) && (c.contents[c.index] == '\r' || c.contents[c.index] == '\n') {
			c.index++
		}
	}
}

func (c *cleaner) peek(char byte) bool {
	return c.index+1 < len(c.contents) && c.contents[c.index+1] == char
}

// heredocOpening matches {<<<[ \t]*+(['"]?)([a-zA-Z_\x80-\xff][a-zA-Z0-9_\x80-\xff]*+)\1(?:\r\n|\n|\r)}A.
func heredocOpening(s string) (label string, length int) {
	i := 3
	if !strings.HasPrefix(s, "<<<") {
		return "", 0
	}
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	quote := byte(0)
	if i < len(s) && (s[i] == '\'' || s[i] == '"') {
		quote = s[i]
		i++
	}
	if i >= len(s) || !isHeredocLabelStart(s[i]) {
		return "", 0
	}
	j := i + 1
	for j < len(s) && isHeredocLabelChar(s[j]) {
		j++
	}
	label = s[i:j]
	if quote != 0 {
		if j >= len(s) || s[j] != quote {
			return "", 0
		}
		j++
	}
	switch {
	case strings.HasPrefix(s[j:], "\r\n"):
		j += 2
	case j < len(s) && (s[j] == '\n' || s[j] == '\r'):
		j++
	default:
		return "", 0
	}
	return label, j
}

func strcspn(s, reject string) int {
	if i := strings.IndexAny(s, reject); i >= 0 {
		return i
	}
	return len(s)
}

func isHeredocLabelStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x80
}

func isHeredocLabelChar(c byte) bool { return isHeredocLabelStart(c) || c >= '0' && c <= '9' }

// isWordByte is PCRE's \w without the u flag.
func isWordByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

// isPCRESpace is \s: space, \t, \n, \v, \f and \r.
func isPCRESpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }

// isNameStart and isNameChar are the class name classes [a-zA-Z_\x7f-\xff:] and [a-zA-Z0-9_\x7f-\xff:\-].
func isNameStart(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c >= 0x7f || c == ':'
}

func isNameChar(c byte) bool { return isNameStart(c) || c >= '0' && c <= '9' || c == '-' }
