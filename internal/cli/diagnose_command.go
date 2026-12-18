package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/configvalidator"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/jsonfile"
	"github.com/WendellAdriel/pico/internal/jsonschema"
	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpinstall"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/project"
	"github.com/WendellAdriel/pico/internal/release"
	"github.com/WendellAdriel/pico/internal/repository"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/transport"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// minFreeSpace is the free space below which a disk counts as full, as DiagnoseCommand::checkDiskSpace has it.
const minFreeSpace = 1024 * 1024

// checkResult is what a diagnose check returns: OK, or messages in Composer's markup whose <error> and
// <warning> tags decide the outcome.
type checkResult struct {
	ok       bool
	messages []string
}

var checkOK = checkResult{ok: true}

// outputResult's tags and outcome lines, which plain output keeps as Composer prints them.
const (
	composerErrorTag   = "<error>"
	composerWarningTag = "<warning>"
	composerFail       = "<error>FAIL</error>"
	composerWarning    = "<warning>WARNING</warning>"
)

func composerResult(messages ...string) checkResult {
	return checkResult{messages: messages}
}

// composerException is an exception as outputResult prints it, with the class Composer would name.
func composerException(err error) checkResult {
	class := `RuntimeException`
	if errors.As(err, new(*transport.TransportError)) {
		class = `Composer\Downloader\TransportException`
	}
	return composerResult("<error>[" + class + "] " + err.Error() + "</error>")
}

// diagnosis runs DiagnoseCommand's checks and keeps its exit code.
type diagnosis struct {
	c        *Context
	io       *ui.IO
	pico     bool
	config   *composerconfig.Config
	http     *transport.Downloader
	exitCode int
	warnings int
	failures int
	passed   int
	// view draws the checks in Pico's design, in one panel per area: area is the one rows go to now.
	view  *reportView
	area  string
	areas []reportSection
}

// runDiagnose is DiagnoseCommand::execute: Pico's version, PHP, the project files, the platform, git, the
// network and the disks, each reported as it finishes. It exits with 1 after a warning and 2 after a failure.
func runDiagnose(c *Context) error {
	io := c.IO
	io.Wording = PicoWording
	var view *reportView
	if drawsReports(io) {
		view = startReport(c, "diagnose", "")
	}
	facts := c.platformProbe()
	p, err := c.loadProject("diagnose", false, facts)
	if err != nil && !projectOptional(c, err) {
		return err
	}
	var config *composerconfig.Config
	if p != nil {
		if err := c.commandEvent(p); err != nil {
			return err
		}
		config = p.Config
	} else if config, err = c.createConfig(getwd(c.Env)); err != nil {
		return err
	}
	insecure := phpjson.NewArray()
	insecure.SetString("secure-http", false)
	settings := phpjson.NewArray()
	settings.SetString("config", insecure)
	if err := config.Merge(settings, composerconfig.SourceCommand); err != nil {
		return err
	}
	http, err := project.NewHTTP(config, io, c.Env.Getenv, "diagnose")
	if err != nil {
		return err
	}
	// Composer warns about packagist over http once, silently, before its own http check.
	http.MarkWarned("repo.packagist.org")
	d := &diagnosis{c: c, io: io, pico: view != nil, config: config, http: http, view: view, area: "Runtime"}
	if release.ValidVersion("v" + c.App.version) {
		d.check("Checking Pico version: ", "Pico version", d.checkVersion)
	}
	d.info(fmt.Sprintf("Pico version: <comment>%s</comment>", c.App.version), "Pico", c.App.version)
	if err := d.php(p, facts); err != nil {
		return err
	}
	if p != nil {
		plugins, err := p.RegisteredPlugins()
		if err != nil {
			return err
		}
		active := strings.Join(plugins, ", ")
		if d.pico && active == "" {
			active = "none"
		}
		d.info("Active plugins: "+strings.Join(plugins, ", "), "Plugins", active)
		d.area = "Project"
		manifest := ui.ManifestName()
		d.check("Checking composer.json: ", manifest, d.checkComposerSchema)
		// Composer's isLocked means composer.lock exists, which a pico.lock project may not have.
		if lockFile, err := d.lockPath(); err == nil && fsutil.IsFile(lockFile) {
			d.check("Checking composer.lock: ", "composer.lock", d.checkLockSchema)
		}
	}
	d.check("Checking platform settings: ", "Platform settings", func() checkResult { return d.checkPlatform() })
	d.area = "Git and network"
	d.check("Checking git settings: ", "Git", d.checkGit)
	d.check("Checking http connectivity to packagist: ", "packagist.org over http", func() checkResult { return d.checkHTTP("http") })
	d.check("Checking https connectivity to packagist: ", "packagist.org over https", func() checkResult { return d.checkHTTP("https") })
	if err := d.repositories(); err != nil {
		return err
	}
	d.proxies()
	d.github()
	d.area = "Storage"
	d.check("Checking disk free space: ", "Disk space", d.checkDiskSpace)
	d.check("Checking store directory: ", "Store", d.checkStore)
	d.summary()
	if d.exitCode > 0 {
		return &ExitError{Code: d.exitCode}
	}
	return nil
}

