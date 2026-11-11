package packages

import "fmt"

// Repository is the repository a package was added to, named as Composer's getRepoName does.
type Repository interface {
	Name() string
}

func setRepository(current *Repository, prettyName string, repo Repository) error {
	if *current != nil && *current != repo {
		return fmt.Errorf("Package %q cannot be added to repository %q as it is already in repository %q.", prettyName, repo.Name(), (*current).Name())
	}
	*current = repo
	return nil
}

// Repository is the repository the package was added to, or nil.
func (p *Package) Repository() Repository { return p.repository }

// SetRepository records the package's repository. A package belongs to one repository only.
func (p *Package) SetRepository(repo Repository) error {
	return setRepository(&p.repository, p.prettyName, repo)
}

// Repository is the repository the alias was added to, which can differ from the aliased package's.
func (a *Alias) Repository() Repository { return a.repository }

// SetRepository records the alias's repository. An alias belongs to one repository only.
func (a *Alias) SetRepository(repo Repository) error {
	return setRepository(&a.repository, a.PrettyName(), repo)
}
