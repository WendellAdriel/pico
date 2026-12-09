package cli

import (
	"fmt"
	"strconv"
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

// diskSize is a byte count in decimal units, as disk tools show it. Every size Pico draws uses it.
func diskSize(n int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value, unit := float64(n), 0
	for value >= 1000 && unit < len(units)-1 {
		value /= 1000
		unit++
	}
	switch {
	case unit == 0:
		return strconv.FormatInt(n, 10) + " B"
	case value >= 100:
		return fmt.Sprintf("%.0f %s", value, units[unit])
	case value >= 10:
		return fmt.Sprintf("%.1f %s", value, units[unit])
	}
	return fmt.Sprintf("%.2f %s", value, units[unit])
}
