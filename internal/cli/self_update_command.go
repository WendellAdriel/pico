package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/release"
	"github.com/WendellAdriel/pico/internal/selfupdate"
	"github.com/WendellAdriel/pico/internal/ui"
)

// composerOnlyOptions are SelfUpdateCommand options for Composer's PHAR that Pico has no use for, with
// the card title each fails with (kickoff decision 4).
var composerOnlyOptions = []struct{ name, title, line string }{
	{"snapshot", "Pico has no snapshot channel", "Pico has no snapshot channel: use --stable or --preview."},
	{"1", "Pico has no 1.x channel", "Pico has no 1.x channel: use --stable or --preview."},
	{"2", "Pico has no 2.x channel", "Pico has no 2.x channel: use --stable or --preview."},
	{"2.2", "Pico has no 2.2 LTS channel", "Pico has no 2.2 LTS channel: use --stable or --preview."},
	{"update-keys", "Pico has no signing keys", "Pico has no signing keys to update: releases are checked against their checksums.txt."},
}

var commitSHA = lazyregexp.New(`^[0-9a-f]{40}$`)

// selfUpdater runs one self-update with its view, when the terminal draws Pico's design.
type selfUpdater struct {
	c       *Context
	u       *selfupdate.Updater
	view    *reportView
	current string
	started time.Time
	spaced  bool
}

