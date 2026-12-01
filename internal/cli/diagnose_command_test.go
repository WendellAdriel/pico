package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// diagnose keeps Composer's lines for the project, the network skips and the disk, swaps Composer's
// version for Pico's, adds the store check and exits with 1 after composer.json's warning.
func TestDiagnoseReportsTheProjectAndExitsOneAfterAWarning(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	writeFile(t, filepath.Join(dir, "composer.json"), []byte(`{"name": "acme/app", "version": "1.0.0"}`))
	r := runApp(t, []string{"diagnose", "--no-ansi"}, inDir(dir), withEnv("COMPOSER_DISABLE_NETWORK", "1"))
	for _, want := range []string{
		"Pico version: ",
		"Active plugins: \n",
		"Checking composer.json: WARNING\nNo license specified",
		"Checking https connectivity to packagist: SKIP Network is disabled by COMPOSER_DISABLE_NETWORK.\n",
		"Checking github.com rate limit: SKIP Network is disabled by COMPOSER_DISABLE_NETWORK.\n",
		"Checking disk free space: OK\n",
		"Checking store directory: ",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "pubkeys") || strings.Contains(r.stdout, "Composer version") {
		t.Errorf("Pico has no signing keys and no Composer version to report:\n%s", r.stdout)
	}
	if r.code < 1 {
		t.Errorf("exit code %d, want at least 1 after a warning\n%s", r.code, r.stderr)
	}
}

// The platform check words its findings as Composer does and only a missing extension fails it.
func TestDiagnosePlatformResultWordsComposersFindings(t *testing.T) {
	healthy := phpPlatformFacts{JSON: true, Phar: true, Filter: true, Hash: true, IconvOrMbstring: true, AllowURLFopen: true,
		PHPVersion: "8.5.0", PHPVersionID: 80500, OpenSSL: true, Zlib: true}
	if result := platformResult(healthy, ""); !result.ok {
		t.Fatalf("a healthy PHP must pass, got %q", result.messages)
	}

	slow := healthy
	slow.Zlib, slow.IniFiles = false, []string{"/etc/php.ini"}
	result := platformResult(slow, "4")
	text := strings.Join(result.messages, "")
	for _, want := range []string{"The zlib extension is not loaded", "The php.ini used by your command-line PHP is: /etc/php.ini", "COMPOSER_IPRESOLVE env var is set to 4"} {
		if !strings.Contains(text, want) {
			t.Errorf("warnings lack %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "<error>") {
		t.Errorf("warnings must not fail the check:\n%s", text)
	}

	broken := healthy
	broken.OpenSSL = false
	if text := strings.Join(platformResult(broken, "").messages, ""); !strings.Contains(text, "<error>\nThe openssl extension is missing") {
		t.Errorf("a missing extension must fail the check:\n%s", text)
	}
}
