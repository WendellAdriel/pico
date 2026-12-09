package cli

import (
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

func inputList(value any) []string {
	switch list := value.(type) {
	case []string:
		return list
	case []any:
		var out []string
		for _, item := range list {
			out = append(out, phpjson.ToString(item))
		}
		return out
	}
	return nil
}

// envValue is $_SERVER[name] read with empty(): "" and "0" count as unset.
func envValue(env *Env, name string) string {
	v, _ := env.Getenv(name)
	if v == "0" {
		return ""
	}
	return v
}

// strtok is strtok(s, "\r\n") for one call: the first line that is not empty, or "".
func strtok(s string) string {
	for line := range strings.FieldsFuncSeq(s, func(r rune) bool { return r == '\r' || r == '\n' }) {
		return line
	}
	return ""
}

// isComplete is whether pkg is a CompletePackageInterface, which has a description, homepage and more.
func isComplete(pkg packages.Interface) bool {
	return pkg.Data().Kind != packages.KindPackage
}

// humanBytes is a size in the largest unit that keeps it at 1 or more.
func humanBytes(n uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	value, unit := float64(n), 0
	for value >= 1024 && unit < len(units)-1 {
		value /= 1024
		unit++
	}
	if unit == 0 {
		return fmt.Sprintf("%d B", n)
	}
	return fmt.Sprintf("%.1f %s", value, units[unit])
}