// runSelfUpdate is SelfUpdateCommand for Pico's own binary: GitHub releases, checksums.txt, backups and
// the channel in Pico's folder of data-dir, never Composer's PHAR or its files.
func runSelfUpdate(c *Context) error {
	c.IO.Wording = PicoWording
	s := &selfUpdater{c: c, current: "v" + c.App.version, started: time.Now()}
	if err := s.rejectComposerOptions(); err != nil {
		return err
	}
	config, err := c.createConfig(getwd(c.Env))
	if err != nil {
		return err
	}
	http, err := project.NewHTTP(config, c.IO, c.Env.Getenv, "self-update")
	if err != nil {
		return err
	}
	dataDir, err := config.Get("data-dir", 0)
	if err != nil {
		return err
	}
	asset, err := release.AssetName(runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	s.u = &selfupdate.Updater{HTTP: http, API: selfUpdateAPI(c), Dir: filepath.Join(phpjson.ToString(dataDir), "pico"), Asset: asset}

	channel := ""
	for _, name := range []string{selfupdate.Stable, selfupdate.Preview} {
		if c.Input.OptionBool(name) {
			channel = name
			break
		}
	}
	if channel != "" {
		changed, err := s.u.SetChannel(channel)
		if err != nil {
			return err
		}
		if changed && s.view == nil && !drawsReports(c.IO) {
			c.IO.WriteError(`Storing "<info>` + channel + `</info>" as default update channel for the next self-update run.`)
		}
	}
	if c.Input.OptionBool("set-channel-only") {
		return s.channelOnly(s.u.Channel())
	}
	target, err := selfupdate.Target(c.Env.Getenv, c.Env.Executable)
	if err != nil {
		return err
	}
	if c.Input.OptionBool("rollback") {
		return s.rollback(target)
	}
	return s.update(target, c.Input.ArgumentString("version"))
}

// selfUpdateAPI is GitHub's API, or a fake one that tests name with PICO_SELF_UPDATE_API.
func selfUpdateAPI(c *Context) string {
	if testing, _ := c.Env.Getenv("COMPOSER_TESTS_ARE_RUNNING"); testing != "" {
		if api, ok := c.Env.Getenv("PICO_SELF_UPDATE_API"); ok && api != "" {
			return api
		}
	}
	return selfupdate.API
}

func (s *selfUpdater) rejectComposerOptions() error {
	for _, option := range composerOnlyOptions {
		if s.c.Input.OptionBool(option.name) {
			s.header("--" + option.name)
			try := "pico self-update --preview"
			if option.name == "update-keys" {
				try = "pico self-update"
			}
			return s.fail(ui.Failure("<error>"+option.line+"</error>", option.title,
				"Pico publishes stable releases and previews on GitHub.").WithTry(try))
		}
	}
	return nil
}

// header starts Pico's view on a color terminal; plain output has none.
func (s *selfUpdater) header(detail string) {
	if s.view == nil && drawsReports(s.c.IO) {
		s.view = startReport(s.c, "self-update", detail)
	}
}

func (s *selfUpdater) step(text string) {
	if s.view == nil {
		return
	}
	if !s.spaced {
		s.spaced = true
		s.c.IO.Write("")
	}
	s.c.IO.Write("  <pico-success>" + checkMark(s.c.IO) + "</pico-success> " + ui.Escape(text))
}

// fail reports a notice and ends the run with exit code 1.
func (s *selfUpdater) fail(notice ui.Notice) error {
	if s.view != nil {
		s.view.card(notice.Card)
		s.view.flush()
	} else {
		ui.Report(s.c.IO, ui.Quiet, notice)
	}
	return &ExitError{Code: 1}
}

func (s *selfUpdater) done(summary string, card ui.Card) {
	if s.view == nil {
		return
	}
	s.view.addSummary(badge("pico-success", checkMark(s.c.IO)+" "+summary), badge("pico-muted", ui.FormatElapsed(time.Since(s.started))))
	s.view.card(card)
	s.view.flush()
}

func (s *selfUpdater) channelOnly(channel string) error {
	if !drawsReports(s.c.IO) {
		return nil
	}
	var options []string
	for _, token := range s.c.Input.tokens {
		if strings.HasPrefix(token, "-") {
			options = append(options, token)
		}
	}
	s.header(strings.Join(options, " "))
	s.view.addSummary(badge("pico-success", checkMark(s.c.IO)+" Channel set to "+channel),
		badge("pico-muted", ui.Escape(tildePath(s.c.Env, filepath.Join(s.u.Dir, "update-channel")))))
	s.view.card(ui.Card{Tone: ui.ToneNote, Title: "Nothing was downloaded", Try: []string{"pico self-update"}})
	s.view.flush()
	return nil
}

func (s *selfUpdater) update(target, requested string) error {
	ctx := s.c.Ctx
	channel := s.u.Channel()
	if commitSHA.MatchString(requested) {
		s.header(requested)
		return s.fail(ui.Failure("<error>You can not update to a specific SHA-1 as Pico publishes no build per commit.</error>",
			"Pico has no build per commit", "Pico publishes tagged releases only.").WithTry("pico self-update"))
	}
	if requested != "" && !strings.HasPrefix(requested, "v") {
		requested = "v" + requested
	}
	releases, err := s.u.Releases(ctx)
	if err != nil {
		return err
	}
	var next selfupdate.Release
	var found bool
	if requested != "" {
		next, found = selfupdate.Find(releases, requested)
	} else {
		next, found = selfupdate.Latest(releases, channel)
	}
	if !found {
		name := requested
		if name == "" {
			name = "the latest " + channel + " release"
		}
		s.header(name)
		return s.fail(ui.Failure(`<error>Version "`+name+`" could not be found.</error>`, ui.Escape(name)+" is not a Pico release",
			"Pico's releases are on GitHub, tagged like v0.1.0.").WithTry("pico self-update"))
	}

	if next.Tag == s.current {
		return s.alreadyCurrent(releases, channel)
	}
	s.header(s.current + " → " + next.Tag + " · " + channel)
	if err := selfupdate.CheckWritable(target); err != nil {
		return s.fail(unwritableNotice(err, target))
	}
	if !drawsReports(s.c.IO) {
		s.c.IO.Write("Upgrading to version <info>" + next.Tag + "</info> (" + channel + " channel).")
	}
	file, err := s.download(ctx, next, target)
	var mismatch *selfupdate.ChecksumError
	if errors.As(err, &mismatch) {
		return s.fail(ui.Failure("<error>The download of "+s.u.Asset+" "+next.Tag+" does not match checksums.txt: expected "+mismatch.Want+", got "+mismatch.Got+"</error>",
			"The download doesn't match checksums.txt", ui.Escape("Expected "+short(mismatch.Want)+", got "+short(mismatch.Got)+". Pico deleted the download and left "+target+" unchanged.")).
			WithTry("pico self-update"))
	}
	if err != nil {
		return err
	}
	if s.c.Input.OptionBool("clean-backups") {
		s.removeBackups("")
	}
	backup := ""
	if release.ValidVersion(s.current) {
		backup = s.u.Backup(s.current, target)
	}
	err = selfupdate.Install(file, target, backup, runtime.GOOS == "windows")
	var backupErr *selfupdate.BackupError
	switch {
	case errors.As(err, &backupErr):
		ui.Report(s.c.IO, ui.Quiet, ui.Warning("<warning>A backup of the current version could not be written to "+backupErr.Path+", no rollback possible</warning>",
			"Pico could not keep a backup", ui.Escape(backupErr.Err.Error())+". The update goes on without a way back."))
		backup = ""
		if err = selfupdate.Install(file, target, "", runtime.GOOS == "windows"); err != nil {
			return err
		}
	case err != nil:
		_ = os.Remove(file)
		return err
	}
	if backup != "" {
		s.step("Backed up " + s.current + " to " + tildePath(s.c.Env, s.u.Dir))
	}
	if s.view == nil {
		s.c.IO.WriteError("")
		if backup != "" {
			s.c.IO.WriteError("Use <info>pico self-update --rollback</info> to return to version <comment>" + s.current + "</comment>")
		} else if !release.ValidVersion(s.current) {
			ui.Report(s.c.IO, ui.Quiet, ui.Warning("<warning>A backup of the current version could not be written, no rollback possible</warning>",
				"No backup of this build", "This Pico is a development build, so there is no release to roll back to."))
		}
		return nil
	}
	card := ui.Card{Tone: ui.ToneSuccess, Title: ui.Escape("Pico " + s.current + " → " + next.Tag),
		Body: []string{ui.Escape(tildePath(s.c.Env, target) + " now runs " + next.Tag + ". The release notes are on GitHub.")}}
	if backup != "" {
		card.Try = []string{"pico self-update --rollback"}
	}
	s.done("Updated to "+next.Tag, card)
	return nil
}

// download fetches the binary with a progress bar on a terminal, then shows its two steps.
func (s *selfUpdater) download(ctx context.Context, next selfupdate.Release, target string) (string, error) {
	binary, _ := s.u.Binary(next)
	var bar *ui.Progress
	stop := make(chan struct{})
	watched := make(chan struct{})
	progress := func(partial string) {
		if s.view == nil || noProgress(s.c) {
			return
		}
		bar = s.c.IO.StartProgress(ctx, "  Downloading "+s.u.Asset, binary.Size)
		go func() {
			defer close(watched)
			var seen int64
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				if info, err := os.Stat(partial); err == nil && info.Size() > seen {
					bar.Add(info.Size() - seen)
					seen = info.Size()
				}
				select {
				case <-stop:
					return
				case <-ticker.C:
				}
			}
		}()
	}
	file, err := s.u.Download(ctx, next, target, progress)
	close(stop)
	// Download calls progress only once it starts writing, so there may be no bar to stop.
	if bar != nil {
		<-watched
		bar.Finish()
	}
	var mismatch *selfupdate.ChecksumError
	if err == nil || errors.As(err, &mismatch) {
		s.step("Downloaded " + s.u.Asset + " " + next.Tag + " (" + humanBytes(uint64(max(binary.Size, 0))) + ")")
	}
	if err == nil {
		s.step("Checksum matches checksums.txt")
	}
	return file, err
}

