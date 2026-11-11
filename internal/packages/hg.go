package packages

import (
	"regexp"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

var (
	hgBranchLine   = regexp.MustCompile(`^([^\t\n\v\f\r ]+)[\t\n\v\f\r ]+\d+:([a-f0-9]+)`)
	hgBookmarkLine = regexp.MustCompile(`^(?:[\t\n\v\f\r *]*)([^\t\n\v\f\r ]+)[\t\n\v\f\r ]+\d+:(.*)$`)
)

// HgBranches is HgDriver::getBranches from the output of hg branches and hg bookmarks: names to
// changeset hashes, bookmarks first with branches overriding them. As in PHP's array_merge, numeric
// names become list positions.
func HgBranches(branchesOutput, bookmarksOutput string) *phpjson.Array {
	parse := func(output string, line *regexp.Regexp) *phpjson.Array {
		refs := phpjson.NewArray()
		for _, entry := range splitLines(output) {
			if m := line.FindStringSubmatch(entry); m != nil && m[1][0] != '-' {
				refs.Set(phpjson.StrKey(m[1]), m[2])
			}
		}
		return refs
	}
	return phpjson.Merge(parse(bookmarksOutput, hgBookmarkLine), parse(branchesOutput, hgBranchLine))
}
