package cli

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/ui"
)

// NotifyArgument starts Pico as the process that sends an install's notify-on-install POSTs, which it
// reads from stdin as a notifyJob.
const NotifyArgument = "__pico-notify"

// notifyJob is what an install hands to the notifying process: the project whose configuration sets up the
// HTTP client, and the POSTs.
type notifyJob struct {
	File          string                 `json:"file"`
	Cwd           string                 `json:"cwd"`
	Command       string                 `json:"command"`
	Notifications []install.Notification `json:"notifications"`
}

// detachNotifications starts executable as a notifying process for the project in cwd. The install then
// ends without waiting for the server, which can take hundreds of milliseconds to answer.
func detachNotifications(executable string, environ []string, job notifyJob) func([]install.Notification) bool {
	if !filepath.IsAbs(job.File) {
		job.File = filepath.Join(job.Cwd, job.File)
	}
	return func(list []install.Notification) bool {
		job.Notifications = list
		data, err := json.Marshal(job)
		if err != nil {
			return false
		}
		r, w, err := os.Pipe()
		if err != nil {
			return false
		}
		defer func() { _ = w.Close() }()
		// Not the run's context: the child must outlive the install, even one cancelled after this.
		cmd := exec.CommandContext(context.Background(), executable, NotifyArgument) // #nosec G204 -- Pico's own executable.
		cmd.Dir, cmd.Env, cmd.Stdin, cmd.SysProcAttr = job.Cwd, environ, r, detachedProcess()
		err = cmd.Start()
		_ = r.Close()
		if err != nil {
			return false
		}
		_ = cmd.Process.Release()
		// A job larger than the pipe's buffer blocks here until the child reads it.
		_, err = w.Write(data)
		return err == nil
	}
}

// RunNotifier is the notifying process: it sends the POSTs of the job on in with the HTTP client the
// project's configuration sets up, and exits 0 whatever they return.
func RunNotifier(ctx context.Context, in io.Reader) int {
	var job notifyJob
	if err := json.NewDecoder(in).Decode(&job); err != nil {
		return 1
	}
	quiet := &ui.IO{Out: io.Discard, Err: io.Discard, Verbosity: ui.Quiet}
	factory := &composerconfig.Factory{Env: composerconfig.Env(os.LookupEnv), Environ: os.Environ, IO: quiet}
	loaded, err := factory.LoadProject(job.File, job.Cwd, true)
	if err != nil {
		return 1
	}
	http, err := project.NewHTTP(loaded.Config, quiet, os.LookupEnv, job.Command)
	if err != nil {
		return 1
	}
	install.SendNotifications(ctx, http, job.Notifications)
	return 0
}

// detachedProcess starts the notifying process in its own session, so the terminal's signals and closing
// leave it running.
func detachedProcess() *syscall.SysProcAttr { return &syscall.SysProcAttr{Setsid: true} }
