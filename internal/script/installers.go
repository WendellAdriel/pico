package script

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/WendellAdriel/pico/internal/php"
)

// FileStep is one DownloadManager call a plugin's installer made: download, prepare, install, update,
// remove or cleanup, with Composer's dumps of the packages.
type FileStep struct {
	Step      string          `json:"-"`
	Package   json.RawMessage `json:"package"`
	Previous  json.RawMessage `json:"previous"`
	TargetDir string          `json:"targetDir"`
	Type      *string         `json:"type"`
}

// FileSteps performs the file work of a plugin's installer.
type FileSteps func(FileStep) error

// InstallerHandles reports whether an installer a plugin added supports the package type.
func (h *Host) InstallerHandles(d *Dispatcher, packageType string) (bool, error) {
	var handles bool
	err := h.call(d.context(), "installers.handles", map[string]any{"type": packageType}, &handles)
	return handles, err
}

// InstallerPath is the install path the package's installer gives, as getInstallPath does.
func (h *Host) InstallerPath(d *Dispatcher, pkg json.RawMessage) (string, error) {
	var path *string
	if err := h.call(d.context(), "installers.installPath", map[string]any{"package": pkg}, &path); err != nil {
		return "", err
	}
	if path == nil {
		return "", nil
	}
	return *path, nil
}

// RunInstaller runs an operation through the installers in PHP. operation is {kind, package} or
// {kind, initial, target} with Composer's dumps, and local is the installed repository before it.
func (h *Host) RunInstaller(d *Dispatcher, operation map[string]any, local []json.RawMessage, steps FileSteps) error {
	previous := h.fileSteps
	h.fileSteps = steps
	defer func() { h.fileSteps = previous }()
	return h.pluginCall(d, "installers.run", map[string]any{"operation": operation, "local": local})
}

func (h *Host) fileStep(step string) php.Handler {
	return func(_ context.Context, s *php.Session, params json.RawMessage) (any, error) {
		call := FileStep{Step: step}
		if err := json.Unmarshal(params, &call); err != nil {
			return nil, err
		}
		steps := h.fileSteps
		if steps == nil {
			steps = h.Outside
		}
		if steps == nil {
			return nil, fmt.Errorf("an installer asked Pico to %s files outside an install", step)
		}
		// The step may ask PHP for an install path while PHP waits on this call.
		answering := h.answering
		h.answering = s
		defer func() { h.answering = answering }()
		return nil, steps(call)
	}
}
