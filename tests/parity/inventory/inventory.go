// Package inventory tracks every Composer behavior Pico must match, one JSON file per area.
package inventory

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// Areas lists the inventory files, in the order the compatibility page shows them.
var Areas = []string{
	"commands", "command-aliases", "command-arguments", "command-options", "global-options",
	"manifest", "config", "environment", "lock", "repositories", "downloaders", "installers",
	"events", "runtime",
}

var Statuses = []string{"missing", "partial", "done", "rejected-in-composer", "internal", "unsupported-os"}

type Row struct {
	Name   string   `json:"name"`
	Phase  int      `json:"phase"`
	Status string   `json:"status"`
	Cases  []string `json:"cases,omitempty"`
	Notes  string   `json:"notes,omitempty"`
}

// Extract lists every inventory item in the pinned Composer: the PHAR for code-level items,
// and the pinned source tree's CLI docs for environment variables read indirectly.
func Extract(ctx context.Context, php, phar, composerSource, commit, workDir string) (map[string][]string, error) {
	script, err := filepath.Abs(filepath.Join(filepath.Dir(sourceFile()), "extract.php"))
	if err != nil {
		return nil, err
	}
	// #nosec G204 -- every argument comes from the test or tool setup.
	cmd := exec.CommandContext(ctx, php, script, phar)
	cmd.Dir = workDir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + workDir, "COMPOSER_HOME=" + filepath.Join(workDir, "composer"), "TMPDIR=" + workDir}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("extract.php: %w\n%s", err, stderr.String())
	}
	items := map[string][]string{}
	if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
		return nil, fmt.Errorf("extract.php output: %w", err)
	}

	documented, err := documentedEnvironment(ctx, composerSource, commit)
	if err != nil {
		return nil, err
	}
	items["environment"] = sortedUnique(append(items["environment"], documented...))
	return items, nil
}

// documentedEnvironment reads the "Environment variables" headings of doc/03-cli.md at the pinned commit.
// Headings such as "http_proxy or HTTP_PROXY" name two variables.
func documentedEnvironment(ctx context.Context, composerSource, commit string) ([]string, error) {
	// #nosec G204 -- the source path and commit come from the pin file.
	output, err := exec.CommandContext(ctx, "git", "-C", composerSource, "show", commit+":doc/03-cli.md").Output()
	if err != nil {
		return nil, fmt.Errorf("read doc/03-cli.md at %s in %s: %w", commit, composerSource, err)
	}
	_, section, found := strings.Cut(string(output), "\n## Environment variables")
	if !found {
		return nil, fmt.Errorf("doc/03-cli.md at %s has no Environment variables section", commit)
	}
	var names []string
	for line := range strings.SplitSeq(section, "\n") {
		heading, ok := strings.CutPrefix(line, "### ")
		if !ok {
			continue
		}
		for name := range strings.SplitSeq(heading, " or ") {
			names = append(names, strings.TrimSpace(name))
		}
	}
	return names, nil
}

func Load(dir string) (map[string][]Row, error) {
	rows := map[string][]Row{}
	for _, area := range Areas {
		data, err := os.ReadFile(filepath.Join(dir, area+".json"))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var areaRows []Row
		if err := json.Unmarshal(data, &areaRows); err != nil {
			return nil, fmt.Errorf("%s.json: %w", area, err)
		}
		rows[area] = areaRows
	}
	return rows, nil
}

func Save(dir string, rows map[string][]Row) error {
	for _, area := range Areas {
		areaRows := rows[area]
		slices.SortFunc(areaRows, func(a, b Row) int { return strings.Compare(a.Name, b.Name) })
		var data bytes.Buffer
		encoder := json.NewEncoder(&data)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "    ")
		if err := encoder.Encode(areaRows); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, area+".json"), data.Bytes(), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// Missing returns the extracted items that have no row, per area.
func Missing(items map[string][]string, rows map[string][]Row) map[string][]string {
	missing := map[string][]string{}
	for _, area := range Areas {
		known := names(rows[area])
		for _, item := range items[area] {
			if !slices.Contains(known, item) {
				missing[area] = append(missing[area], item)
			}
		}
	}
	return missing
}

// Stale returns rows whose item no longer exists in the pinned Composer, per area.
func Stale(items map[string][]string, rows map[string][]Row) map[string][]string {
	stale := map[string][]string{}
	for _, area := range Areas {
		for _, row := range rows[area] {
			if !slices.Contains(items[area], row.Name) {
				stale[area] = append(stale[area], row.Name)
			}
		}
	}
	return stale
}

// AddMissing appends a row with the default phase and "missing" status for every unlisted item.
func AddMissing(items map[string][]string, rows map[string][]Row) {
	for area, missing := range Missing(items, rows) {
		for _, name := range missing {
			rows[area] = append(rows[area], Row{Name: name, Phase: DefaultPhase(area, name), Status: "missing"})
		}
	}
}

func names(rows []Row) []string {
	result := make([]string, len(rows))
	for i, row := range rows {
		result[i] = row.Name
	}
	return result
}

func sortedUnique(values []string) []string {
	slices.Sort(values)
	return slices.Compact(values)
}

// sourceFile locates this package on disk so extract.php can be found from any working directory.
func sourceFile() string {
	_, file, _, _ := runtime.Caller(0)
	return file
}
