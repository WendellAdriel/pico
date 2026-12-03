package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

var (
	autoloadFolder = regexp.MustCompile(`^[^/][A-Za-z0-9\-_/]+/$`)
	vendorIgnored  = regexp.MustCompile(`^/?vendor(/\*?)?$`)
	lockAttributes = regexp.MustCompile(`^/?composer\.lock(\s.*)$`)
)

// askInit is InitCommand::interact: it asks for each option of a new project, with the options given as
// defaults, and sets the answers as the options. A color terminal gets Pico's questions under init's header.
func askInit(c *Context, cwd string, shown string) error {
	in, io, ctx := c.Input, c.IO, c.Ctx
	live := io.PicksLive()
	if live {
		io.WriteHeader(ui.Header("pico", "init", strings.TrimPrefix(shown, "./")))
	} else {
		io.WriteError("")
		io.WriteError("<bg=blue;fg=white>                                            </>\n<bg=blue;fg=white>  Welcome to the Composer config generator  </>\n<bg=blue;fg=white>                                            </>")
		io.WriteError("")
		io.WriteError("")
		io.WriteError("This command will guide you through creating your composer.json config.")
		io.WriteError("")
	}

	git := gitConfig(c, cwd)
	name, given := in.Option("name").(string)
	if !given {
		name = defaultPackageName(c.Env, cwd, git)
	}
	name, err := io.AskValid(ctx, ui.Question{Composer: "Package name (<vendor>/<name>) [<comment>" + name + "</comment>]: ", Title: "Package name"}, name, 0,
		func(value string) (string, error) {
			if !packageName.MatchString(value) {
				return "", errors.New("The package name " + value + " is invalid, it should be lowercase and have a vendor name, a forward slash, and a package name, matching: [a-z0-9_.-]+/[a-z0-9_.-]+")
			}
			return value, nil
		})
	if err != nil {
		return err
	}
	in.options["name"] = name

	description, _ := in.Option("description").(string)
	if description, err = io.Ask(ctx, ui.Question{Composer: "Description [<comment>" + description + "</comment>]: ", Title: "Description"}, description); err != nil {
		return err
	}
	setOptionalString(in, "description", description)

	author, hasAuthor := in.Option("author").(string)
	if !hasAuthor {
		author, hasAuthor = defaultAuthor(c.Env, git)
	}
	shownAuthor := ""
	if hasAuthor {
		shownAuthor = "<comment>" + author + "</comment>, "
	}
	skipped := false
	author, err = io.AskValid(ctx, ui.Question{Composer: "Author [" + shownAuthor + "n to skip]: ", Title: "Author", Body: "Name <email>, or n to skip."}, author, 0,
		func(value string) (string, error) {
			if skipped = value == "n" || value == "no"; skipped {
				return "", nil
			}
			name, email, err := parseAuthor(value)
			if err != nil || email == "" {
				return name, err
			}
			return name + " <" + email + ">", nil
		})
	if err != nil {
		return err
	}
	if skipped {
		in.options["author"] = nil
	} else {
		in.options["author"] = author
	}

	stability, _ := in.Option("stability").(string)
	stability, err = io.AskValid(ctx, ui.Question{Composer: "Minimum Stability [<comment>" + stability + "</comment>]: ", Title: "Minimum stability", Empty: "stable",
		Body: "Empty or one of stable, RC, beta, alpha, dev."}, stability, 0,
		func(value string) (string, error) {
			if _, ok := packages.Stabilities[value]; value != "" && !ok {
				return "", errors.New(`Invalid minimum stability "` + value + `". Must be empty or one of: stable, RC, beta, alpha, dev`)
			}
			return value, nil
		})
	if err != nil {
		return err
	}
	setOptionalString(in, "stability", stability)

	packageType, _ := in.Option("type").(string)
	if packageType, err = io.Ask(ctx, ui.Question{Composer: "Package Type (e.g. library, project, metapackage, composer-plugin) [<comment>" + packageType + "</comment>]: ",
		Title: "Package type", Body: "Such as library, project, metapackage or composer-plugin."}, packageType); err != nil {
		return err
	}
	setOptionalString(in, "type", packageType)

	license, hasLicense := in.Option("license").(string)
	if !hasLicense {
		license = envValue(c.Env, "COMPOSER_DEFAULT_LICENSE")
	}
	if license, err = io.Ask(ctx, ui.Question{Composer: "License [<comment>" + license + "</comment>]: ", Title: "License", Body: "An SPDX identifier, such as MIT, or proprietary."}, license); err != nil {
		return err
	}
	if license != "" && license != "proprietary" && !packages.ValidSPDXLicense(license) {
		return ui.Failure("Invalid license provided: "+license+`. Only SPDX license identifiers (https://spdx.org/licenses/) or "proprietary" are accepted.`,
			ui.Escape(license+" is not a license Pico knows"), "Use an SPDX identifier from https://spdx.org/licenses/, or proprietary.").Err()
	}
	setOptionalString(in, "license", license)

	if !live {
		io.WriteError("")
		io.WriteError("Define your dependencies.")
		io.WriteError("")
	}
	preferredStability := stability
	if preferredStability == "" {
		preferredStability = "stable"
	}
	discovery, err := newInitDiscovery(c, cwd, stability)
	if err != nil {
		return err
	}
	for _, section := range []struct{ key, composer, title, body, no string }{
		{"require", "Would you like to define your dependencies (require) interactively [<comment>yes</comment>]? ", "Add dependencies now?",
			"Search for packages to require. You can add more later with pico require.", "start with no dependencies"},
		{"require-dev", "Would you like to define your dev dependencies (require-dev) interactively [<comment>yes</comment>]? ", "Add dev dependencies now?",
			"Search for packages only development needs, such as test tools.", "no dev dependencies"},
	} {
		given, _ := in.Option(section.key).([]string)
		var requirements []string
		if len(given) > 0 {
			if requirements, err = discovery.determineRequirements(given, preferredStability, true, false); err != nil {
				return err
			}
		} else {
			ask, err := io.Confirm(ctx, ui.Question{Composer: section.composer, Title: section.title, Body: section.body,
				Choices: []ui.Choice{{Key: "y", Label: "Yes", Note: "search and pick packages"}, {Key: "n", Label: "No", Note: section.no}}}, true)
			if err != nil {
				return err
			}
			if ask {
				if requirements, err = discovery.askRequirements(nil, preferredStability); err != nil {
					return err
				}
			}
		}
		in.options[section.key] = requirements
	}

	autoload, _ := in.Option("autoload").(string)
	if autoload == "" {
		autoload = "src/"
	}
	namespace := namespaceFromPackageName(name)
	skipped = false
	autoload, err = io.AskValid(ctx, ui.Question{
		Composer: `Add PSR-4 autoload mapping? Maps namespace "` + namespace + `" to the entered relative path. [<comment>` + autoload + `</comment>, n to skip]: `,
		Title:    "Autoload folder", Body: ui.Escape("Classes in it use the " + namespace + " namespace. n skips autoloading."),
	}, autoload, 0, func(value string) (string, error) {
		if skipped = value == "n" || value == "no"; skipped {
			return "", nil
		}
		if !autoloadFolder.MatchString(value) {
			return "", fmt.Errorf(`The src folder name "%s" is invalid. Please add a relative path with tailing forward slash. [A-Za-z0-9_-/]+/`, value)
		}
		return value, nil
	})
	if err != nil {
		return err
	}
	if skipped {
		in.options["autoload"] = nil
	} else {
		in.options["autoload"] = autoload
	}
	return nil
}

