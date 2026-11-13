package phpsort

// Strnatcmp is PHP's strnatcmp: runs of digits compare by value, leading zeros and whitespace are
// skipped, and a run starting with 0 compares digit by digit as a fraction would.
func Strnatcmp(a, b string) int { return natcmp(a, b, false) }

// Strnatcasecmp is PHP's strnatcasecmp: Strnatcmp with ASCII letters compared as upper case.
func Strnatcasecmp(a, b string) int { return natcmp(a, b, true) }

func natcmp(a, b string, fold bool) int {
	if a == "" || b == "" {
		return compareInts(len(a), len(b))
	}
	ap, bp := 0, 0
	leading := true
	for {
		ca, cb := at(a, ap), at(b, bp)
		for leading && ca == '0' && ap+1 < len(a) && isDigit(a[ap+1]) {
			ap++
			ca = a[ap]
		}
		for leading && cb == '0' && bp+1 < len(b) && isDigit(b[bp+1]) {
			bp++
			cb = b[bp]
		}
		leading = false
		for isSpace(ca) {
			ap++
			ca = at(a, ap)
		}
		for isSpace(cb) {
			bp++
			cb = at(b, bp)
		}
		if isDigit(ca) && isDigit(cb) {
			var result int
			if ca == '0' || cb == '0' {
				result = compareLeft(a, &ap, b, &bp)
			} else {
				result = compareRight(a, &ap, b, &bp)
			}
			switch {
			case result != 0:
				return result
			case ap == len(a) && bp == len(b):
				return 0
			case ap == len(a):
				return -1
			case bp == len(b):
				return 1
			}
			ca, cb = a[ap], b[bp]
		}
		if fold {
			ca, cb = upper(ca), upper(cb)
		}
		if ca != cb {
			return compareInts(int(ca), int(cb))
		}
		ap++
		bp++
		switch {
		case ap >= len(a) && bp >= len(b):
			return 0
		case ap >= len(a):
			return -1
		case bp >= len(b):
			return 1
		}
	}
}

// compareRight compares two right-aligned numbers: the longer run wins, then the first differing digit.
func compareRight(a string, ap *int, b string, bp *int) int {
	bias := 0
	for ; ; *ap, *bp = *ap+1, *bp+1 {
		aDone, bDone := !isDigit(at(a, *ap)), !isDigit(at(b, *bp))
		switch {
		case aDone && bDone:
			return bias
		case aDone:
			return -1
		case bDone:
			return 1
		case bias == 0:
			bias = compareInts(int(a[*ap]), int(b[*bp]))
		}
	}
}

// compareLeft compares two left-aligned numbers: the first differing digit wins.
func compareLeft(a string, ap *int, b string, bp *int) int {
	for ; ; *ap, *bp = *ap+1, *bp+1 {
		aDone, bDone := !isDigit(at(a, *ap)), !isDigit(at(b, *bp))
		switch {
		case aDone && bDone:
			return 0
		case aDone:
			return -1
		case bDone:
			return 1
		case a[*ap] != b[*bp]:
			return compareInts(int(a[*ap]), int(b[*bp]))
		}
	}
}

// at is the byte at i, or the NUL that ends a C string.
func at(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return 0
}

func upper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 'a' + 'A'
	}
	return c
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }
func isSpace(c byte) bool { return c == ' ' || (c >= '\t' && c <= '\r') }

func compareInts(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}