// info prints a line that is not a check: Composer's text, or a row in Pico's design.
func (d *diagnosis) info(text, title, detail string) {
	if !d.pico {
		d.io.Write(text)
		return
	}
	d.row("<pico-muted>·</pico-muted>", title, []string{ui.Escape(detail)})
}

// check prints label, runs the check and prints its outcome, as outputResult does.
func (d *diagnosis) check(label, title string, run func() checkResult) {
	if !d.pico {
		d.io.WriteRaw(label)
	}
	d.output(title, run())
}

// output is outputResult: OK, or FAIL or WARNING by the messages' tags, then the messages.
func (d *diagnosis) output(title string, result checkResult) {
	failed, warned := false, false
	if !result.ok {
		failed = len(result.messages) == 0
		for _, message := range result.messages {
			switch {
			case strings.Contains(message, composerErrorTag):
				failed = true
			case strings.Contains(message, composerWarningTag):
				warned = true
			}
		}
	}
	switch {
	case failed:
		d.exitCode = max(d.exitCode, 2)
		d.failures++
	case warned:
		d.exitCode = max(d.exitCode, 1)
		d.warnings++
	}
	if d.pico {
		d.drawResult(title, result, failed, warned)
		return
	}
	switch {
	case result.ok:
		d.io.Write("<info>OK</info>")
		return
	case failed:
		d.io.Write(composerFail)
	case warned:
		d.io.Write(composerWarning)
	}
	for _, message := range result.messages {
		d.io.Write(strings.TrimSpace(message))
	}
}

// drawResult is a check's row in Pico's design: a mark for the outcome, then the messages muted.
func (d *diagnosis) drawResult(title string, result checkResult, failed, warned bool) {
	mark := "<pico-success>" + checkMark(d.io) + "</pico-success>"
	if !result.ok && !strings.Contains(strings.Join(result.messages, ""), "<info>") {
		mark = "<pico-warning>!</pico-warning>"
	}
	var details []string
	for _, message := range result.messages {
		for line := range strings.SplitSeq(strings.TrimSpace(message), "\n") {
			text := strings.TrimSpace(ui.Format(line, false))
			switch {
			case strings.HasPrefix(text, "OK "):
				text = strings.TrimPrefix(text, "OK ")
			case text == "OK":
				continue
			case strings.HasPrefix(text, "SKIP "):
				mark, text = "<pico-muted>-</pico-muted>", "Skipped: "+strings.TrimPrefix(text, "SKIP ")
				if strings.Contains(text, "COMPOSER_DISABLE_NETWORK") {
					text = "Skipped: COMPOSER_DISABLE_NETWORK is set"
				}
			}
			if text != "" {
				details = append(details, ui.Escape(PicoWording(text)))
			}
		}
	}
	switch {
	case failed:
		mark = "<pico-danger>" + failMark(d.io) + "</pico-danger>"
	case warned:
		mark = "<pico-warning>!</pico-warning>"
	}
	if strings.HasPrefix(mark, "<pico-success>") {
		d.passed++
	}
	d.row(mark, title, details)
}

// row adds a check's rows to the current area's panel: a mark, the title and the first detail, then each
// further detail under the first.
func (d *diagnosis) row(mark, title string, details []string) {
	if len(details) > 1 {
		for i, detail := range details {
			details[i] = "• " + detail
		}
	}
	row := reportRow{cells: []string{mark, "<pico-name>" + ui.Escape(title) + "</pico-name>"}, wrap: true}
	if len(details) > 0 {
		row.cells = append(row.cells, "<pico-muted>"+details[0]+"</pico-muted>")
	}
	rows := []reportRow{row}
	for _, detail := range details[min(1, len(details)):] {
		rows = append(rows, reportRow{cells: []string{"", "", "<pico-muted>" + detail + "</pico-muted>"}, wrap: true})
	}
	if n := len(d.areas); n > 0 && d.areas[n-1].title == d.area {
		d.areas[n-1].rows = append(d.areas[n-1].rows, rows...)
		return
	}
	d.areas = append(d.areas, reportSection{title: d.area, rows: rows})
}

// summary ends Pico's design: the panels, then how many checks passed, warned and failed.
func (d *diagnosis) summary() {
	if !d.pico {
		return
	}
	d.view.sections = d.areas
	d.view.addSummary("<pico-success>" + ui.Count(d.passed, "check") + " passed</pico-success>")
	if d.warnings > 0 {
		d.view.addSummary("<pico-warning>" + ui.Count(d.warnings, "warning") + "</pico-warning>")
	}
	if d.failures > 0 {
		d.view.addSummary("<pico-danger>" + ui.Count(d.failures, "failure") + "</pico-danger>")
	}
	d.view.flush()
}