// setOptionalString sets an option init asked for, with an empty answer as no value.
func setOptionalString(in *Input, name, value string) {
	if value == "" {
		in.options[name] = nil
		return
	}
	in.options[name] = value
}

// newInitDiscovery finds packages in the repositories --repository names, Packagist unless one of them
// disables it, or else the default ones, as InitCommand::interact and getRepos set them up.
func newInitDiscovery(c *Context, cwd, stability string) (*packageDiscovery, error) {
	facts, err := project.StartPlatformProbe(c.Ctx, environOf(c.Env), c.Env.Getenv)()
	if err != nil {
		return nil, err
	}
	real, err := platform.New(facts, nil)
	if err != nil {
		return nil, err
	}
	platformRepo, err := repository.NewPlatform(real)
	if err != nil {
		return nil, err
	}
	config, err := c.createConfig(cwd)
	if err != nil {
		return nil, err
	}
	http, err := project.NewHTTP(config, c.IO, c.Env.Getenv, "init")
	if err != nil {
		return nil, err
	}
	manager := repository.NewManager(c.Ctx, transport.TerminalIO{IO: c.IO}, config, http, environOf(c.Env))
	repos := []repository.Repository{platformRepo}
	var named []repository.Named
	if given, _ := c.Input.Option("repository").([]string); len(given) > 0 {
		configs := phpjson.NewArray()
		packagist := true
		for _, repo := range given {
			repoConfig, err := repository.ConfigFromString(repo, true)
			if err != nil {
				return nil, err
			}
			if repoConfig.Len() == 1 && (repoConfig.Isset("packagist") || repoConfig.Isset("packagist.org")) && phpjson.Path(repoConfig, repoConfig.Keys()[0].String()) == false {
				packagist = false
				continue
			}
			configs.Append(repoConfig)
		}
		if packagist {
			defaultRepo := phpjson.NewArray()
			defaultRepo.SetString("type", "composer")
			defaultRepo.SetString("url", "https://repo.packagist.org")
			configs.Append(defaultRepo)
		}
		named, err = repository.CreateRepos(manager, configs)
	} else {
		named, err = repository.DefaultRepos(manager)
	}
	if err != nil {
		return nil, err
	}
	for _, repo := range named {
		repos = append(repos, repo.Repo)
	}
	composite := repository.NewComposite(repos...)
	minimum := "stable"
	if stability != "" {
		if minimum, err = version.NormalizeStability(stability); err != nil {
			return nil, err
		}
	}
	set := resolve.NewRepositorySet(minimum, nil, nil, nil, nil, nil)
	if err := set.AddRepository(composite); err != nil {
		return nil, err
	}
	selector, err := resolve.NewVersionSelector(set, platformRepo)
	if err != nil {
		return nil, err
	}
	selector.PHPVersion = resolve.PHPRelease(facts.PHPVersionID)
	return &packageDiscovery{c: c, platformRepo: platformRepo, repos: composite, set: set, selector: selector, filter: platform.IgnoreNothing(), minimumStability: minimum}, nil
}

