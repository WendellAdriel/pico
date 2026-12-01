package cli

import (
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
)

// runBrowse is HomeCommand::execute: it opens, or with --show prints, each package's repository URL or
// homepage. Without packages it opens the root package's.
func runBrowse(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) {
		named, _ := in.Argument("packages").([]string)
		view = startReport(c, "browse", strings.Join(named, " "))
	}
	notify := func(n ui.Notice) {
		if view != nil {
			view.card(n.Card)
			return
		}
		io.Notify(ui.Normal, n)
	}
	p, loadErr := c.loadProject("browse", false, nil)
	if loadErr != nil && !projectOptional(c, loadErr) {
		return loadErr
	}
	repos, err := browseRepositories(c, p)
	if err != nil {
		return err
	}
	names, _ := in.Argument("packages").([]string)
	if len(names) == 0 {
		io.Notify(ui.Normal, ui.Note("No package specified, opening homepage for the root package", "Opening the project's homepage", "No package was named."))
		if p == nil {
			return loadErr
		}
		names = []string{p.Root.Name()}
	}

	homepage, showOnly := in.OptionBool("homepage"), in.OptionBool("show")
	failed := false
	var rows []reportRow
	for _, name := range names {
		handled, exists := false, false
	search:
		for _, repo := range repos {
			found, err := repo.FindPackages(name, nil)
			if err != nil {
				return err
			}
			for _, pkg := range found {
				exists = true
				if !isComplete(pkg) {
					continue
				}
				if link, ok := browseURL(pkg, homepage); ok {
					switch {
					case view != nil:
						rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(name) + "</pico-name>", "<href=" + ui.Escape(link) + "><pico-accent>" + ui.Escape(link) + "</pico-accent></>"}, wrap: true})
					case showOnly:
						io.Write("<info>" + link + "</info>")
					}
					if !showOnly {
						openBrowser(c, link)
					}
					handled = true
					break search
				}
			}
		}
		if !exists {
			failed = true
			notify(ui.Warning("<warning>Package "+name+" not found</warning>", ui.Escape(name+" was not found"), "It isn't installed or in the project's repositories."))
		}
		if !handled {
			failed = true
			what, title, body := "Invalid or missing repository URL", "No valid repository URL for ", "Its metadata has no valid source URL or homepage."
			if homepage {
				what, title, body = "Invalid or missing homepage", "No valid homepage for ", "Its metadata has no valid homepage."
			}
			notify(ui.Warning("<warning>"+what+" for "+name+"</warning>", title+ui.Escape(name), body))
		}
	}
	if view != nil {
		if len(rows) > 0 {
			title := "Opened"
			if showOnly {
				title = "Repositories"
				if homepage {
					title = "Homepages"
				}
			}
			view.section(title, rows)
		}
		view.flush()
	}
	if failed {
		return &ExitError{Code: 1}
	}
	return nil
}

// browseRepositories are the root, installed and project repositories, or the global ones outside a
// project.
func browseRepositories(c *Context, p *project.Project) ([]repository.Repository, error) {
	if p != nil {
		root, err := repository.NewRootPackage(packages.Clone(p.Root))
		if err != nil {
			return nil, err
		}
		return append([]repository.Repository{root, p.Local}, p.Repos.Repositories()...), nil
	}
	_, named, err := defaultRepos(c, "browse")
	if err != nil {
		return nil, err
	}
	repos := make([]repository.Repository, len(named))
	for i, repo := range named {
		repos[i] = repo.Repo
	}
	return repos, nil
}

// browseURL is the URL handlePackage opens: support.source or the source URL, the homepage when neither
// is set or homepage is asked for. ok is false when that is not a valid URL.
func browseURL(pkg packages.Interface, homepage bool) (string, bool) {
	data := pkg.Data()
	var link any
	if data.Support != nil {
		link, _ = data.Support.GetString("source")
	}
	if link == nil && data.SourceURL != nil {
		link = *data.SourceURL
	}
	if !phpjson.Truthy(link) || homepage {
		link = nil
		if data.Homepage != nil {
			link = *data.Homepage
		}
	}
	text := phpjson.ToString(link)
	if !phpjson.Truthy(link) || !validURL(text) {
		return "", false
	}
	return text, true
}

// validURL approximates filter_var's FILTER_VALIDATE_URL: printable ASCII, a scheme, and a host unless
// the scheme is mailto, news or file.
func validURL(text string) bool {
	if strings.ContainsFunc(text, func(r rune) bool { return r <= ' ' || r >= 0x7F }) {
		return false
	}
	u, err := url.Parse(text)
	if err != nil || u.Scheme == "" {
		return false
	}
	return u.Host != "" || slices.Contains([]string{"mailto", "news", "file"}, strings.ToLower(u.Scheme))
}

// openBrowser is HomeCommand::openBrowser: xdg-open, then open, or the explorer on Windows.
func openBrowser(c *Context, link string) {
	run := func(name string, args ...string) {
		cmd := exec.CommandContext(c.Ctx, name, args...) // #nosec G204 -- the system's URL opener, as Composer runs it.
		cmd.Env = environOf(c.Env)
		_ = cmd.Run()
	}
	if runtime.GOOS == "windows" {
		// The title and the URL must reach cmd.exe quoted, so the command line is built whole.
		cmd := editorCommand(c.Ctx, `start "web" explorer "`+strings.ReplaceAll(link, `"`, `""`)+`"`)
		cmd.Env = environOf(c.Env)
		_ = cmd.Run()
		return
	}
	for _, opener := range []string{"xdg-open", "open"} {
		if _, err := exec.LookPath(opener); err == nil {
			run(opener, link)
			return
		}
	}
	c.IO.Notify(ui.Normal, ui.Warning("No suitable browser opening command found, open yourself: "+link, "No browser opener found", "Open "+ui.Escape(link)+" yourself."))
}

// defaultRepos is RepositoryFactory::defaultReposWithDefaultManager: the configuration outside a project and
// the repositories it lists, Packagist unless disabled.
func defaultRepos(c *Context, command string) (*composerconfig.Config, []repository.Named, error) {
	config, err := c.createConfig(getwd(c.Env))
	if err != nil {
		return nil, nil, err
	}
	http, err := project.NewHTTP(config, c.IO, c.Env.Getenv, command)
	if err != nil {
		return nil, nil, err
	}
	named, err := repository.DefaultRepos(repository.NewManager(c.Ctx, transport.TerminalIO{IO: c.IO}, config, http, environOf(c.Env)))
	return config, named, err
}
