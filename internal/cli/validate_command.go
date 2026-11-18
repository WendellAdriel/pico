package cli

import (
	"errors"
	"strings"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/configvalidator"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// validateFileMissing is validate's exit code for a composer.json it cannot read.
const validateFileMissing = 3

// runValidate is ValidateCommand::execute.
func runValidate(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	// BaseCommand::initialize loads the default project before every command and ignores every error but
	// invalid JSON. validate loads its file again, so warnings from loading show twice, as in Composer.
	if _, err := c.loadProject("validate", false, nil); errors.As(err, new(*jsonfile.ParsingError)) {
		return err
	}
	file, _ := in.Argument("file").(string)
	if file == "" {
		var err error
		if file, err = composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv)); err != nil {
			return err
		}
	}
	if !fsutil.Exists(file) {
		io.WriteError("<error>" + file + " not found.</error>")
		return &ExitError{Code: validateFileMissing}
	}
	if !fsutil.IsReadable(file) {
		io.WriteError("<error>" + file + " is not readable.</error>")
		return &ExitError{Code: validateFileMissing}
	}

	flags := packages.CheckAll
	if in.OptionBool("no-check-all") {
		flags = 0
	}
	checkPublish := !in.OptionBool("no-check-publish")
	checkVersion := !in.OptionBool("no-check-version")
	strict := in.OptionBool("strict")
	result, err := configvalidator.Validate(file, flags, checkVersion)
	if err != nil {
		return err
	}

	p, err := c.loadProjectFile("validate", file, false, nil)
	if err != nil {
		return err
	}
	checkLock := !in.OptionBool("no-check-lock") && phpjson.Truthy(configValue(p, "lock")) || in.OptionBool("check-lock")
	lockErrors, err := p.LockErrors()
	if err != nil {
		return err
	}
	exitCode := validationResult(io, file, result, checkPublish, checkLock, lockErrors, true, strict)

	if in.OptionBool("with-dependencies") {
		deps, err := p.DependencyManifests()
		if err != nil {
			return err
		}
		for _, dep := range deps {
			result, err := configvalidator.Validate(dep.File, flags, checkVersion)
			if err != nil {
				return err
			}
			exitCode = max(exitCode, validationResult(io, dep.Name, result, checkPublish, false, nil, false, strict))
		}
	}
	if exitCode != 0 {
		return &ExitError{Code: exitCode}
	}
	return nil
}

// validationResult is ValidateCommand::outputResult followed by the exit code it leads to: 2 for errors,
// including publish and lock errors that are checked, 1 for warnings with --strict, and 0 otherwise.
func validationResult(io *ui.IO, name string, r configvalidator.Result, checkPublish, checkLock bool, lockErrors []string, printSchemaURL, strict bool) int {
	errs, warnings := r.Errors, r.Warnings
	printURL := false
	switch {
	case len(errs) > 0:
		io.WriteError("<error>" + name + " is invalid, the following errors/warnings were found:</error>")
	case len(r.PublishErrors) > 0 && checkPublish:
		io.WriteError("<info>" + name + " is valid for simple usage with Composer but has</info>")
		io.WriteError("<info>strict errors that make it unable to be published as a package</info>")
		printURL = printSchemaURL
	case len(warnings) > 0:
		io.WriteError("<info>" + name + " is valid, but with a few warnings</info>")
		printURL = printSchemaURL
	case len(lockErrors) > 0:
		kind := "warnings"
		if checkLock {
			kind = "errors"
		}
		io.Write("<info>" + name + " is valid but your composer.lock has some " + kind + "</info>")
	default:
		io.Write("<info>" + name + " is valid</info>")
	}
	if printURL {
		io.WriteError("<warning>See https://getcomposer.org/doc/04-schema.md for details on the schema</warning>")
	}

	var errorLines, warningLines []string
	if len(errs) > 0 {
		errorLines = append([]string{"# General errors"}, prefixed(errs)...)
	}
	if len(warnings) > 0 {
		warningLines = append([]string{"# General warnings"}, prefixed(warnings)...)
	}
	if len(r.PublishErrors) > 0 && checkPublish {
		errorLines = append(errorLines, "# Publish errors")
		errorLines = append(errorLines, prefixed(r.PublishErrors)...)
	}
	// Unchecked lock problems are shown as warnings but do not count for --strict.
	var lockWarnings []string
	if len(lockErrors) > 0 {
		if checkLock {
			errorLines = append(append(errorLines, "# Lock file errors"), lockErrors...)
		} else {
			lockWarnings = append([]string{"# Lock file warnings"}, lockErrors...)
		}
	}
	for _, group := range []struct {
		style string
		lines []string
	}{{"error", errorLines}, {"warning", append(warningLines, lockWarnings...)}} {
		for _, line := range group.lines {
			if strings.HasPrefix(line, "#") {
				io.WriteError("<" + group.style + ">" + line + "</" + group.style + ">")
			} else {
				io.WriteError(line)
			}
		}
	}

	switch {
	case len(errorLines) > 0:
		return 2
	case strict && len(warnings) > 0:
		return 1
	}
	return 0
}

func prefixed(lines []string) []string {
	out := make([]string, len(lines))
	for i, line := range lines {
		out[i] = "- " + line
	}
	return out
}
