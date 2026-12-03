package cli

import (
	"testing"

	"github.com/WendellAdriel/pico/internal/repository"
)

// A selection picks a listed number as PHP's is_numeric and (int) cast read it, and anything else is a
// name with an optional constraint: a huge or non-finite number must not index past the list.
func TestSelectPackageReadsNumbersLikePHP(t *testing.T) {
	matches := []repository.SearchResult{{Name: "acme/lib"}, {Name: "acme/log"}}
	tests := []struct{ answer, want string }{
		{"1", "acme/log"},
		{"1.9", "acme/log"},
		{"-0.5", "acme/lib"},
		{"1e0", "acme/log"},
		{"2", "2"},
		{"1e30", "1e30"},
		{"inf", "inf"},
		{"acme/x ^1.0", "acme/x ^1.0"},
	}
	for _, test := range tests {
		if got, err := selectPackage(test.answer, matches); err != nil || got != test.want {
			t.Errorf("selectPackage(%q) = %q, %v; want %q", test.answer, got, err, test.want)
		}
	}
}
