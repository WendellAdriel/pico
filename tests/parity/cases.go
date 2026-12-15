package parity

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Case is one behavior both Composer and Pico must produce, stored under testdata/cases/<id>.
type Case struct {
	ID          string `json:"-"`
	Dir         string `json:"-"`
	Description string `json:"description"`
	// Fixture names a project under testdata/fixtures to use instead of the case's own files.
	Fixture string     `json:"fixture,omitempty"`
	Source  string     `json:"source,omitempty"`
	Setup   [][]string `json:"setup,omitempty"`
	Run     []string   `json:"run"`
	Expect  Expect     `json:"expect"`
	// Before lists commands each tool runs itself ahead of Run, such as an earlier install.
	Before [][]string `json:"before,omitempty"`
	// Remove lists project paths deleted after Setup and Before, such as a package folder deleted by hand.
	Remove []string `json:"remove,omitempty"`
	// Pico marks a case that Pico also runs, comparing its project tree with Composer's.
	Pico bool `json:"pico,omitempty"`
	// CompareOutput also compares Pico's stdout and stderr with Composer's, in Pico's wording and with the
	// project folder replaced, for commands whose output is the result, such as validate.
	CompareOutput bool `json:"compare_output,omitempty"`
	// Env sets environment variables for Before and Run, such as COMPOSER_SKIP_SCRIPTS; {project} is the project folder.
	Env map[string]string `json:"env,omitempty"`
	// Stdin answers Run's prompts. The case also sets COMPOSER_TESTS_ARE_RUNNING=1 so piped input stays interactive.
	Stdin string `json:"stdin,omitempty"`
}

// Expect lists observable results. OracleOutputContains checks Composer's wording only,
// because Pico's human-facing output is allowed to differ. OutputContains and OutputLacks check both
// tools, for a message whose layout differs on purpose, such as an error Pico frames in its own box.
type Expect struct {
	ExitCode             int               `json:"exit_code"`
	Locked               map[string]string `json:"locked,omitempty"`
	LockedDev            map[string]string `json:"locked_dev,omitempty"`
	Installed            map[string]string `json:"installed,omitempty"`
	Files                []string          `json:"files,omitempty"`
	Absent               []string          `json:"absent,omitempty"`
	OracleOutputContains []string          `json:"oracle_output_contains,omitempty"`
	OutputContains       []string          `json:"output_contains,omitempty"`
	OutputLacks          []string          `json:"output_lacks,omitempty"`
}

func LoadCases(root string) ([]Case, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var cases []Case
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		dir := filepath.Join(root, entry.Name())
		data, err := os.ReadFile(filepath.Join(dir, "case.json"))
		if err != nil {
			return nil, err
		}
		c := Case{ID: entry.Name(), Dir: dir}
		// An unknown key is a check the harness would skip without a word.
		decoder := json.NewDecoder(bytes.NewReader(data))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&c); err != nil {
			return nil, fmt.Errorf("case %s: %w", c.ID, err)
		}
		if c.Fixture != "" {
			c.Dir = filepath.Join(root, "..", "fixtures", c.Fixture)
		}
		cases = append(cases, c)
	}
	return cases, nil
}

// Prepare copies the case's top-level files but case.json, its local/ path packages, src/ and patches/ into
// projectDir, and zips each packages/<vendor>/<name>/<version> directory into dist/<vendor>-<name>-<version>.zip.
func (c Case) Prepare(projectDir string) error {
	if err := copyTrees(c.Dir, projectDir); err != nil {
		return err
	}
	entries, err := os.ReadDir(c.Dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || name == "case.json" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(c.Dir, name)) // #nosec G304 -- the case's own files.
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(projectDir, name), data, 0o644); err != nil { // #nosec G703 -- names come from the case's own fixture directory.
			return err
		}
	}

	versions, err := filepath.Glob(filepath.Join(c.Dir, "packages", "*", "*", "*"))
	if err != nil {
		return err
	}
	for _, versionDir := range versions {
		rel, err := filepath.Rel(filepath.Join(c.Dir, "packages"), versionDir)
		if err != nil {
			return err
		}
		archive := filepath.Join(projectDir, "dist", strings.ReplaceAll(filepath.ToSlash(rel), "/", "-")+".zip")
		if err := zipDir(versionDir, archive); err != nil {
			return err
		}
	}
	return nil
}

// copyTrees copies the fixture's path packages, root sources and patch files.
func copyTrees(src, dst string) error {
	for _, dir := range []string{"local", "src", "patches"} {
		if err := copyTree(filepath.Join(src, dir), filepath.Join(dst, dir)); err != nil {
			return err
		}
	}
	return nil
}

