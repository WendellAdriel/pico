package cli

import (
	"errors"
	"strings"

	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/lock"
	"github.com/WendellAdriel/pico/internal/ui"
)

// lockFileInvalid is Composer's Installer::ERROR_LOCK_FILE_INVALID, which a frozen install exits with.
const lockFileInvalid = 4

// runInstall is InstallCommand::execute.
func runInstall(c *Context) error {
	in, io := c.Input, c.IO
	io.Wording = PicoWording
	applyEnvOptions(c)
	// Composer's Application loads the project before the command runs, so its warnings come before these.
	warnDeprecated := func() {
		if in.OptionBool("dev") {
			io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--dev". It has no effect and will be removed in a future version.</warning>`,
				"--dev does nothing", "Dev packages install by default. The option will be removed in a future version."))
		}
		if in.OptionBool("no-suggest") {
			io.Notify(ui.Normal, ui.Warning(`<warning>You are using the deprecated option "--no-suggest". It has no effect and will be removed in a future version.</warning>`,
				"--no-suggest does nothing", "Pico doesn't print suggestions here. The option will be removed in a future version."))
		}
	}
	if args := inputList(in.Argument("packages")); len(args) > 0 {
		warnDeprecated()
		joined := strings.Join(args, " ")
		io.Notify(ui.Normal, ui.Failure("<error>Invalid argument "+joined+`. Use "pico require `+joined+`" instead to add packages to your composer.json.</error>`,
			"install takes no package names", "install sets up what "+ui.Escape(ui.ManifestName())+" and "+ui.Escape(ui.LockName())+" already list. To add a package, require it.").
			WithTry(ui.Escape("pico require "+joined)))
		return &ExitError{Code: 1}
	}
	if in.OptionBool("no-install") {
		warnDeprecated()
		io.Notify(ui.Normal, ui.Failure(`<error>Invalid option "--no-install". Use "pico update --no-install" instead if you are trying to update the composer.lock file.</error>`,
			"install has no --no-install option", "To update "+ui.Escape(ui.LockName())+" without touching vendor/, run update with it.").WithTry("pico update --no-install"))
		return &ExitError{Code: 1}
	}

	frozen, offline := in.OptionBool("frozen"), offlineInstall(c)
	if offline && in.OptionBool("audit") {
		warnDeprecated()
		io.Notify(ui.Normal, ui.Failure("--audit needs the network, and --offline turns it off. Nothing was changed.\nInstall without --audit, then run \"pico audit\" with the network on.",
			"--audit needs the network", "An offline install cannot fetch security advisories, and Pico never skips an audit you asked for. Nothing was changed.").
			WithTry("<pico-name>pico install --frozen --offline</pico-name> <pico-muted>without --audit</pico-muted>",
				"<pico-name>pico audit</pico-name> <pico-muted>later, with the network on</pico-muted>"))
		return &ExitError{Code: 1}
	}
	if offline {
		// Every layer that reaches the network, scripts and plugins included, honors Composer's switch.
		if err := c.Env.Setenv("COMPOSER_DISABLE_NETWORK", "1"); err != nil {
			return err
		}
	}
	facts := c.platformProbe()
	p, err := c.loadProject("install", frozen, facts)
	warnDeprecated()
	if frozenErr := (*lock.FrozenError)(nil); errors.As(err, &frozenErr) {
		return &ExitError{Code: lockFileInvalid, Err: err}
	}
	if err != nil {
		return err
	}
	if offline && p.Lock.Source == lock.NeedsUpdate {
		// Without a lock the install would resolve and write one, and an offline install changes nothing first.
		io.Notify(ui.Normal, ui.Failure("--offline needs a lock file, and there is none. Nothing was changed.\nRun \"pico update\" with the network on, then install offline.",
			"--offline needs a lock file", "An offline install only installs what a lock file lists. Nothing was changed.").
			WithTry("<pico-name>pico update</pico-name> <pico-muted>with the network on, to write "+ui.Escape(ui.LockName())+"</pico-muted>"))
		return &ExitError{Code: 1}
	}
	if err := c.commandEvent(p); err != nil {
		return err
	}
	opts, err := installOptions(c, p)
	if err != nil {
		return err
	}
	opts.Offline = offline
	code, err := p.Install(opts)
	if frozenErr := (*lock.FrozenError)(nil); errors.As(err, &frozenErr) {
		return &ExitError{Code: lockFileInvalid, Err: err}
	}
	if offlineErr := (*install.OfflineError)(nil); errors.As(err, &offlineErr) {
		io.Notify(ui.Normal, offlineErr.Notice())
		return &ExitError{Code: 1}
	}
	if err != nil {
		return err
	}
	if code != 0 {
		return &ExitError{Code: code}
	}
	return nil
}