func (s *selfUpdater) alreadyCurrent(releases []selfupdate.Release, channel string) error {
	// Composer removes all backups but the newest after it says the version is current.
	cleanBackups := func() {
		if backups := s.u.Backups(); s.c.Input.OptionBool("clean-backups") && len(backups) > 0 {
			s.removeBackups(backups[len(backups)-1])
		}
	}
	if !drawsReports(s.c.IO) {
		s.c.IO.WriteError("<info>You are already using the latest available Pico version " + s.current + " (" + channel + " channel).</info>")
		cleanBackups()
		return nil
	}
	s.header(s.current + " · " + channel)
	cleanBackups()
	s.view.addSummary(badge("pico-success", checkMark(s.c.IO)+" Pico "+s.current+" is the latest "+channel+" release"))
	if preview, ok := selfupdate.Latest(releases, selfupdate.Preview); ok && channel == selfupdate.Stable && release.Compare(preview.Tag, s.current) > 0 {
		s.view.card(ui.Card{Tone: ui.ToneNote, Title: "A preview is out: " + preview.Tag,
			Body: []string{"Previews are GitHub pre-releases. Switching keeps you on the preview channel until you run --stable."},
			Try:  []string{"pico self-update --preview"}})
	}
	s.view.flush()
	return nil
}