// copyTree copies a fixture directory with its file modes. A missing src copies nothing.
func copyTree(src, dst string) error {
	if _, err := os.Stat(src); os.IsNotExist(err) {
		return nil
	}
	return filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if entry.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path) // #nosec G304 G122 -- a fixture from the repository.
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm()) // #nosec G703 -- a fixture from the repository.
	})
}

func zipDir(src, archive string) error {
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		return err
	}
	file, err := os.Create(archive)
	if err != nil {
		return err
	}
	writer := zip.NewWriter(file)
	walkErr := filepath.WalkDir(src, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target, err := writer.Create(filepath.ToSlash(rel))
		if err != nil {
			return err
		}
		source, err := os.Open(path) // #nosec G122 -- archives a fixture tree from the repository.
		if err != nil {
			return err
		}
		defer func() { _ = source.Close() }()
		_, err = io.Copy(target, source)
		return err
	})
	if err := writer.Close(); err != nil && walkErr == nil {
		walkErr = err
	}
	if err := file.Close(); err != nil && walkErr == nil {
		walkErr = err
	}
	return walkErr
}

// Check compares a finished run and the project directory against the expectations.
// It returns one message per mismatch.
func (e Expect) Check(result Result, projectDir string, oracle bool) []string {
	var problems []string
	if result.ExitCode != e.ExitCode {
		problems = append(problems, fmt.Sprintf("exit code %d, want %d", result.ExitCode, e.ExitCode))
	}
	if e.Locked != nil || e.LockedDev != nil {
		packages, devPackages, err := lockedVersions(filepath.Join(projectDir, "composer.lock"))
		if err != nil {
			problems = append(problems, err.Error())
		}
		if e.Locked != nil {
			problems = append(problems, compareVersions("locked", packages, e.Locked)...)
		}
		if e.LockedDev != nil {
			problems = append(problems, compareVersions("locked dev", devPackages, e.LockedDev)...)
		}
	}
	if e.Installed != nil {
		installed, err := installedVersions(filepath.Join(projectDir, "vendor", "composer", "installed.json"))
		if err != nil {
			problems = append(problems, err.Error())
		}
		problems = append(problems, compareVersions("installed", installed, e.Installed)...)
	}
	for _, path := range e.Files {
		if _, err := os.Stat(filepath.Join(projectDir, path)); err != nil {
			problems = append(problems, "missing "+path)
		}
	}
	for _, path := range e.Absent {
		if _, err := os.Stat(filepath.Join(projectDir, path)); err == nil {
			problems = append(problems, "unexpected "+path)
		}
	}
	output := result.Stdout + result.Stderr
	for _, text := range e.OutputContains {
		if !strings.Contains(output, text) {
			problems = append(problems, fmt.Sprintf("output does not contain %q", text))
		}
	}
	for _, text := range e.OutputLacks {
		if strings.Contains(output, text) {
			problems = append(problems, fmt.Sprintf("output contains %q", text))
		}
	}
	if oracle {
		for _, text := range e.OracleOutputContains {
			if !strings.Contains(output, text) {
				problems = append(problems, fmt.Sprintf("output does not contain %q", text))
			}
		}
	}
	return problems
}

type packageVersion struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

func lockedVersions(path string) (map[string]string, map[string]string, error) {
	var lock struct {
		Packages    []packageVersion `json:"packages"`
		PackagesDev []packageVersion `json:"packages-dev"`
	}
	if err := readJSON(path, &lock); err != nil {
		return nil, nil, err
	}
	return versionMap(lock.Packages), versionMap(lock.PackagesDev), nil
}

func installedVersions(path string) (map[string]string, error) {
	var installed struct {
		Packages []packageVersion `json:"packages"`
	}
	if err := readJSON(path, &installed); err != nil {
		return nil, err
	}
	return versionMap(installed.Packages), nil
}

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, target); err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	return nil
}

func versionMap(packages []packageVersion) map[string]string {
	versions := make(map[string]string, len(packages))
	for _, p := range packages {
		versions[p.Name] = p.Version
	}
	return versions
}

func compareVersions(label string, got, want map[string]string) []string {
	var problems []string
	names := make([]string, 0, len(got)+len(want))
	for name := range want {
		names = append(names, name)
	}
	for name := range got {
		if _, ok := want[name]; !ok {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		if got[name] != want[name] {
			problems = append(problems, fmt.Sprintf("%s %s is %q, want %q", label, name, got[name], want[name]))
		}
	}
	return problems
}

// RemovePaths deletes the case's Remove paths from project.
func (c Case) RemovePaths(project string) error {
	for _, path := range c.Remove {
		if err := os.RemoveAll(filepath.Join(project, filepath.FromSlash(path))); err != nil {
			return err
		}
	}
	return nil
}
