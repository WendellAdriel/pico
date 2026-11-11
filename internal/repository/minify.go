package repository

import "github.com/WendellAdriel/pico/internal/phpjson"

// expandMetadata is MetadataMinifier::expand: each version in "composer/2.0" minified metadata lists
// only what changed from the version before, with "__unset" removing a key.
func expandMetadata(versions *phpjson.Array) []*phpjson.Array {
	var expanded []*phpjson.Array
	var current *phpjson.Array
	for _, value := range versions.Values() {
		data, _ := value.(*phpjson.Array)
		if current == nil || current.Len() == 0 {
			current = data
			if current == nil {
				current = phpjson.NewArray()
			}
			expanded = append(expanded, current)
			continue
		}
		next := current.Clone()
		if data != nil {
			for _, key := range data.Keys() {
				v, _ := data.Get(key)
				if v == "__unset" {
					next.Delete(key)
				} else {
					next.Set(key, v)
				}
			}
		}
		current = next
		expanded = append(expanded, current)
	}
	return expanded
}
