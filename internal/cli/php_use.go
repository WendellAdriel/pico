package cli

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/picoconfig"
	"github.com/WendellAdriel/pico/internal/ui"
)

// versionArg reads the version argument of use and pin: a major, a line or a patch.
func (r *phpRun) versionArg(args []string, action string) (string, error) {
	if len(args) != 1 || (args[0] != "system" && !picoconfig.IsPHPVersion(args[0])) {
		return "", consoleErrorf("pico php %s needs one PHP version, such as 8.4.", action).
			titled("Name a PHP version", "Such as <pico-name>pico php "+action+" 8.4</pico-name>.")
	}
	return args[0], nil
}

// use sets the global PHP, or goes back to the php on PATH with "system".
func (r *phpRun) use(args []string) error {
	version, err := r.versionArg(args, "use")
	if err != nil {
		return err
	}
	set := r.set()
	if version == "system" {
		r.header("use  system")
		if err := r.m.ClearGlobal(); err != nil {
			return err
		}
		r.done("Pico runs the php on your PATH", "Pico runs the php on your PATH outside projects that pin one.")
		return nil
	}
	line := phpinstall.LineOf(version)
	r.header("use  " + line + " " + set)
	if _, installed, err := r.m.Find(phpinstall.Choice{Line: line, Set: set}); err != nil {
		return err
	} else if !installed && !r.installedMajor(line, set) {
		return r.fail(ui.Failure("<error>"+ui.Escape("PHP "+line+" ("+set+") is not installed. Run \"pico php install "+line+setFlag(set)+"\" first.")+"</error>",
			ui.Escape("PHP "+line+" · "+set+" is not installed"), "Pico changed nothing.").
			WithTry("pico php install " + line + setFlag(set)))
	}
	if err := r.m.SetGlobal(phpinstall.Choice{Line: line, Set: set}); err != nil {
		return err
	}
	r.linkShim()
	r.done("Global PHP is "+line+" · "+set, "Global PHP is "+line+" ("+set+"), set in "+r.m.GlobalFile()+".")
	return nil
}

// installedMajor reports whether a build of a major version, as in use 8, is installed.
func (r *phpRun) installedMajor(version, set string) bool {
	builds, err := r.m.Installed()
	if err != nil || strings.Contains(version, ".") {
		return false
	}
	for _, b := range builds {
		if b.Set == set && strings.HasPrefix(b.Line, version+".") {
			return true
		}
	}
	return false
}

// pin writes php and php-set to this folder's pico.config.yaml, or removes them with --unset.
func (r *phpRun) pin(args []string) error {
	dir := getwd(r.c.Env)
	file := filepath.Join(dir, picoconfig.FileName)
	if r.c.Input.OptionBool("unset") {
		r.header("pin --unset")
		if err := picoconfig.SetPHP(dir, "", ""); err != nil {
			return err
		}
		r.done("Removed the PHP pin", "Removed php and php-set from "+file+".")
		return nil
	}
	version, err := r.versionArg(args, "pin")
	if err != nil || version == "system" {
		if err == nil {
			err = consoleErrorf("pico php pin needs a PHP version; use --unset to remove the pin.").
				titled("Name a PHP version", "Or remove the pin with <pico-name>pico php pin --unset</pico-name>.")
		}
		return err
	}
	set := r.c.Input.OptionString("set")
	r.header("pin  " + version + " " + r.set())
	if _, err := os.Stat(dir); err != nil {
		return err
	}
	if err := picoconfig.SetPHP(dir, version, set); err != nil {
		return err
	}
	r.done("Pinned PHP "+version+" · "+r.set()+" in "+picoconfig.FileName, "Pinned PHP "+version+" ("+r.set()+") in "+file+".")
	return nil
}

// done ends use and pin with the summary on a color terminal, or the plain line.
func (r *phpRun) done(summary, plain string) {
	if r.view == nil {
		r.c.IO.WriteError(ui.Escape(plain))
		return
	}
	r.view.addSummary(badge("pico-success", checkMark(r.c.IO)+" "+summary))
	r.view.flush()
}