// networkCheck is checkConnectivityAndComposerNetworkHttpEnablement: a skip when the network is off.
func (d *diagnosis) networkCheck() (checkResult, bool) {
	if disabled, _ := d.c.Env.Getenv("COMPOSER_DISABLE_NETWORK"); phpTruthy(disabled) {
		return composerResult("<info>SKIP</> <comment>Network is disabled by COMPOSER_DISABLE_NETWORK.</>"), false
	}
	return checkResult{}, true
}

// checkVersion compares Pico's version with the latest GitHub release.
func (d *diagnosis) checkVersion() checkResult {
	if skip, ok := d.networkCheck(); !ok {
		return skip
	}
	response, err := d.http.Get(d.c.Ctx, "https://api.github.com/repos/"+release.Repository+"/releases/latest", transport.Options{NoAuthRetry: true})
	if err != nil {
		return composerException(err)
	}
	var latest struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(response.Body, &latest); err != nil || !release.ValidVersion(latest.TagName) {
		return composerException(errors.New("Could not read the latest Pico release from GitHub"))
	}
	current := "v" + d.c.App.version
	if release.Compare(current, latest.TagName) < 0 {
		return composerResult(fmt.Sprintf("<comment>You are not running the latest stable version, run `pico self-update` to update (%s => %s)</comment>",
			d.c.App.version, strings.TrimPrefix(latest.TagName, "v")))
	}
	return checkOK
}

// php prints the platform's PHP version, then checks the PHP that runs scripts and plugins.
func (d *diagnosis) php(p *project.Project, facts func() (*platform.Facts, error)) error {
	probed, err := facts()
	if err != nil {
		return err
	}
	overrides, err := d.config.Get("platform", 0)
	if err != nil {
		return err
	}
	overridden, _ := overrides.(*phpjson.Array)
	phpVersion := "not found"
	if pkg, err := platformPHP(probed, overridden); err != nil {
		return err
	} else if pkg != nil {
		phpVersion = pkg.PrettyVersion()
		if description := pkg.Data().Description; description != nil && strings.Contains(*description, "overridden") {
			phpVersion += " - " + *description
		}
	}
	d.info(fmt.Sprintf("PHP version: <comment>%s</comment>", phpVersion), "PHP version", phpVersion)
	d.check("Checking PHP for scripts and plugins: ", "PHP for scripts and plugins", func() checkResult {
		binary := platform.FindPHP(d.c.Env.Getenv)
		if binary == "" || probed == nil {
			return composerResult("<warning>No PHP was found, so scripts and plugins can't run. Install PHP or point PHP_BINARY at it.</warning>")
		}
		real, err := platformPHP(probed, nil)
		if err != nil || real == nil {
			return composerException(fmt.Errorf("%s did not report its version", binary))
		}
		return composerResult(fmt.Sprintf("<info>OK</> <comment>PHP %s at %s</>", real.PrettyVersion(), binary) + d.phpSource())
	})
	return nil
}

// phpSource says what chose a PHP Pico installed, such as ", chosen by pico.config.yaml". It is empty
// for a PHP Pico did not install, so that output stays as before.
func (d *diagnosis) phpSource() string {
	m, err := phpinstall.Local(d.c.Env.Getenv)
	if err != nil {
		return ""
	}
	r, err := m.Resolve(getwd(d.c.Env), phpinstall.ShimDir(d.c.Env.Getenv), d.c.Env.Getenv)
	if err != nil || !r.Managed() {
		return ""
	}
	source := filepath.Base(r.File)
	if r.Source == phpinstall.FromGlobal {
		source = "pico php use"
	}
	return ui.Escape(", " + r.Set + " set, chosen by " + source)
}

// platformPHP is the php package of the platform the facts and overrides describe, nil without one.
func platformPHP(facts *platform.Facts, overrides *phpjson.Array) (packages.Interface, error) {
	repo, err := platform.New(facts, overrides)
	if err != nil {
		return nil, err
	}
	platformRepo, err := repository.NewPlatform(repo)
	if err != nil {
		return nil, err
	}
	found, err := platformRepo.FindPackages("php", nil)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return found[0], nil
}

// checkComposerSchema is ConfigValidator::validate's errors and warnings for composer.json.
func (d *diagnosis) checkComposerSchema() checkResult {
	file, err := composerconfig.ComposerFile(composerconfig.Env(d.c.Env.Getenv))
	if err != nil {
		return composerException(err)
	}
	result, err := configvalidator.Validate(file, packages.CheckAll, true)
	if err != nil {
		return composerException(err)
	}
	if len(result.Errors) == 0 && len(result.Warnings) == 0 {
		return checkOK
	}
	var output strings.Builder
	for _, message := range result.Errors {
		output.WriteString(composerTagged("error", message) + "\n")
	}
	for _, message := range result.Warnings {
		output.WriteString(composerTagged("warning", message) + "\n")
	}
	return composerResult(strings.TrimRight(output.String(), phpjson.TrimSet))
}

