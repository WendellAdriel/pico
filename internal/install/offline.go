package install

import (
	"errors"
	"fmt"
	"strings"

	"github.com/WendellAdriel/pico/internal/download"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/resolve"
	"github.com/WendellAdriel/pico/internal/ui"
)

// MissingInput is something an offline install needs that this machine does not have.
type MissingInput struct {
	Name, Version string
	// Dev marks a package only require-dev needs, Patch a patch file the package gets.
	Dev, Patch bool
	Reason     string
}

// shown is the version column: the package's version, or "patch" for a patch file.
func (i MissingInput) shown() string {
	if i.Patch {
		return "patch"
	}
	return i.Version
}

// OfflineError stops an offline install before it changes anything, naming every missing input.
type OfflineError struct {
	Missing []MissingInput
}

func (e *OfflineError) Error() string {
	lines := []string{"Offline install is missing " + e.count() + ", nothing was changed:"}
	for _, input := range e.Missing {
		version := input.shown()
		if input.Dev {
			version += " (dev)"
		}
		lines = append(lines, "  - "+input.Name+" "+version+": "+input.Reason)
	}
	lines = append(lines, "Fetch them while online: pico install --frozen --download-only")
	return strings.Join(lines, "\n")
}

func (e *OfflineError) count() string {
	if len(e.Missing) == 1 {
		return "1 input"
	}
	return fmt.Sprintf("%d inputs", len(e.Missing))
}

// Notice is the error as a card on a terminal and as Error's lines elsewhere.
func (e *OfflineError) Notice() ui.Notice {
	nameWidth, versionWidth := 0, 0
	for _, input := range e.Missing {
		nameWidth, versionWidth = max(nameWidth, len(input.Name)), max(versionWidth, len(input.shown()))
	}
	body := []string{"Nothing was changed. These are not on this machine:", ui.Divider}
	for _, input := range e.Missing {
		reason := input.Reason
		if input.Dev {
			reason += " · dev"
		}
		body = append(body, "<pico-name>"+ui.Escape(input.Name)+"</pico-name>"+strings.Repeat(" ", nameWidth-len(input.Name)+2)+
			ui.Escape(input.shown())+strings.Repeat(" ", versionWidth-len(input.shown())+2)+"<pico-muted>"+ui.Escape(reason)+"</pico-muted>")
	}
	return ui.Failure(e.Error(), "Offline install is missing "+e.count(), body...).
		WithTry("<pico-name>pico install --frozen --download-only</pico-name> <pico-muted>while online</pico-muted>")
}

// MissingInputs lists what the operations need that is neither in the store, in a git mirror or
// checkout, nor a local path. It only reads, so an offline install can fail before changing anything.
func (m *Manager) MissingInputs(operations []resolve.Operation) []MissingInput {
	var missing []MissingInput
	for _, operation := range operations {
		pkg, sources, err := m.sourcesOf(operation)
		if err != nil {
			target, _ := targetOf(operation)
			missing = append(missing, MissingInput{Name: target.PrettyName(), Version: target.PrettyVersion(), Reason: err.Error()})
			continue
		}
		if pkg == nil {
			continue
		}
		reason := ""
		for _, source := range sources {
			pkg.Data().InstallationSource = &source
			if reason = m.missingReason(pkg); reason == "" {
				break
			}
		}
		if reason != "" {
			missing = append(missing, MissingInput{Name: pkg.PrettyName(), Version: pkg.PrettyVersion(), Reason: reason})
		}
	}
	return missing
}

// missingReason says why pkg cannot install from its installation source offline, "" when it can.
func (m *Manager) missingReason(pkg packages.Interface) string {
	kind := kindOf(pkg)
	if isSource(pkg) {
		if kind != "git" {
			return kind + " sources need the network"
		}
		if m.Git != nil && m.Git.HasReference(m.context(), sourceOf(pkg)) {
			return ""
		}
		return "the git mirror has no " + shortReference(sourceOf(pkg).Reference)
	}
	if kind == "path" || m.Store == nil || m.Dists == nil {
		return ""
	}
	_, _, err := m.Dists.Fetch(download.StoreOnly(m.context()), m.Store, distOf(pkg), m.integrityOf(pkg))
	if errors.Is(err, download.ErrNotStored) {
		return "not in the store"
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

// shortReference is a commit hash cut to seven characters, as git shows it.
func shortReference(reference string) string {
	if len(reference) == 40 {
		return reference[:7]
	}
	return reference
}
