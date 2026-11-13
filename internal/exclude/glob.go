// Package exclude ports the file filters Composer applies when it copies a package tree: the export-ignore
// rules of .gitattributes, composer.json's archive excludes, and the ArchivableFilesFinder that walks the
// files they keep.
package exclude

import "strings"

// globToRegex is Symfony's Glob::toRegex with its defaults (strict leading dot and wildcard slash), less
// the delimiters, caret and dollar Composer strips: PCRE source for one glob.
func globToRegex(glob string) string {
	firstByte, escaping := true, false
	inCurlies := 0
	var regex strings.Builder
	for i := 0; i < len(glob); i++ {
		car := string(glob[i])
		if firstByte && car != "." {
			regex.WriteString(`(?=[^\.])`)
		}
		firstByte = car == "/"
		if firstByte && i+2 < len(glob) && glob[i+1:i+3] == "**" && (i+3 == len(glob) || glob[i+3] == '/') {
			car = `[^/]++/`
			if i+3 == len(glob) {
				car += "?"
			}
			car = `/(?:(?=[^\.])` + car + `)*`
			i += 2
			if i+1 < len(glob) {
				i++
			}
		}
		switch {
		case car == "#" || car == "." || car == "(" || car == ")" || car == "|" || car == "+" || car == "^" || car == "$":
			regex.WriteString(`\` + car)
		case car == "*":
			regex.WriteString(escapedOr(escaping, `\*`, `[^/]*`))
		case car == "?":
			regex.WriteString(escapedOr(escaping, `\?`, `[^/]`))
		case car == "{":
			regex.WriteString(escapedOr(escaping, `\{`, "("))
			if !escaping {
				inCurlies++
			}
		case car == "}" && inCurlies > 0:
			regex.WriteString(escapedOr(escaping, "}", ")"))
			if !escaping {
				inCurlies--
			}
		case car == "," && inCurlies > 0:
			regex.WriteString(escapedOr(escaping, ",", "|"))
		case car == `\`:
			if escaping {
				regex.WriteString(`\\`)
				escaping = false
			} else {
				escaping = true
			}
			continue
		default:
			regex.WriteString(car)
		}
		escaping = false
	}
	return regex.String()
}

func escapedOr(escaping bool, escaped, plain string) string {
	if escaping {
		return escaped
	}
	return plain
}