// lockPath is the lock file next to composer.json, or the file COMPOSER names.
func (d *diagnosis) lockPath() (string, error) {
	file, err := composerconfig.ComposerFile(composerconfig.Env(d.c.Env.Getenv))
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(file, ".json") + ".lock", nil
}

// checkLockSchema validates composer.lock against Composer's lock schema.
func (d *diagnosis) checkLockSchema() checkResult {
	path, err := d.lockPath()
	if err != nil {
		return composerException(err)
	}
	lockFile := jsonfile.New(path)
	err = lockFile.ValidateSchema(jsonschema.Lock)
	var invalid *jsonfile.ValidationError
	if errors.As(err, &invalid) {
		var output strings.Builder
		for _, message := range invalid.Errors {
			output.WriteString(composerTagged("error", message) + "\n")
		}
		return composerResult(strings.TrimSpace(output.String()))
	}
	if err != nil {
		return composerException(err)
	}
	return checkOK
}

// checkGit is checkGit: git's color.ui setting and version.
func (d *diagnosis) checkGit() checkResult {
	git := gitutil.New(d.c.Ctx, environOf(d.c.Env))
	if out, _, _ := git.Run(d.c.Ctx, "", "git", "config", "color.ui"); strings.ToLower(strings.TrimSpace(out)) == "always" {
		return composerResult(`<comment>Your git color.ui setting is set to always, this is known to create issues. Use "git config --global color.ui true" to set it correctly.</comment>`)
	}
	if git.Version == "" {
		return composerResult("<comment>No git process found</>")
	}
	if version.VersionCompare("2.24.0", git.Version, ">") {
		return composerResult("<warning>Your git version (" + git.Version + ") is too old and possibly will cause issues. Please upgrade to git 2.24 or above</>")
	}
	return composerResult("<info>OK</> <comment>git version " + git.Version + "</>")
}

// composerTLSWarning is the warning disable-tls adds to an https check.
const composerTLSWarning = "<warning>Composer is configured to disable SSL/TLS protection. This will leave remote HTTPS requests vulnerable to Man-In-The-Middle attacks.</warning>"

// checkHTTP is checkHttp: packages.json from repo.packagist.org over proto.
func (d *diagnosis) checkHTTP(proto string) checkResult {
	return d.checkURL(proto+"://repo.packagist.org/packages.json", proto == "https")
}

// checkURL fetches url and reports the failure with its hints, plus the disable-tls warning for https.
func (d *diagnosis) checkURL(url string, secure bool) checkResult {
	if skip, ok := d.networkCheck(); !ok {
		return skip
	}
	var messages []string
	if _, err := d.http.Get(d.c.Ctx, url, transport.Options{}); err != nil {
		messages = append(messages, d.exceptionHints(err)...)
		messages = append(messages, composerException(err).messages...)
	}
	if secure && d.tlsDisabled() {
		messages = append(messages, composerTLSWarning)
	}
	if len(messages) > 0 {
		return composerResult(messages...)
	}
	return checkOK
}

func (d *diagnosis) tlsDisabled() bool {
	value, _ := d.config.Get("disable-tls", 0)
	return value == true
}

// exceptionHints is HttpDownloader::getExceptionHints: a DNS failure is told apart from being offline.
func (d *diagnosis) exceptionHints(err error) []string {
	var failed *transport.TransportError
	if !errors.As(err, &failed) || !strings.Contains(failed.Message, "Resolving timed out") && !strings.Contains(failed.Message, "Could not resolve host") {
		return nil
	}
	if online(d.c.Ctx) {
		return []string{composerTagged("error", "The following exception probably indicates you have misconfigured DNS resolver(s)")}
	}
	return []string{composerTagged("error", "The following exception probably indicates you are offline or have misconfigured DNS resolver(s)")}
}

// repositories checks each composer repository with an http URL other than packagist.org's.
func (d *diagnosis) repositories() error {
	repos := d.config.Repositories()
	if repos == nil {
		return nil
	}
	for _, value := range repos.Values() {
		repo, ok := value.(*phpjson.Array)
		if !ok {
			continue
		}
		kind, _ := repo.GetString("type")
		url, hasURL := repo.GetString("url")
		if kind != "composer" || !hasURL || url == nil {
			continue
		}
		composerRepo, err := repository.NewComposer(d.c.Ctx, repo, transport.TerminalIO{IO: d.io}, d.config, d.http)
		if err != nil {
			return err
		}
		packagesURL := composerRepo.PackagesJSONURL()
		if !strings.HasPrefix(packagesURL, "http") || strings.HasPrefix(packagesURL, "https://repo.packagist.org") {
			continue
		}
		label := phpjson.ToString(url)
		d.check("Checking connectivity to "+label+": ", label, func() checkResult {
			return d.checkURL(packagesURL, strings.HasPrefix(packagesURL, "https://"))
		})
	}
	return nil
}

