package packages

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

func TestIsPackageAcceptable(t *testing.T) {
	flags := phpjson.NewArray()
	flags.SetString("a/flagged", int64(Stabilities["beta"]))
	stableOnly := map[string]bool{"stable": true}
	tests := []struct {
		names     []string
		stability string
		want      bool
	}{
		{[]string{"x/y"}, "stable", true},
		{[]string{"x/y"}, "dev", false},
		{[]string{"a/flagged"}, "beta", true},
		{[]string{"a/flagged"}, "RC", true},
		{[]string{"a/flagged"}, "alpha", false},
		// A flag below the stability does not fall back to the global list.
		{[]string{"a/flagged"}, "dev", false},
		{[]string{"a/flagged", "x/y"}, "stable", true},
		{[]string{"a/flagged", "x/y"}, "alpha", false},
		{nil, "stable", false},
	}
	for _, tt := range tests {
		if got := IsPackageAcceptable(stableOnly, flags, tt.names, tt.stability); got != tt.want {
			t.Errorf("IsPackageAcceptable(%v, %s) = %v, want %v", tt.names, tt.stability, got, tt.want)
		}
	}
}
