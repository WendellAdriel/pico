package repository

import (
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// InvalidError is InvalidRepositoryException: a repository whose configuration cannot be used.
type InvalidError struct{ Message string }

func (e *InvalidError) Error() string { return e.Message }

// Package is PackageRepository: packages defined inline in a "package" repository entry.
//
// Its security-advisories and filter keys come with Phase 11.
type Package struct {
	Array
	definitions []any
}

// NewPackage reads a "package" repository entry: one package definition or a list of them.
func NewPackage(repoConfig *phpjson.Array) *Package {
	r := &Package{}
	definitions, _ := get(repoConfig, "package").(*phpjson.Array)
	switch {
	case definitions == nil:
		r.definitions = []any{get(repoConfig, "package")}
	case definitions.Len() > 0 && definitions.Keys()[0].IsInt():
		r.definitions = definitions.Values()
	default:
		r.definitions = []any{definitions}
	}
	r.owner, r.load = r, r.initialize
	return r
}

// Name is "package repo (defining N packages)".
func (r *Package) Name() string {
	return "package " + strings.TrimPrefix(r.Array.Name(), "array ")
}

func (r *Package) initialize() error {
	loader := packages.ValidatingLoader{Loader: packages.Loader{LoadOptions: true}}
	for _, definition := range r.definitions {
		config, ok := definition.(*phpjson.Array)
		if !ok {
			return &InvalidError{Message: `A repository of type "package" contains an invalid package definition: ` + phpjson.DebugType(definition) + " given\n\nInvalid package definition:\n" + phpjson.MustEncode(definition, 0)}
		}
		pkg, _, err := loader.Load(config, packages.KindComplete)
		if err != nil {
			return &InvalidError{Message: `A repository of type "package" contains an invalid package definition: ` + err.Error() + "\n\nInvalid package definition:\n" + phpjson.MustEncode(config, 0)}
		}
		if err := r.AddPackage(pkg); err != nil {
			return err
		}
	}
	return nil
}

// ErrPearRemoved is the error for a "pear" repository, which Composer 2 removed.
var ErrPearRemoved = &ArgumentError{"The PEAR repository has been removed from Composer 2.x"}
