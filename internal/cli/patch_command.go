package cli

import (
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
)

// picoCommands are the commands Pico adds to Composer's, listed after them.
var picoCommands = []Command{
	{Name: "patch", Description: "Copies an installed package into a folder to edit for a patch",
		Help: "The <info>patch</info> command copies an installed package, with the patches it already has, into a folder under vendor/.pico. " +
			"Edit the files there, then save the changes as a patch with <info>patch-commit</info>:\n\n" +
			"  <info>%command.full_name% vendor/package</info>",
		Definition: Definition{Arguments: []Argument{
			{Name: "package", Required: true, Description: "The installed package to edit"},
		}},
		Run: drawn("patch", runPatch)},
	{Name: "patch-commit", Description: "Saves the edits in a patch folder as a patch and applies it",
		Help: "The <info>patch-commit</info> command writes the changes made in a folder from <info>patch</info> to a file in patches/, " +
			"adds that file to patches.json, which cweagans/composer-patches also reads, and reinstalls the package with it:\n\n" +
			"  <info>%command.full_name% vendor/.pico/patch/vendor/package</info>",
		Definition: Definition{
			Arguments: []Argument{
				{Name: "path", Required: true, Description: "The folder that patch made"},
			},
			Options: []Option{
				{Name: "description", AcceptValue: true, ValueRequired: true, Description: "What the patch changes", Default: project.DefaultPatchDescription},
			},
		},
		Run: drawn("patch-commit", runPatchCommit)},
	authExportCommand,
	storeCommand,
	workspaceCommand,
}

// PicoCommandNames lists the commands Pico adds, for tests that compare with Composer.
func PicoCommandNames() []string {
	names := make([]string, len(picoCommands))
	for i, c := range picoCommands {
		names[i] = c.Name
	}
	return names
}

func runPatch(c *Context) error {
	c.IO.Wording = PicoWording
	p, err := c.loadProject("patch", false, nil)
	if err != nil {
		return err
	}
	dir, err := p.StartPatch(c.Input.Argument("package").(string))
	if err != nil {
		return err
	}
	shown := displayPath(c, dir)
	commit := "pico patch-commit " + shellWord(shown)
	c.IO.Emit(ui.Event{
		Kind: ui.EventPatchFolder,
		Text: "You can now edit the package in <info>" + ui.Escape(shown) + "</info>\n" +
			"Then save your changes as a patch with <info>" + ui.Escape(commit) + "</info>",
		Row:  ui.PackageRow{Name: c.Input.Argument("package").(string), Note: commit},
		File: shown,
	})
	return nil
}

func runPatchCommit(c *Context) error {
	c.IO.Wording = PicoWording
	p, err := c.loadProject("patch-commit", false, nil)
	if err != nil {
		return err
	}
	dir := c.Input.Argument("path").(string)
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(getwd(c.Env), dir)
	}
	name, path, err := p.CommitPatch(dir, c.Input.Option("description").(string))
	if err != nil {
		return err
	}
	shown := displayPath(c, path)
	c.IO.Emit(ui.Event{Kind: ui.EventPatchWritten, Text: "Wrote <info>" + ui.Escape(shown) + "</info>", File: shown})
	return p.Reinstall(project.ReinstallOptions{
		InstallOptions: project.InstallOptions{DumpAutoloader: true, NoPlugins: c.App.NoPlugins, NoScripts: true},
		Packages:       []string{name},
	})
}

// plainWord matches a word a shell reads as it is.
var plainWord = lazyregexp.New(`^[A-Za-z0-9_./-]+$`)

// shellWord quotes s for a shell when it needs quoting.
func shellWord(s string) string {
	if plainWord.MatchString(s) {
		return s
	}
	return script.Escape(s)
}

// shortPath is displayPath, with the home directory written as ~ for a path outside the project.
func shortPath(c *Context, path string) string {
	shown := displayPath(c, path)
	// The working directory itself reads better by its name than as ".".
	if shown == "." {
		shown = path
	}
	home, _ := c.Env.Getenv("HOME")
	if home != "" && filepath.IsAbs(shown) {
		if rel, err := filepath.Rel(home, shown); err == nil && filepath.IsLocal(rel) {
			return filepath.Join("~", rel)
		}
	}
	return shown
}

// displayPath is path relative to the working directory when it is inside it.
func displayPath(c *Context, path string) string {
	if rel, err := filepath.Rel(getwd(c.Env), path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}
