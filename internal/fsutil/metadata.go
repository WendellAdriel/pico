package fsutil

import "github.com/WendellAdriel/pico/internal/lazyregexp"

// metadataName is Platform::METADATA_NAME_REGEX: OS files that do not count as package content. As in PCRE,
// $ also matches before a final newline, and the case-insensitive names fold ASCII letters only.
var metadataName = lazyregexp.New(`^(?:\._[^\n]*|\.DS_Store|__MACOSX|\.AppleDouble|\.fseventsd|\.Spotlight-V100|\.Trashes|` +
	`[tT][hH][uU][mM][bB][sS]\.[dD][bB]|[dD][eE][sS][kK][tT][oO][pP]\.[iI][nN][iI])\n?$`)

// IsMetadataName reports whether a file or folder name is OS metadata, such as __MACOSX or .DS_Store.
func IsMetadataName(name string) bool { return metadataName.MatchString(name) }
