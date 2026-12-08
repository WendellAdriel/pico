package packages

import (
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

var (
	hgBranchLine   = lazyregexp.New(`^([^\t\n\v\f\r ]+)[\t\n\v\f\r ]+\d+:([a-f0-9]+)`)
	hgBookmarkLine = lazyregexp.New(`^(?:[\t\n\v\f\r *]*)([^\t\n\v\f\r ]+)[\t\n\v\f\r ]+\d+:(.*)$`)
)

// HgBranches is HgDriver::getBranches from the output of hg branches and hg bookmarks: names to
// changeset hashes, bookmarks first with branches overriding them. As in PHP's array_merge, numeric
// names become list positions.
func HgBranches(branchesOutput, bookmarksOutput string) *phpjson.Array {
	parse := func(output string, line *lazyregexp.Regexp) *phpjson.Array {
		refs := phpjson.NewArray()
		for _, entry := range gitutil.SplitLines(output) {
			if m := line.FindStringSubmatch(entry); m != nil && m[1][0] != '-' {
				refs.Set(phpjson.StrKey(m[1]), m[2])
			}
		}
		return refs
	}
	return phpjson.Merge(parse(bookmarksOutput, hgBookmarkLine), parse(branchesOutput, hgBranchLine))
}
