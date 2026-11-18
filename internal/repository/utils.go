package repository

import (
	"slices"

	"github.com/WendellAdriel/pico/internal/packages"
)

// FilterRequiredPackages is RepositoryUtils::filterRequiredPackages: the packages requirer needs, directly
// or through other packages, in the order of pkgs. Only requirer's own require-dev counts, and only with
// includeRequireDev.
func FilterRequiredPackages(pkgs []packages.Interface, requirer packages.Interface, includeRequireDev bool) []packages.Interface {
	byName := map[string][]int{}
	for i, pkg := range pkgs {
		for _, name := range pkg.Names(true) {
			byName[name] = append(byName[name], i)
		}
	}
	var bucket []packages.Interface
	seen := map[packages.Interface]bool{}
	var collect func(requirer packages.Interface, includeRequireDev bool)
	collect = func(requirer packages.Interface, includeRequireDev bool) {
		links := requirer.Links(packages.Require)
		if includeRequireDev {
			links = append(slices.Clone(links), requirer.Links(packages.DevRequire)...)
		}
		var matches []int
		for _, link := range links {
			for _, i := range byName[link.Target] {
				if !slices.Contains(matches, i) {
					matches = append(matches, i)
				}
			}
		}
		slices.Sort(matches)
		for _, i := range matches {
			if candidate := pkgs[i]; !seen[candidate] {
				seen[candidate] = true
				bucket = append(bucket, candidate)
				collect(candidate, false)
			}
		}
	}
	collect(requirer, includeRequireDev)
	return bucket
}
