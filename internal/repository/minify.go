package repository

import "github.com/WendellAdriel/pico/internal/phpjson"

// expandMetadata is MetadataMinifier::expand: each version in "composer/2.0" minified metadata lists
// only what changed from the version before, with "__unset" removing a key.
func expandMetadata(versions *phpjson.Array) []*phpjson.Array {
	var expanded []*phpjson.Array
	_ = eachExpanded(versions, func(v *phpjson.Array) error {
		expanded = append(expanded, v.ShallowClone())
		return nil
	})
	return expanded
}

// eachExpanded calls visit with each expanded version of minified metadata. The version passed is
// rewritten for the next one, so visit copies the versions it keeps; most are filtered out unread.
func eachExpanded(versions *phpjson.Array, visit func(*phpjson.Array) error) error {
	current := phpjson.NewArray()
	for _, value := range versions.Values() {
		data, _ := value.(*phpjson.Array)
		if current.Len() == 0 {
			current = phpjson.NewArray()
			if data != nil {
				current = data.ShallowClone()
			}
		} else if data != nil {
			for _, key := range data.Keys() {
				v, _ := data.Get(key)
				if v == "__unset" {
					current.Delete(key)
				} else {
					current.Set(key, v)
				}
			}
		}
		if err := visit(current); err != nil {
			return err
		}
	}
	return nil
}
