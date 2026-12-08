package repository

import (
	"context"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/vcs"
	"github.com/WendellAdriel/pico/internal/version"
)

// Constructor builds a repository of one type from its configuration.
type Constructor func(m *Manager, config *phpjson.Array) (Repository, error)

// Manager is RepositoryManager: the configured repositories in priority order, and the local one.
type Manager struct {
	ctx     context.Context
	io      transport.IO
	config  *composerconfig.Config
	dl      Downloader
	environ []string

	repos   []Repository
	local   Repository
	types   map[string]Constructor
	headers []*Composer
	scanned bool
	// FileEvents dispatches the metadata download events of the composer repositories, once plugins load.
	FileEvents FileEvents
}

// NewManager returns a manager with Composer's repository types registered. Path and artifact
// repositories expand variables and run git in environ.
func NewManager(ctx context.Context, io transport.IO, config *composerconfig.Config, dl Downloader, environ []string) *Manager {
	m := &Manager{ctx: ctx, io: io, config: config, dl: dl, environ: environ, types: map[string]Constructor{}}
	m.SetType("composer", func(m *Manager, c *phpjson.Array) (Repository, error) {
		repo, err := NewComposer(m.ctx, c, m.io, m.config, m.dl)
		if repo != nil {
			repo.events = func() FileEvents { return m.FileEvents }
		}
		return repo, err
	})
	m.SetType("package", func(_ *Manager, c *phpjson.Array) (Repository, error) { return NewPackage(c), nil })
	m.SetType("pear", func(*Manager, *phpjson.Array) (Repository, error) { return nil, ErrPearRemoved })
	m.SetType("artifact", func(m *Manager, c *phpjson.Array) (Repository, error) { return NewArtifact(c, m.io, m.environ) })
	m.SetType("path", func(m *Manager, c *phpjson.Array) (Repository, error) { return NewPath(m.ctx, c, m.io, m.environ) })
	for _, name := range []string{"vcs", "git", "bitbucket", "git-bitbucket", "github", "gitlab", "svn", "fossil", "perforce", "hg"} {
		m.SetType(name, func(m *Manager, c *phpjson.Array) (Repository, error) { return NewVCS(m.ctx, c, m.VCSEnv(), nil) })
	}
	return m
}

// SetType registers the constructor for a repository type.
func (m *Manager) SetType(name string, constructor Constructor) { m.types[name] = constructor }

// FindPackage returns the first repository's match.
func (m *Manager) FindPackage(name string, constraint version.Constraint) (packages.Interface, error) {
	for _, repo := range m.repos {
		if pkg, err := repo.FindPackage(name, constraint); err != nil || pkg != nil {
			return pkg, err
		}
	}
	return nil, nil
}

// FindPackages concatenates every repository's matches.
func (m *Manager) FindPackages(name string, constraint version.Constraint) ([]packages.Interface, error) {
	return NewComposite(m.repos...).FindPackages(name, constraint)
}

// AddRepository appends a repository, after the existing ones in priority.
func (m *Manager) AddRepository(repo Repository) {
	m.repos = append(m.repos, repo)
	m.scanned = false
}

// PrependRepository puts a repository first in priority.
func (m *Manager) PrependRepository(repo Repository) {
	m.repos = append([]Repository{repo}, m.repos...)
	m.scanned = false
}

// Repositories lists the repositories in priority order.
func (m *Manager) Repositories() []Repository { return m.repos }

// SetLocalRepository sets the installed repository.
func (m *Manager) SetLocalRepository(repo Repository) { m.local = repo }

// LocalRepository is the installed repository.
func (m *Manager) LocalRepository() Repository { return m.local }

// CreateRepository builds a repository of a registered type. The only, exclude and canonical options
// wrap it in a Filter.
func (m *Manager) CreateRepository(typ string, config *phpjson.Array, name string) (Repository, error) {
	constructor, ok := m.types[typ]
	if !ok {
		return nil, &ArgumentError{"Repository type is not registered: " + typ}
	}
	if packagist, set := config.GetString("packagist"); set && packagist == false {
		ui.Report(m.io, ui.Normal, ui.Warning(`<warning>Repository "`+name+`" (`+phpjson.MustEncode(config, 0)+
			`) has a packagist key which should be in its own repository definition</warning>`,
			ui.Escape("Repository "+name+" has a packagist key"), "Move the packagist setting to its own repository entry."))
	}
	var filterConfig *phpjson.Array
	if config.Isset("only") || config.Isset("exclude") || config.Isset("canonical") {
		filterConfig = config
		config = config.Clone()
		config.DeleteString("only")
		config.DeleteString("exclude")
		config.DeleteString("canonical")
	}
	repo, err := constructor(m, config)
	if err != nil || filterConfig == nil {
		return repo, err
	}
	return NewFilter(repo, filterConfig)
}

// RestoreHTTPHeaders puts back the configured http headers of the composer repository a package's
// dist comes from, which the installed repository leaves out.
func (m *Manager) RestoreHTTPHeaders(pkg packages.Interface) {
	p, ok := pkg.(*packages.Package)
	if !ok || phpjson.Path(p.TransportOptions, "http", "header") != nil {
		return
	}
	headers := m.findHTTPHeaders(pkg)
	if headers == nil {
		return
	}
	options := p.TransportOptions
	if options == nil {
		options = phpjson.NewArray()
	} else {
		options = options.DeepClone()
	}
	http, _ := options.Value("http").(*phpjson.Array)
	if http == nil {
		http = phpjson.NewArray()
	}
	http.SetString("header", headers)
	options.SetString("http", http)
	p.TransportOptions = options
}

// RemoveRestorableHTTPHeaders drops the http headers RestoreHTTPHeaders would put back from a
// package's dumped data.
func (m *Manager) RemoveRestorableHTTPHeaders(pkg packages.Interface, data *phpjson.Array) *phpjson.Array {
	header := phpjson.Path(data, "transport-options", "http", "header")
	if header == nil || !phpjson.Equal(header, m.findHTTPHeaders(pkg)) {
		return data
	}
	data = data.DeepClone()
	options, _ := data.Value("transport-options").(*phpjson.Array)
	http, _ := options.Value("http").(*phpjson.Array)
	http.DeleteString("header")
	if http.Len() == 0 {
		options.DeleteString("http")
	}
	if options.Len() == 0 {
		data.DeleteString("transport-options")
	}
	return data
}

func (m *Manager) findHTTPHeaders(pkg packages.Interface) any {
	if !m.scanned {
		m.scanned = true
		m.headers = nil
		hasHeaders := false
		for _, repo := range m.repos {
			if filter, ok := repo.(*Filter); ok {
				repo = filter.Repository()
			}
			if composer, ok := repo.(*Composer); ok {
				m.headers = append(m.headers, composer)
				hasHeaders = hasHeaders || phpjson.Path(composer.Config(), "options", "http", "header") != nil
			}
		}
		if !hasHeaders {
			m.headers = nil
		}
	}
	var match *Composer
	for _, repo := range m.headers {
		if (match == nil || len(repo.BaseURL()) > len(match.BaseURL())) && repo.IsOwnDistURL(pkg) {
			match = repo
		}
	}
	if match == nil {
		return nil
	}
	return phpjson.Path(match.Config(), "options", "http", "header")
}

// VCSEnv is what VCS drivers work with: the manager's IO, config, downloader and environment.
func (m *Manager) VCSEnv() *vcs.Env {
	dl, _ := m.dl.(*transport.Downloader)
	return &vcs.Env{IO: m.io, Config: m.config, Downloader: dl, Environ: m.environ}
}
