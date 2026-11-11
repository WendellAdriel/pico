package platform

import (
	"fmt"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Requirements is Installer::extractPlatformRequirements: the platform targets of links with their
// pretty constraints, as the lock file's "platform" and "platform-dev" store them.
func Requirements(links packages.Links) *phpjson.Array {
	requirements := phpjson.NewArray()
	for _, link := range links {
		if packages.IsPlatformPackage(link.Target) {
			requirements.SetString(link.Target, link.PrettyConstraint)
		}
	}
	return requirements
}

// LockRequirements is Locker::getPlatformRequirements: the lock's "platform" links, then with withDev
// its "platform-dev" links, a dev link replacing a non-dev one to the same target in place.
func LockRequirements(lockData *phpjson.Array, withDev bool) (packages.Links, error) {
	keys := []string{"platform"}
	if withDev {
		keys = append(keys, "platform-dev")
	}
	var requirements packages.Links
	for _, key := range keys {
		value, _ := lockData.GetString(key)
		if !phpjson.Truthy(value) {
			continue
		}
		section, ok := value.(*phpjson.Array)
		if !ok {
			// Composer fails with a TypeError here.
			return nil, fmt.Errorf("the lock file's %s should be an object, got %s", key, phpjson.DebugType(value))
		}
		links, err := packages.ParseLinks("__root__", "1.0.0", packages.Require, section)
		if err != nil {
			return nil, err
		}
		for _, link := range links {
			requirements = requirements.Set(link)
		}
	}
	return requirements, nil
}
