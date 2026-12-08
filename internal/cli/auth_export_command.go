package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/authfile"
	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/manifestname"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
)

// authExportCommand writes the project's auth.json from pico.auth.yaml (kickoff decision 2), so Composer
// finds the credentials too. It never prints a secret.
var authExportCommand = Command{Name: "auth-export", Description: "Writes the project's auth.json from pico.auth.yaml, for Composer",
	Help: "The <info>auth-export</info> command writes the credentials in pico.auth.yaml to the project's auth.json, so Composer can " +
		"use them too. It adds auth.json to .gitignore and makes it readable by you only. Run it again after you change pico.auth.yaml:\n\n" +
		"  <info>%command.full_name%</info>",
	Run: runAuthExport}

func runAuthExport(c *Context) error {
	c.IO.Wording = PicoWording
	file, err := composerconfig.ComposerFile(composerconfig.Env(c.Env.Getenv))
	if err != nil {
		return err
	}
	dir := filepath.Dir(file)
	if absolute, err := filepath.Abs(dir); err == nil {
		dir = absolute
	}
	var view *reportView
	if drawsReports(c.IO) {
		view = startReport(c, "auth-export", authfile.FileName+" → auth.json")
	}
	data, err := os.ReadFile(filepath.Join(dir, authfile.FileName)) // #nosec G304 -- the project's credentials file.
	if errors.Is(err, fs.ErrNotExist) {
		missing := ui.Failure("<error>There is no "+authfile.FileName+" in "+dir+".</error>", "No "+authfile.FileName+" to export",
			"This project keeps its credentials in auth.json, which Composer already reads.")
		if fsutil.Exists(filepath.Join(dir, manifestname.DefaultYAML)) {
			missing = ui.Failure(missing.Composer, missing.Card.Title, "This project has no credentials yet, so there is nothing to write to auth.json.").
				WithTry("pico config http-basic.<host> <username> <password>")
		}
		ui.Report(c.IO, ui.Normal, missing)
		return &ExitError{Code: 1}
	}
	if err != nil {
		return err
	}
	auth, err := authfile.Read(data)
	if err != nil {
		return err
	}
	if dropped := droppedCredentials(dir, auth); len(dropped) > 0 {
		ui.Report(c.IO, ui.Normal, ui.Failure("<error>auth.json has credentials that "+authfile.FileName+" lacks: "+strings.Join(dropped, ", ")+".</error>",
			"auth.json has other credentials", ui.Escape("Writing auth.json would drop "+strings.Join(dropped, ", ")+". Move them into "+
				authfile.FileName+" first, or delete auth.json if you no longer need them.")))
		return &ExitError{Code: 1}
	}
	ignored, err := authfile.WriteExport(dir, auth)
	if err != nil {
		return err
	}
	rows := credentialRows(auth)
	if view == nil {
		c.IO.WriteError("<info>Wrote auth.json from " + authfile.FileName + " (" + ui.Count(len(rows), "credential") + ").</info>")
		if ignored {
			c.IO.WriteError("<info>Added auth.json to .gitignore.</info>")
		}
		return nil
	}
	if len(rows) > 0 {
		view.section("Credentials", rows)
	}
	view.card(ui.Card{Tone: ui.ToneSuccess, Title: "Wrote auth.json", Body: []string{
		"Composer can now authenticate in this project. auth.json is in .gitignore, and only you can read it (mode 0600).",
		"Pico keeps reading " + authfile.FileName + ". Run this again after you change it.",
	}})
	view.flush()
	return nil
}

// credentialRows are the host, the setting and what it holds, with every secret hidden.
func credentialRows(auth *phpjson.Array) []reportRow {
	var rows []reportRow
	for _, key := range auth.Keys() {
		setting := key.String()
		value, _ := auth.Get(key)
		hosts, ok := value.(*phpjson.Array)
		if !ok {
			continue
		}
		for _, host := range hosts.Keys() {
			credential, _ := hosts.Get(host)
			rows = append(rows, reportRow{cells: []string{"<pico-name>" + ui.Escape(host.String()) + "</pico-name>", setting,
				"<pico-muted>" + ui.Escape(credentialSummary(setting, credential)) + "</pico-muted>"}})
		}
	}
	return rows
}

// credentialSummary says what a credential holds without its secrets: user names and certificate paths
// show, passwords, tokens and headers do not.
func credentialSummary(setting string, credential any) string {
	object, _ := credential.(*phpjson.Array)
	field := func(name string) string {
		if object == nil {
			return ""
		}
		value, _ := object.GetString(name)
		return phpjson.ToString(value)
	}
	switch setting {
	case "http-basic":
		return "user " + field("username") + ", password hidden"
	case "forgejo-token":
		return "user " + field("username") + ", token hidden"
	case "gitlab-token":
		if object != nil {
			return "user " + field("username") + ", token hidden"
		}
	case "bitbucket-oauth":
		return "key and secret hidden"
	case "client-certificate":
		summary := "certificate " + field("local_cert")
		if field("passphrase") != "" {
			summary += ", passphrase hidden"
		}
		return summary
	case "custom-headers":
		if object != nil {
			return ui.Count(object.Len(), "header") + " hidden"
		}
	}
	return "token hidden"
}

// droppedCredentials are the credentials, as setting and host, that dir's auth.json holds and auth does
// not, which writing auth.json would lose.
func droppedCredentials(dir string, auth *phpjson.Array) []string {
	data, err := os.ReadFile(filepath.Join(dir, authfile.JSONName)) // #nosec G304 -- the project's auth.json.
	if err != nil {
		return nil
	}
	current, err := phpjson.Decode(data, false)
	existing, ok := current.(*phpjson.Array)
	if err != nil || !ok {
		return nil
	}
	var dropped []string
	for _, key := range existing.Keys() {
		value, _ := existing.Get(key)
		hosts, ok := value.(*phpjson.Array)
		if !ok {
			continue
		}
		for _, host := range hosts.Keys() {
			kept := false
			if exported, found := auth.GetString(key.String()); found {
				if exportedHosts, isObject := exported.(*phpjson.Array); isObject {
					_, kept = exportedHosts.GetString(host.String())
				}
			}
			if !kept {
				dropped = append(dropped, key.String()+" for "+host.String())
			}
		}
	}
	return dropped
}