func (s *selfUpdater) removeBackups(except string) {
	removed, err := s.u.CleanBackups(except)
	if s.view == nil {
		for _, path := range removed {
			s.c.IO.WriteError("<info>Removing: " + path + "</info>")
		}
	} else if len(removed) > 0 {
		s.header("--clean-backups")
		s.step("Removed " + count(len(removed), "older backup"))
	}
	if err != nil {
		ui.Report(s.c.IO, ui.Quiet, ui.Warning("<warning>"+err.Error()+"</warning>", "A backup could not be removed", ui.Escape(err.Error())))
	}
}

func (s *selfUpdater) rollback(target string) error {
	s.header("--rollback")
	if err := selfupdate.CheckWritable(target); err != nil {
		return s.fail(unwritableNotice(err, target))
	}
	backups := s.u.Backups()
	if len(backups) == 0 {
		return s.fail(ui.Failure(`<error>Pico rollback failed: no installation to roll back to in "`+s.u.Dir+`"</error>`,
			"There is no backup to roll back to", ui.Escape("Pico keeps the previous binary in "+tildePath(s.c.Env, s.u.Dir)+" when self-update replaces it, and there is none yet.")))
	}
	version := backups[len(backups)-1]
	if s.view == nil {
		s.c.IO.WriteError("Rolling back to version <info>" + version + "</info>.")
	}
	s.step("Found the " + version + " backup in " + tildePath(s.c.Env, s.u.Dir))
	_, _, err := s.u.Rollback(s.c.Ctx, target)
	var mismatch *selfupdate.ChecksumError
	if errors.As(err, &mismatch) {
		return s.fail(ui.Failure("<error>Pico rollback failed: the "+version+" backup does not match its release's checksums.txt</error>",
			"The "+version+" backup doesn't match its checksums.txt", ui.Escape("It changed since Pico wrote it, so Pico left "+target+" unchanged. Download that version instead.")).
			WithTry("pico self-update " + version))
	}
	if err != nil {
		return err
	}
	s.step("Checksum matches " + version + "'s checksums.txt")
	s.done("Rolled back to "+version, ui.Card{Tone: ui.ToneSuccess, Title: ui.Escape("Pico " + s.current + " → " + version),
		Body: []string{ui.Escape(tildePath(s.c.Env, target) + " runs " + version + " again. The " + s.current + " binary was not kept.")},
		Try:  []string{"pico self-update"}})
	return nil
}

func unwritableNotice(err error, target string) ui.Notice {
	var unwritable *selfupdate.UnwritableError
	if !errors.As(err, &unwritable) {
		return ui.Failure("<error>"+err.Error()+"</error>", "Pico can't replace "+ui.Escape(target), ui.Escape(err.Error()))
	}
	if unwritable.Homebrew {
		return ui.Failure("<error>"+unwritable.Error()+"</error>", "Pico can't replace "+ui.Escape(target),
			"Homebrew installed this binary, so Homebrew updates it.").WithTry("brew upgrade pico")
	}
	return ui.Failure("<error>"+unwritable.Error()+"</error>", "Pico can't replace "+ui.Escape(target),
		ui.Escape("Pico can't write to "+filepath.Dir(target)+". Run self-update as a user who can, or point PICO_SELF_UPDATE_TARGET at a copy you own."))
}

// short is the start and end of a hash, as the card shows it.
func short(hash string) string {
	if len(hash) < 12 {
		return hash
	}
	return hash[:4] + "…" + hash[len(hash)-4:]
}
