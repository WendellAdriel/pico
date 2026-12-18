package phpinstall

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// Setting a key replaces its line and keeps comments and other keys; unsetting removes only that key, and
// a conf.d file read later wins.
func TestIniEditsKeepTheRestOfTheFile(t *testing.T) {
	m := &Manager{Dir: t.TempDir()}
	if err := m.EnsureIni(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetIni("memory_limit", "512M"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetIni("date.timezone", "Europe/Lisbon"); err != nil {
		t.Fatal(err)
	}
	previous, err := m.SetIni("memory_limit", "1G")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(m.IniFile())
	want := iniTemplate + "memory_limit = 1G\ndate.timezone = Europe/Lisbon\n"
	if string(data) != want {
		t.Fatalf("php.ini:\n%s", data)
	}
	if err := m.RestoreIni(previous); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(m.IniFile()); string(data) != iniTemplate+"memory_limit = 512M\ndate.timezone = Europe/Lisbon\n" {
		t.Fatalf("restored:\n%s", data)
	}
	if _, removed, err := m.UnsetIni("memory_limit"); err != nil || !removed {
		t.Fatalf("unset: %v %v", removed, err)
	}
	if _, removed, _ := m.UnsetIni("memory_limit"); removed {
		t.Error("unset reported a key php.ini no longer has")
	}
	if err := os.WriteFile(filepath.Join(m.ConfDir(), "tz.ini"), []byte("date.timezone = UTC\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	settings, err := m.Settings()
	if err != nil {
		t.Fatal(err)
	}
	effective := Effective(settings)
	if len(effective) != 1 || effective[0].Value != "UTC" || filepath.Base(effective[0].File) != "tz.ini" {
		t.Errorf("effective: %+v", effective)
	}
}

// Quotes and backslashes survive a save: PHP reads what the user set, and Settings shows it back.
func TestIniValuesRoundTripThroughPHP(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("needs php on PATH")
	}
	m := &Manager{Dir: t.TempDir()}
	for _, value := range []string{`x "quoted" y`, `C:\logs dir\php.log`, "plain"} {
		if _, err := m.SetIni("error_log", value); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), php, "-r", `echo ini_get("error_log");`) // #nosec G204 -- the php on PATH, as other tests run it.
		cmd.Env = append(os.Environ(), m.Env()...)
		out, err := cmd.Output()
		settings, _ := m.Settings()
		if err != nil || string(out) != value || len(settings) != 1 || settings[0].Value != value {
			t.Errorf("%q: PHP read %q (%v), Settings %+v", value, out, err, settings)
		}
	}
}
