package fsutil

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// NormalizePath is Filesystem::normalizePath: forward slashes, no trailing slash, and "." and ".." folded
// where they can be. A protocol or drive prefix is kept, with the drive letter in upper case.
func NormalizePath(path string) string {
	if isNormalPath(path) {
		return path
	}
	path = strings.ReplaceAll(path, `\`, "/")
	absolute := ""
	if strings.HasPrefix(path, "//") && len(path) > 2 {
		absolute = "//"
		path = path[2:]
	}
	prefix := ""
	if strings.Contains(path, ":") {
		prefix = pathPrefix(path)
		path = path[len(prefix):]
	}
	if strings.HasPrefix(path, "/") {
		absolute = "/"
		path = path[1:]
	}
	var parts []string
	up := false
	for chunk := range strings.SplitSeq(path, "/") {
		switch {
		case chunk == ".." && (absolute != "" || up):
			parts = parts[:max(len(parts)-1, 0)]
			up = len(parts) != 0 && parts[len(parts)-1] != ".."
		case chunk != "." && chunk != "":
			parts = append(parts, chunk)
			up = chunk != ".."
		}
	}
	return upperDrive(prefix) + absolute + strings.Join(parts, "/")
}

// pathPrefix matches "protocol:", "protocol://", "protocol://drive:" or "drive:" at the start of path.
func pathPrefix(path string) string {
	n := 0
	for n < len(path) && isAlnum(path[n]) {
		n++
	}
	if n >= 2 && n < len(path) && path[n] == ':' {
		n++
		if strings.HasPrefix(path[n:], "//") {
			n += 2
			if n+1 < len(path) && isLetter(path[n]) && path[n+1] == ':' {
				n += 2
			}
		}
		return path[:n]
	}
	if len(path) >= 2 && isLetter(path[0]) && path[1] == ':' {
		return path[:2]
	}
	return ""
}

// upperDrive turns "c:" or "proto://c:" into "C:" or "proto://C:".
func upperDrive(prefix string) string {
	n := len(prefix)
	if n < 2 || prefix[n-1] != ':' || !isLetter(prefix[n-2]) || (n > 2 && !strings.HasSuffix(prefix[:n-2], "://")) {
		return prefix
	}
	return prefix[:n-2] + strings.ToUpper(prefix[n-2:n-1]) + ":"
}

func isLetter(c byte) bool { return (c|0x20) >= 'a' && (c|0x20) <= 'z' }
func isAlnum(c byte) bool  { return isLetter(c) || (c >= '0' && c <= '9') }

// IsAbsolutePath is Filesystem::isAbsolutePath: a leading slash, a drive letter or a UNC path.
func IsAbsolutePath(path string) bool {
	return strings.HasPrefix(path, "/") || (len(path) > 1 && path[1] == ':') || strings.HasPrefix(path, `\\`)
}

// FindShortestPath is Filesystem::findShortestPath for two absolute paths: from's directory to to, as a
// relative path, unless only the root directory is shared and preferRelative is off.
func FindShortestPath(from, to string, directories, preferRelative bool) string {
	from, to = NormalizePath(from), NormalizePath(to)
	if directories {
		from = strings.TrimRight(from, "/") + "/dummy_file"
	}
	if Dirname(from) == Dirname(to) {
		return "./" + Basename(to)
	}
	common := commonPath(from, to, false)
	if !strings.HasPrefix(from, common) {
		return to
	}
	common = strings.TrimRight(common, "/") + "/"
	depth := strings.Count(from[min(len(common), len(from)):], "/")
	if !preferRelative && common == "/" && depth > 1 {
		return to
	}
	result := strings.Repeat("../", depth) + to[min(len(common), len(to)):]
	if result == "" {
		return "./"
	}
	return result
}

// FindShortestPathCode is Filesystem::findShortestPathCode: PHP code that, run in from, gives to.
func FindShortestPathCode(from, to string, directories, staticCode, preferRelative bool) string {
	from, to = NormalizePath(from), NormalizePath(to)
	if from == to {
		if directories {
			return "__DIR__"
		}
		return "__FILE__"
	}
	common := commonPath(from, to, true)
	if !strings.HasPrefix(from, common) || common == "." {
		return phpjson.VarExport(to, "")
	}
	common = strings.TrimRight(common, "/") + "/"
	if strings.HasPrefix(to, from+"/") {
		return "__DIR__ . " + phpjson.VarExport(to[len(from):], "")
	}
	depth := strings.Count(from[min(len(common), len(from)):], "/")
	if directories {
		depth++
	}
	if !preferRelative && common == "/" && depth > 1 {
		return phpjson.VarExport(to, "")
	}
	code := strings.Repeat("dirname(", depth) + "__DIR__" + strings.Repeat(")", depth)
	if staticCode {
		code = "__DIR__ . '" + strings.Repeat("/..", depth) + "'"
	}
	if rel := to[min(len(common), len(to)):]; rel != "" {
		code += "." + phpjson.VarExport("/"+rel, "")
	}
	return code
}

// commonPath walks to up until it is a directory prefix of from, stopping at the root or a drive.
func commonPath(from, to string, stopAtDot bool) string {
	common := to
	for !strings.HasPrefix(from+"/", common+"/") && common != "/" && !isDriveRoot(common) && (!stopAtDot || common != ".") {
		common = strings.ReplaceAll(Dirname(common), `\`, "/")
	}
	return common
}

func isDriveRoot(path string) bool {
	return (len(path) == 2 || (len(path) == 3 && path[2] == '/')) && isLetter(path[0]) && path[1] == ':'
}

// Dirname is PHP's dirname on Unix.
func Dirname(path string) string {
	trimmed := strings.TrimRight(path, "/")
	if trimmed == "" {
		if path == "" {
			return ""
		}
		return "/"
	}
	slash := strings.LastIndexByte(trimmed, '/')
	if slash < 0 {
		return "."
	}
	if parent := strings.TrimRight(trimmed[:slash], "/"); parent != "" {
		return parent
	}
	return "/"
}

// Basename is PHP's basename on Unix.
func Basename(path string) string {
	trimmed := strings.TrimRight(path, "/")
	return trimmed[strings.LastIndexByte(trimmed, '/')+1:]
}

// isNormalPath reports a path NormalizePath would return unchanged: forward slashes, no prefix, and no
// empty, "." or ".." segment. Most paths in a scan already are, and checking is cheaper than rebuilding.
func isNormalPath(path string) bool {
	if path == "" || strings.ContainsAny(path, `\:`) {
		return false
	}
	rest := strings.TrimPrefix(path, "/")
	if rest == "" {
		return path == "/"
	}
	for segment := range strings.SplitSeq(rest, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}