// proxies checks the proxy each protocol uses for repo.packagist.org.
func (d *diagnosis) proxies() {
	protos := []string{"http", "https"}
	if d.tlsDisabled() {
		protos = []string{"http"}
	}
	proxies := transport.NewProxies(func(name string) string { return envValue(d.c.Env, name) })
	for _, proto := range protos {
		proxy, err := proxies.For(proto + "://repo.packagist.org")
		if err != nil {
			d.check("Checking HTTP proxy: ", "Proxy", func() checkResult {
				if skip, ok := d.networkCheck(); !ok {
					return skip
				}
				return composerException(err)
			})
			return
		}
		if proxy == nil {
			continue
		}
		kind := "HTTP"
		if proxy.URL != nil && proxy.URL.Scheme == "https" {
			kind = "HTTPS"
		}
		d.check("Checking "+kind+" proxy with "+proto+": ", kind+" proxy for "+proto, func() checkResult { return d.checkProxy(proxy, proto) })
	}
}

// checkProxy is checkHttpProxy: packages.json through the proxy, unless no_proxy excludes packagist.
func (d *diagnosis) checkProxy(proxy *transport.Proxy, proto string) checkResult {
	if skip, ok := d.networkCheck(); !ok {
		return skip
	}
	if proxy.URL == nil {
		return composerResult("<info>SKIP</> <comment>Because repo.packagist.org is " + proxy.Status + "</>")
	}
	response, err := d.http.Get(d.c.Ctx, proto+"://repo.packagist.org/packages.json", transport.Options{})
	if err != nil {
		return composerException(err)
	}
	var root struct {
		ProviderIncludes map[string]struct {
			SHA256 string `json:"sha256"`
		} `json:"provider-includes"`
	}
	if json.Unmarshal(response.Body, &root) == nil {
		for path, include := range root.ProviderIncludes {
			provider, err := d.http.Get(d.c.Ctx, proto+"://repo.packagist.org/"+strings.ReplaceAll(path, "%hash%", include.SHA256), transport.Options{})
			if err != nil {
				return composerException(err)
			}
			if sha256Hex(provider.Body) != include.SHA256 {
				return composerResult("<warning>It seems that your proxy (" + proxy.Status + ") is modifying " + proto + " traffic on the fly</>")
			}
			break
		}
	}
	return composerResult("<info>OK</> <comment>" + proxy.Status + "</>")
}

// github checks each github-oauth token, or github.com's rate limit without one.
func (d *diagnosis) github() {
	tokens, _ := d.config.Get("github-oauth", 0)
	if oauth, ok := tokens.(*phpjson.Array); ok && oauth.Len() > 0 {
		for _, key := range oauth.Keys() {
			domain := key.String()
			token, _ := oauth.Get(key)
			d.check("Checking "+domain+" oauth access: ", domain+" token", func() checkResult {
				return d.checkGithubOauth(domain, phpjson.ToString(token))
			})
		}
		return
	}
	label, title := "Checking github.com rate limit: ", "github.com rate limit"
	if !d.pico {
		d.io.WriteRaw(label)
	}
	if skip, ok := d.networkCheck(); !ok {
		d.output(title, skip)
		return
	}
	response, err := d.http.Get(d.c.Ctx, "https://api.github.com/rate_limit", transport.Options{NoAuthRetry: true})
	if err != nil {
		var failed *transport.TransportError
		if errors.As(err, &failed) && failed.StatusCode == 401 {
			d.output(title, composerResult(`<comment>The oauth token for github.com seems invalid, run "composer config --global --unset github-oauth.github.com" to remove it</comment>`))
			return
		}
		d.output(title, composerException(err))
		return
	}
	var rate struct {
		Resources struct {
			Core struct {
				Limit     int `json:"limit"`
				Remaining int `json:"remaining"`
			} `json:"core"`
		} `json:"resources"`
	}
	if err := json.Unmarshal(response.Body, &rate); err != nil {
		d.output(title, composerException(err))
		return
	}
	core := rate.Resources.Core
	if core.Remaining >= 10 {
		d.output(title, checkOK)
		return
	}
	// The low-limit warning does not change the exit code, as in Composer.
	if d.pico {
		d.row("<pico-warning>!</pico-warning>", title, []string{fmt.Sprintf("%d of %d GitHub API requests left. A GitHub token raises the limit.", core.Remaining, core.Limit)})
		return
	}
	d.io.Write(composerWarning)
	d.io.Write(fmt.Sprintf("<comment>GitHub has a rate limit on their API. You currently have <options=bold>%d</options=bold> out of <options=bold>%d</options=bold> requests left.\n"+
		"See https://developer.github.com/v3/#rate-limiting and also\n"+
		"    https://getcomposer.org/doc/articles/troubleshooting.md#api-rate-limit-and-oauth-tokens</comment>", core.Remaining, core.Limit))
}

