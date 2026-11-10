package packages

import "github.com/WendellAdriel/pico/internal/phpjson"

// IsPackageAcceptable is StabilityFilter::isPackageAcceptable: a package flag decides for its name, and
// names without one fall back to the acceptable stabilities.
func IsPackageAcceptable(acceptable map[string]bool, flags *phpjson.Array, names []string, stability string) bool {
	for _, name := range names {
		if flag, ok := flags.GetString(name); ok && flag != nil {
			if int64(Stabilities[stability]) <= phpjson.ToInt(flag) {
				return true
			}
		} else if acceptable[stability] {
			return true
		}
	}
	return false
}