// finishInit is the end of InitCommand::execute after composer.json is written, for an interactive run
// inside a Git repository: it offers to ignore vendor and to mark the lock export-ignore.
func finishInit(c *Context, cwd string) error {
	if !c.IO.Interactive || !fsutil.IsDir(filepath.Join(cwd, ".git")) {
		return nil
	}
	ignore := filepath.Join(cwd, ".gitignore")
	if !fileHasLine(ignore, vendorIgnored.MatchString) {
		add, err := c.IO.Confirm(c.Ctx, ui.Question{Composer: "Would you like the <info>vendor</info> directory added to your <info>.gitignore</info> [<comment>yes</comment>]? ",
			Title: "Add vendor/ to .gitignore?"}, true)
		if err != nil {
			return err
		}
		if add {
			if err := appendLine(ignore, "/vendor/"); err != nil {
				return err
			}
		}
	}
	if packageType, _ := c.Input.Option("type").(string); packageType != "" && packageType != "library" {
		return nil
	}
	attributes := filepath.Join(cwd, ".gitattributes")
	if !fileHasLine(attributes, exportIgnoresLock) {
		add, err := c.IO.Confirm(c.Ctx, ui.Question{Composer: "Would you like <info>composer.lock</info> marked as export-ignore in your <info>.gitattributes</info> [<comment>yes</comment>]? ",
			Title: "Keep the lock file out of package archives?", Body: "Adds composer.lock export-ignore to .gitattributes."}, true)
		if err != nil {
			return err
		}
		if add {
			return appendLine(attributes, "composer.lock export-ignore")
		}
	}
	return nil
}

// exportIgnoresLock is hasExportIgnoreForLockfile's pattern for one line: composer.lock with export-ignore
// as its last attribute.
func exportIgnoresLock(line string) bool {
	m := lockAttributes.FindStringSubmatch(line)
	if m == nil {
		return false
	}
	rest := strings.TrimRight(m[1], " \t\r\n\v\f")
	before, found := strings.CutSuffix(rest, "export-ignore")
	return found && strings.TrimRight(before, " \t\r\n\v\f") != before
}

func fileHasLine(path string, match func(string) bool) bool {
	data, err := os.ReadFile(path) // #nosec G304 -- the project's .gitignore or .gitattributes.
	if err != nil {
		return false
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if match(strings.TrimSuffix(line, "\r")) {
			return true
		}
	}
	return false
}

// appendLine adds a line to a file, after a line break the file's last line lacks.
func appendLine(path, line string) error {
	contents, err := os.ReadFile(path) // #nosec G304 -- the project's .gitignore or .gitattributes.
	if err != nil && !os.IsNotExist(err) {
		return errors.New("Could not read " + path)
	}
	if len(contents) > 0 && contents[len(contents)-1] != '\n' {
		contents = append(contents, '\n')
	}
	return fsutil.SafeFilePutContents(path, append(contents, line+"\n"...), 0o666)
}
