package script

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/WendellAdriel/pico/internal/php"
	"github.com/WendellAdriel/pico/internal/resolve"
)

// InstallerSettings are a Composer\Installer's settings, in its property names. Pico sends the settings of
// the install it runs, and a plugin that runs another install sends its own back.
type InstallerSettings struct {
	DevMode               bool     `json:"devMode"`
	DryRun                bool     `json:"dryRun"`
	DownloadOnly          bool     `json:"downloadOnly"`
	Verbose               bool     `json:"verbose"`
	PreferSource          bool     `json:"preferSource"`
	PreferDist            bool     `json:"preferDist"`
	DumpAutoloader        bool     `json:"dumpAutoloader"`
	OptimizeAutoloader    bool     `json:"optimizeAutoloader"`
	ClassMapAuthoritative bool     `json:"classMapAuthoritative"`
	ApcuAutoloader        bool     `json:"apcuAutoloader"`
	ApcuAutoloaderPrefix  *string  `json:"apcuAutoloaderPrefix"`
	StrictPsrAutoloader   bool     `json:"strictPsrAutoloader"`
	RunScripts            bool     `json:"runScripts"`
	Update                bool     `json:"update"`
	Install               bool     `json:"install"`
	UpdateMirrors         bool     `json:"updateMirrors"`
	UpdateAllowList       []string `json:"updateAllowList"`
	// UpdateAllowTransitiveDependencies is one of resolve.UpdateOnlyListed and its siblings.
	UpdateAllowTransitiveDependencies int    `json:"updateAllowTransitiveDependencies"`
	PreferStable                      bool   `json:"preferStable"`
	PreferLowest                      bool   `json:"preferLowest"`
	MinimalUpdate                     bool   `json:"minimalUpdate"`
	WriteLock                         *bool  `json:"writeLock,omitempty"`
	ExecuteOperations                 *bool  `json:"executeOperations,omitempty"`
	Audit                             bool   `json:"audit"`
	ErrorOnAudit                      bool   `json:"errorOnAudit"`
	AuditFormat                       string `json:"auditFormat"`
	// IgnorePlatformReqs is true, false or the list of requirements to ignore.
	IgnorePlatformReqs any `json:"ignorePlatformReqs"`
	// Policy is the variant of the config's policy the install uses: config, noBlocking or noCooldown.
	Policy string `json:"policy"`

	// A plugin's install also sends these, which Pico's own install leaves at Composer's defaults.
	TemporaryConstraints      json.RawMessage  `json:"temporaryConstraints,omitempty"`
	IgnoredTypes              []string         `json:"ignoredTypes,omitempty"`
	AllowedTypes              []string         `json:"allowedTypes,omitempty"`
	AdditionalFixedRepository *FixedRepository `json:"additionalFixedRepository,omitempty"`
	// Config holds the settings of the plugin's own Config, or is null for the project's.
	Config          json.RawMessage `json:"config,omitempty"`
	PluginsDisabled bool            `json:"pluginsDisabled,omitempty"`
}

// FixedRepository is the repository a plugin gave setAdditionalFixedRepository, as its packages in order.
type FixedRepository struct {
	Installed bool `json:"installed"`
	Packages  []struct {
		Dump json.RawMessage `json:"dump"`
		// Hidden is a package only an alias points at; adding the alias adds it, as addPackage does.
		Hidden bool `json:"hidden"`
		// AliasOf is the place of the aliased package, for an alias.
		AliasOf       *int   `json:"aliasOf"`
		Version       string `json:"version"`
		PrettyVersion string `json:"prettyVersion"`
	} `json:"packages"`
}

// NestedInstall runs the install a plugin started and returns its exit code.
type NestedInstall func(InstallerSettings) (int, error)

// BeginInstall puts a Composer\Installer with these settings on the PHP call stack until EndInstall, as
// Composer's own is while it installs. A host that starts later gets it once it boots.
func (h *Host) BeginInstall(d *Dispatcher, settings InstallerSettings) error {
	h.installing = &settings
	if h.bridge == nil {
		return nil
	}
	return h.call(d.context(), "installer.begin", map[string]any{"settings": settings}, nil)
}

// EndInstall takes the install's Composer\Installer off the PHP call stack.
func (h *Host) EndInstall(d *Dispatcher) error {
	if h.installing == nil {
		return nil
	}
	h.installing = nil
	if h.bridge == nil {
		return nil
	}
	return h.call(d.context(), "installer.end", nil, nil)
}

// InstallSwitches reports which outputs of the install BeginInstall began plugins left on.
func (h *Host) InstallSwitches(d *Dispatcher) (resolve.Switches, error) {
	switches := resolve.Switches{Audit: true, Suggest: true}
	if h.installing == nil || h.bridge == nil {
		return switches, nil
	}
	err := h.call(d.context(), "installer.switches", nil, &switches)
	return switches, err
}

// runInstall answers a plugin's Installer::run with the install NestedInstall runs.
func (h *Host) runInstall(_ context.Context, s *php.Session, params json.RawMessage) (any, error) {
	var settings InstallerSettings
	if err := json.Unmarshal(params, &settings); err != nil {
		return nil, err
	}
	if h.NestedInstall == nil {
		return nil, errors.New("a plugin started an install, which Pico runs only during its own commands")
	}
	answering := h.answering
	h.answering = s
	defer func() { h.answering = answering }()
	code, err := h.NestedInstall(settings)
	return map[string]int{"code": code}, err
}
