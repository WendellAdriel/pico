package phpinstall

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
)

// iniTemplate is the php.ini Pico creates: comments only, so PHP's defaults apply (decision 0019).
const iniTemplate = `; PHP settings for every PHP that Pico installs.
; Pico adds none of its own, so PHP's defaults apply (memory_limit is 128M).
;
; Change a setting:   pico php ini memory_limit 512M
; Remove one:         pico php ini --unset memory_limit
; Edit this file:     pico php ini --edit
; List every setting: pico php ini --all
;
; PHP also reads every .ini file in the conf.d folder next to this file, after this one.
`

// IniFile is the php.ini every managed build runs with (PHPRC).
func (m *Manager) IniFile() string { return filepath.Join(m.Dir, "php.ini") }

// ConfDir is the folder PHP scans after IniFile (PHP_INI_SCAN_DIR).
func (m *Manager) ConfDir() string { return filepath.Join(m.Dir, "conf.d") }

// EnsureIni creates php.ini with comments only and the conf.d folder, keeping existing ones.
func (m *Manager) EnsureIni() error {
	if err := os.MkdirAll(m.ConfDir(), 0o755); err != nil {
		return err
	}
	if fsutil.Exists(m.IniFile()) {
		return nil
	}
	return fsutil.SafeFilePutContents(m.IniFile(), []byte(iniTemplate), 0o644)
}

// Env is the environment a managed build runs with, so it reads Pico's settings and no others, such as
// the conf.d folder official Docker images fill.
func (m *Manager) Env() []string {
	return []string{"PHPRC=" + m.IniFile(), "PHP_INI_SCAN_DIR=" + m.ConfDir()}
}

// Setting is one key set in php.ini or a conf.d file.
type Setting struct {
	Key, Value string
	// File is the file that sets it, php.ini or a conf.d file.
	File string
}

// Settings lists the keys php.ini and the conf.d files set, in the order PHP reads them. A key set twice
// is listed twice; the later one wins.
func (m *Manager) Settings() ([]Setting, error) {
	files := []string{m.IniFile()}
	confd, err := filepath.Glob(filepath.Join(m.ConfDir(), "*.ini"))
	if err != nil {
		return nil, err
	}
	slices.Sort(confd)
	files = append(files, confd...)
	var settings []Setting
	for _, file := range files {
		data, err := os.ReadFile(file) // #nosec G304 -- Pico's settings files.
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, line := range strings.Split(string(data), "\n") {
			if key, value, ok := iniEntry(line); ok {
				settings = append(settings, Setting{Key: key, Value: value, File: file})
			}
		}
	}
	return settings, nil
}

// Effective keeps the last setting of each key, the one PHP uses, in first-seen order.
func Effective(settings []Setting) []Setting {
	index := map[string]int{}
	var out []Setting
	for _, s := range settings {
		if i, ok := index[s.Key]; ok {
			out[i] = s
			continue
		}
		index[s.Key] = len(out)
		out = append(out, s)
	}
	return out
}

// iniEntry reads a key = value line, ignoring comments, sections and blank lines.
func iniEntry(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == ';' || line[0] == '#' || line[0] == '[' {
		return "", "", false
	}
	key, value, ok = strings.Cut(line, "=")
	if !ok {
		return "", "", false
	}
	key, value = strings.TrimSpace(key), strings.TrimSpace(value)
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = iniUnquote.Replace(value[1 : len(value)-1])
	}
	return key, value, key != ""
}

// SetIni writes key = value into php.ini, replacing the key's lines or adding one at the end, and keeps
// every other line. It returns the previous content, so a caller can put it back.
func (m *Manager) SetIni(key, value string) (previous []byte, err error) {
	return m.editIni(key, &value)
}

// UnsetIni removes key's lines from php.ini. removed is false when php.ini does not set it.
func (m *Manager) UnsetIni(key string) (previous []byte, removed bool, err error) {
	previous, err = m.editIni(key, nil)
	if err != nil {
		return nil, false, err
	}
	current, err := os.ReadFile(m.IniFile())
	return previous, err == nil && !bytes.Equal(previous, current), err
}

// RestoreIni puts back content SetIni or UnsetIni returned.
func (m *Manager) RestoreIni(previous []byte) error {
	return fsutil.SafeFilePutContents(m.IniFile(), previous, 0o644)
}