// checkGithubOauth is checkGithubOauth: the API answers with the token, and the token's expiry.
func (d *diagnosis) checkGithubOauth(domain, token string) checkResult {
	if skip, ok := d.networkCheck(); !ok {
		return skip
	}
	password := "x-oauth-basic" // #nosec G101 -- the fixed password GitHub takes with a token.
	d.http.Auth().Set(domain, token, &password)
	url := "https://" + domain + "/api/v3/"
	if domain == "github.com" {
		url = "https://api.github.com/"
	}
	response, err := d.http.Get(d.c.Ctx, url, transport.Options{NoAuthRetry: true})
	if err != nil {
		var failed *transport.TransportError
		if errors.As(err, &failed) && failed.StatusCode == 401 {
			return composerResult(`<comment>The oauth token for ` + domain + ` seems invalid, run "composer config --global --unset github-oauth.` + domain + `" to remove it</comment>`)
		}
		return composerException(err)
	}
	if expiration, ok := response.Header("github-authentication-token-expiration"); ok {
		return composerResult("<info>OK</> <comment>expires on " + expiration + "</>")
	}
	return composerResult("<info>OK</> <comment>does not expire</>")
}

// checkDiskSpace is checkDiskSpace: COMPOSER_HOME's disk, then vendor-dir's, must have 1 MiB free.
func (d *diagnosis) checkDiskSpace() checkResult {
	for _, key := range []string{"home", "vendor-dir"} {
		value, err := d.config.Get(key, 0)
		if err != nil {
			return composerException(err)
		}
		dir := phpjson.ToString(value)
		if free, ok := fsutil.FreeSpace(dir); ok && free < minFreeSpace {
			return composerResult("<error>The disk hosting " + dir + " is full</error>")
		}
	}
	return checkOK
}