func (m *Manager) editIni(key string, value *string) ([]byte, error) {
	if err := m.EnsureIni(); err != nil {
		return nil, err
	}
	previous, err := os.ReadFile(m.IniFile())
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSuffix(string(previous), "\n"), "\n")
	var out []string
	written := false
	for _, line := range lines {
		if k, _, ok := iniEntry(line); ok && k == key {
			if value != nil && !written {
				out = append(out, key+" = "+iniValue(*value))
				written = true
			}
			continue
		}
		out = append(out, line)
	}
	if value != nil && !written {
		out = append(out, key+" = "+iniValue(*value))
	}
	content := strings.Join(out, "\n") + "\n"
	return previous, fsutil.SafeFilePutContents(m.IniFile(), []byte(content), 0o644)
}

// PHP reads \" and \\ inside a double-quoted ini value as " and \.
var (
	iniQuote   = strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	iniUnquote = strings.NewReplacer(`\\`, `\`, `\"`, `"`)
)

// iniValue quotes a value php.ini would otherwise read differently, such as one with spaces or a semicolon.
func iniValue(value string) string {
	if value == "" || strings.ContainsAny(value, " ;#=\"'{}|&~![()^\\") {
		return `"` + iniQuote.Replace(value) + `"`
	}
	return value
}

// Defaults are the settings a build reports, by extension, with the value it uses. A setting with no value
// has Set false.
type Defaults map[string][]IniValue

// IniValue is one setting a build reports.
type IniValue struct {
	Key, Value string
	Set        bool
}

// probeIni lists ini_get_all() by extension and the startup warnings, with no settings files.
const probeIni = `$all = ini_get_all(null, false);
$out = ['extensions' => []];
foreach (get_loaded_extensions() as $e) {
    if (strcasecmp($e, 'Core') === 0) { continue; }
    $own = @ini_get_all(strtolower($e), false);
    if (!$own) { continue; }
    foreach ($own as $k => $v) { $out['extensions'][$e][] = [$k, $v === null ? null : (string) $v]; unset($all[$k]); }
}
foreach ($all as $k => $v) { $out['extensions']['Core'][] = [$k, $v === null ? null : (string) $v]; }
echo json_encode($out);`

type probeResult struct {
	Extensions map[string][][2]*string `json:"extensions"`
}

// Defaults runs php and returns every setting it uses, by extension: with Pico's settings files when
// settings is true, and PHP's own defaults otherwise.
func (m *Manager) Defaults(ctx context.Context, php string, settings bool) (Defaults, error) {
	out, _, err := m.run(ctx, php, settings, "-r", probeIni)
	if err != nil {
		return nil, err
	}
	var result probeResult
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, fmt.Errorf("reading the settings of %s: %w", php, err)
	}
	defaults := Defaults{}
	for extension, values := range result.Extensions {
		for _, kv := range values {
			v := IniValue{Key: *kv[0]}
			if kv[1] != nil {
				v.Value, v.Set = *kv[1], true
			}
			defaults[extension] = append(defaults[extension], v)
		}
	}
	return defaults, nil
}

// Has reports whether a build knows key.
func (d Defaults) Has(key string) bool {
	for _, values := range d {
		for _, v := range values {
			if v.Key == key {
				return true
			}
		}
	}
	return false
}

// Keys are every setting name the build knows.
func (d Defaults) Keys() []string {
	var keys []string
	for _, values := range d {
		for _, v := range values {
			keys = append(keys, v.Key)
		}
	}
	slices.Sort(keys)
	return keys
}

// StartupWarnings runs php once with Pico's settings files, plus any -d settings in extra, and returns
// what PHP printed while it read them, such as "Invalid quantity" for a bad memory_limit.
func (m *Manager) StartupWarnings(ctx context.Context, php string, extra ...string) (string, error) {
	args := []string{"-d", "display_startup_errors=1", "-d", "display_errors=stderr"}
	for _, setting := range extra {
		args = append(args, "-d", setting)
	}
	_, stderr, err := m.run(ctx, php, true, append(args, "-r", "")...)
	return strings.TrimSpace(stderr), err
}

// run runs php with args. With settings, the build reads Pico's php.ini and conf.d, otherwise none.
func (m *Manager) run(ctx context.Context, php string, settings bool, args ...string) (stdout []byte, stderr string, err error) {
	cmd := exec.CommandContext(ctx, php, args...) // #nosec G204 -- a build Pico installed.
	cmd.Env = append(os.Environ(), m.Env()...)
	if !settings {
		cmd.Env = append(os.Environ(), "PHPRC=/dev/null", "PHP_INI_SCAN_DIR=")
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	stdout, err = cmd.Output()
	if err != nil {
		return nil, errBuf.String(), fmt.Errorf("running %s: %w: %s", php, err, strings.TrimSpace(errBuf.String()))
	}
	return stdout, errBuf.String(), nil
}