// checkStore checks that Pico can write to its store and that the store's disk has room.
func (d *diagnosis) checkStore() checkResult {
	dir, err := store.DefaultDir(d.c.Env.Getenv)
	if err != nil {
		return composerResult("<error>" + err.Error() + "</error>")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil { // #nosec G301 -- the store is shared with the user's tools.
		return composerResult("<error>Pico cannot create its store at " + dir + ": " + err.Error() + "</error>")
	}
	probe, err := os.CreateTemp(dir, ".diagnose-*")
	if err != nil {
		return composerResult("<error>Pico cannot write to its store at " + dir + "</error>")
	}
	_ = probe.Close()
	_ = os.Remove(probe.Name())
	free, ok := fsutil.FreeSpace(dir)
	if ok && free < minFreeSpace {
		return composerResult("<error>The disk hosting " + dir + " is full</error>")
	}
	if !ok {
		return composerResult("<info>OK</> <comment>" + dir + "</>")
	}
	shown := dir
	if d.pico {
		shown = shortPath(d.c, dir)
	}
	return composerResult(fmt.Sprintf("<info>OK</> <comment>%s, %s free</>", ui.Escape(shown), diskSize(int64(min(free, math.MaxInt64)))))
}

// platformFactsScript reports what checkPlatform reads from PHP, as JSON.
const platformFactsScript = `$ini = function ($name) { return (bool) filter_var(ini_get($name), FILTER_VALIDATE_BOOLEAN); };
$configure = '';
ob_start();
phpinfo(INFO_GENERAL);
$info = ob_get_clean();
if (is_string($info) && preg_match('{Configure Command(?: *</td><td class="v">| *=> *)(.*?)(?:</td>|$)}m', $info, $m)) {
    $configure = $m[1];
}
$xdebug = extension_loaded('xdebug');
if ($xdebug && function_exists('xdebug_info') && version_compare((string) phpversion('xdebug'), '3.1', '>=')) {
    $xdebug = xdebug_info('mode') !== array();
}
$paths = array((string) php_ini_loaded_file());
$scanned = php_ini_scanned_files();
if ($scanned) {
    $paths = array_merge($paths, array_map('trim', explode(',', trim($scanned))));
}
echo json_encode(array(
    'json' => function_exists('json_decode'),
    'phar' => extension_loaded('Phar'),
    'filter' => extension_loaded('filter'),
    'hash' => extension_loaded('hash'),
    'iconvOrMbstring' => extension_loaded('iconv') || extension_loaded('mbstring'),
    'allowUrlFopen' => $ini('allow_url_fopen'),
    'ioncube' => extension_loaded('ionCube Loader') && ioncube_loader_iversion() < 40009 ? ioncube_loader_version() : null,
    'phpVersion' => PHP_VERSION,
    'phpVersionId' => PHP_VERSION_ID,
    'openssl' => extension_loaded('openssl'),
    'opensslOld' => extension_loaded('openssl') && OPENSSL_VERSION_NUMBER < 0x1000100f,
    'opensslText' => defined('OPENSSL_VERSION_TEXT') ? OPENSSL_VERSION_TEXT : '',
    'apcCli' => !defined('HHVM_VERSION') && !extension_loaded('apcu') && $ini('apc.enable_cli'),
    'zlib' => extension_loaded('zlib'),
    'configure' => $configure,
    'xdebugProfile' => $ini('xdebug.profiler_enabled'),
    'xdebugLoaded' => $xdebug,
    'windows' => defined('PHP_WINDOWS_VERSION_BUILD'),
    'uopz' => extension_loaded('uopz') && !($ini('uopz.disable') || $ini('uopz.exit')),
    'iniFiles' => $paths,
));`

// phpPlatformFacts is what checkPlatform reads from the PHP that runs scripts and plugins.
type phpPlatformFacts struct {
	JSON            bool     `json:"json"`
	Phar            bool     `json:"phar"`
	Filter          bool     `json:"filter"`
	Hash            bool     `json:"hash"`
	IconvOrMbstring bool     `json:"iconvOrMbstring"`
	AllowURLFopen   bool     `json:"allowUrlFopen"`
	Ioncube         *string  `json:"ioncube"`
	PHPVersion      string   `json:"phpVersion"`
	PHPVersionID    int      `json:"phpVersionId"`
	OpenSSL         bool     `json:"openssl"`
	OpenSSLOld      bool     `json:"opensslOld"`
	OpenSSLText     string   `json:"opensslText"`
	APCCli          bool     `json:"apcCli"`
	Zlib            bool     `json:"zlib"`
	Configure       string   `json:"configure"`
	XdebugProfile   bool     `json:"xdebugProfile"`
	XdebugLoaded    bool     `json:"xdebugLoaded"`
	Windows         bool     `json:"windows"`
	Uopz            bool     `json:"uopz"`
	IniFiles        []string `json:"iniFiles"`
}

// checkPlatform is checkPlatform, run against the PHP Pico uses for scripts and plugins.
func (d *diagnosis) checkPlatform() checkResult {
	binary := platform.FindPHP(d.c.Env.Getenv)
	if binary == "" {
		return composerResult("<info>SKIP</> <comment>No PHP was found.</>")
	}
	// The plugin host runs with Xdebug off, as Composer restarts without it, so the check does too.
	args, environ := []string{"-r", platformFactsScript}, environOf(d.c.Env)
	if allow, _, _ := strings.Cut(envValue(d.c.Env, "COMPOSER_ALLOW_XDEBUG"), "|"); allow == "" || allow == "0" {
		args = append([]string{"-d", "xdebug.mode=off"}, args...)
		environ = append(environ, "XDEBUG_MODE=off")
	}
	cmd := exec.CommandContext(d.c.Ctx, binary, args...) // #nosec G204 -- the PHP Pico runs scripts with.
	cmd.Env = environ
	out, err := cmd.Output()
	if err != nil {
		return composerException(fmt.Errorf("%s failed: %w", binary, err))
	}
	var f phpPlatformFacts
	if err := json.Unmarshal(out, &f); err != nil {
		return composerException(fmt.Errorf("%s gave no platform facts", binary))
	}
	return platformResult(f, envValue(d.c.Env, "COMPOSER_IPRESOLVE"))
}

// platformResult words checkPlatform's errors and warnings as Composer does.
func platformResult(f phpPlatformFacts, ipresolve string) checkResult {
	var output strings.Builder
	out := func(text, style string) { output.WriteString("<" + style + ">" + text + "</" + style + ">\n") }
	iniMessage := false
	var errorTexts []string
	if !f.JSON {
		errorTexts = append(errorTexts, "\nThe json extension is missing.\nInstall it or recompile php without --disable-json")
	}
	if !f.Phar {
		errorTexts = append(errorTexts, "\nThe phar extension is missing.\nInstall it or recompile php without --disable-phar")
	}
	if !f.Filter {
		errorTexts = append(errorTexts, "\nThe filter extension is missing.\nInstall it or recompile php without --disable-filter")
	}
	if !f.Hash {
		errorTexts = append(errorTexts, "\nThe hash extension is missing.\nInstall it or recompile php without --disable-hash")
	}
	if !f.IconvOrMbstring {
		errorTexts = append(errorTexts, "\nThe iconv OR mbstring extension is required and both are missing.\nInstall either of them or recompile php without --disable-iconv")
	}
	if !f.AllowURLFopen {
		errorTexts = append(errorTexts, "\nThe allow_url_fopen setting is incorrect.\nAdd the following to the end of your `php.ini`:\n    allow_url_fopen = On")
		iniMessage = true
	}
	if f.Ioncube != nil {
		errorTexts = append(errorTexts, "\nYour ionCube Loader extension ("+*f.Ioncube+") is incompatible with Phar files.\n"+
			"Upgrade to ionCube 4.0.9 or higher or remove this line (path may be different) from your `php.ini` to disable it:\n"+
			"    zend_extension = /usr/lib/php5/20090626+lfs/ioncube_loader_lin_5.3.so")
		iniMessage = true
	}
	if f.PHPVersionID < 70205 {
		errorTexts = append(errorTexts, "\nYour PHP ("+f.PHPVersion+") is too old, you must upgrade to PHP 7.2.5 or higher.")
	}
	if !f.OpenSSL {
		errorTexts = append(errorTexts, "\nThe openssl extension is missing, which means that secure HTTPS transfers are impossible.\nIf possible you should enable it or recompile php with --with-openssl")
	}
	for _, text := range errorTexts {
		out(text, "error")
	}
	if len(errorTexts) > 0 {
		output.WriteString("\n")
	}

	var warningTexts []string
	if f.OpenSSLOld {
		opensslVersion := f.OpenSSLText
		if _, rest, ok := strings.Cut(f.OpenSSLText, " "); ok {
			if v, _, ok := strings.Cut(strings.TrimSpace(rest), " "); ok && v != "" {
				opensslVersion = v
			}
		}
		warningTexts = append(warningTexts, "The OpenSSL library ("+opensslVersion+") used by PHP does not support TLSv1.2 or TLSv1.1.\nIf possible you should upgrade OpenSSL to version 1.0.1 or above.")
	}
	if f.APCCli {
		warningTexts = append(warningTexts, "The apc.enable_cli setting is incorrect.\nAdd the following to the end of your `php.ini`:\n  apc.enable_cli = Off")
		iniMessage = true
	}
	if !f.Zlib {
		warningTexts = append(warningTexts, "The zlib extension is not loaded, this can slow down Composer a lot.\nIf possible, enable it or recompile php with --with-zlib\n")
		iniMessage = true
	}
	if strings.Contains(f.Configure, "--enable-sigchild") {
		warningTexts = append(warningTexts, "PHP was compiled with --enable-sigchild which can cause issues on some platforms.\nRecompile it without this flag if possible, see also:\n  https://bugs.php.net/bug.php?id=22999")
	}
	if strings.Contains(f.Configure, "--with-curlwrappers") {
		warningTexts = append(warningTexts, "PHP was compiled with --with-curlwrappers which will cause issues with HTTP authentication and GitHub.\n Recompile it without this flag if possible")
	}
	switch {
	case f.XdebugProfile:
		warningTexts = append(warningTexts, "The xdebug.profiler_enabled setting is enabled, this can slow down Composer a lot.\nAdd the following to the end of your `php.ini` to disable it:\n  xdebug.profiler_enabled = 0")
		iniMessage = true
	case f.XdebugLoaded:
		warningTexts = append(warningTexts, "The xdebug extension is loaded, this can slow down Composer a little.\n Disabling it when using Composer is recommended.")
	}
	if f.Windows && (version.VersionCompare(f.PHPVersion, "7.2.23", "<") || version.VersionCompare(f.PHPVersion, "7.3.0", ">=") && version.VersionCompare(f.PHPVersion, "7.3.10", "<")) {
		warningTexts = append(warningTexts, "The Windows OneDrive folder is not supported on PHP versions below 7.2.23 and 7.3.10.\nUpgrade your PHP ("+f.PHPVersion+") to use this location with Composer.\n")
	}
	if f.Uopz {
		warningTexts = append(warningTexts, "The uopz extension ignores exit calls and may not work with all Composer commands.\nDisabling it when using Composer is recommended.")
	}
	for _, text := range warningTexts {
		out(text, "comment")
	}
	if iniMessage {
		out("\n\n"+iniHelperMessage(f.IniFiles)+"\nIf you can not modify the ini file, you can also run `php -d option=value` to modify ini values on the fly. You can use -d multiple times.", "comment")
	}
	warned := len(warningTexts) > 0
	if ipresolve == "4" || ipresolve == "6" {
		warned = true
		out("The COMPOSER_IPRESOLVE env var is set to "+ipresolve+" which may result in network failures below.", "comment")
	}
	if !warned && len(errorTexts) == 0 {
		return checkOK
	}
	return composerResult(output.String())
}

// iniHelperMessage is IniHelper::getMessage.
func iniHelperMessage(paths []string) string {
	if len(paths) > 0 && paths[0] == "" {
		paths = paths[1:]
	}
	if len(paths) == 0 || paths[0] == "" {
		return "A php.ini file does not exist. You will have to create one."
	}
	if len(paths) > 1 {
		return "Your command-line PHP is using multiple ini files. Run `php --ini` to show them."
	}
	return "The php.ini used by your command-line PHP is: " + paths[0]
}

// online is the connectivity test getExceptionHints makes: whether 8.8.8.8 answers over https.
func online(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", "8.8.8.8:443")
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
