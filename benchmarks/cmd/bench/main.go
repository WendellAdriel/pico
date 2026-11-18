// Command bench measures the pinned Composer, or Pico built from this checkout, on the benchmark workloads.
//
//	go run ./benchmarks/cmd/bench -mode mirror -runs 5
//	go run ./benchmarks/cmd/bench -mode live -runs 1
//	go run ./benchmarks/cmd/bench -tool pico -mode mirror -runs 5 -out /path/to/results
//
// Results go to -out, by default .cache/bench/results/, as raw JSON and a Markdown summary.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/WendellAdriel/pico/benchmarks"
	"github.com/WendellAdriel/pico/tests/parity"
)

type report struct {
	Date    string              `json:"date"`
	Tool    benchmarks.Tool     `json:"tool"`
	Mode    string              `json:"mode"`
	Machine map[string]string   `json:"machine"`
	Results []benchmarks.Result `json:"results"`
}

func main() {
	mode := flag.String("mode", "mirror", "mirror (local package mirror) or live (Packagist and GitHub)")
	runs := flag.Int("runs", 5, "measured runs per scenario")
	tool := flag.String("tool", "composer", "composer (the pinned PHAR) or pico (built from this checkout)")
	out := flag.String("out", "", "folder for the results (default .cache/bench/results in the checkout)")
	flag.Parse()
	if *tool != "composer" && *tool != "pico" {
		_, _ = fmt.Fprintln(os.Stderr, "-tool must be composer or pico")
		os.Exit(2)
	}
	if *mode != "mirror" && *mode != "live" {
		_, _ = fmt.Fprintln(os.Stderr, "-mode must be mirror or live")
		os.Exit(2)
	}
	if *runs < 1 {
		_, _ = fmt.Fprintln(os.Stderr, "-runs must be at least 1")
		os.Exit(2)
	}
	if err := run(context.Background(), *tool, *mode, *runs, *out); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, toolName, mode string, runs int, outDir string) error {
	root, err := parity.RootDir()
	if err != nil {
		return err
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		return err
	}
	phar, err := parity.EnsurePhar(ctx, pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		return err
	}
	php, err := exec.LookPath("php")
	if err != nil {
		return err
	}

	mirrorDir := filepath.Join(root, ".cache", "bench", "mirror")
	if mode == "mirror" {
		var locks [][]byte
		for _, workload := range benchmarks.Workloads {
			lock, err := os.ReadFile(filepath.Join(root, "benchmarks", "workloads", workload, "composer.lock"))
			if err != nil {
				return err
			}
			locks = append(locks, lock)
		}
		fmt.Println("building mirror in", mirrorDir)
		if err := benchmarks.BuildMirror(ctx, &http.Client{Timeout: 2 * time.Minute}, mirrorDir, locks); err != nil {
			return err
		}
	}

	workDir := filepath.Join(root, ".cache", "bench", "work-"+mode)
	if err := os.RemoveAll(workDir); err != nil {
		return err
	}
	tool := benchmarks.Tool{Name: "composer", Version: pin.Version, Argv: []string{php, phar}}
	if toolName == "pico" {
		if tool, err = buildPico(ctx, root); err != nil {
			return err
		}
	}
	suite := &benchmarks.Suite{Root: root, Mode: mode, Runs: runs, WorkDir: workDir, MirrorDir: mirrorDir, Tool: tool}
	results, err := suite.Execute(ctx)
	if err != nil {
		return err
	}

	r := report{Date: time.Now().Format(time.RFC3339), Tool: suite.Tool, Mode: mode, Machine: machine(ctx, php, workDir), Results: results}
	if outDir == "" {
		outDir = filepath.Join(root, ".cache", "bench", "results")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return err
	}
	base := filepath.Join(outDir, fmt.Sprintf("%s-%s-%s-%s", time.Now().Format("2006-01-02-15-04"), tool.Name, tool.Version, mode))
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(base+".json", append(data, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.WriteFile(base+".md", []byte(summary(r)), 0o644); err != nil {
		return err
	}
	fmt.Println("wrote", base+".json", "and", base+".md")
	return nil
}

// buildPico builds this checkout into the bench cache, named by its commit and whether the tree has changes.
func buildPico(ctx context.Context, root string) (benchmarks.Tool, error) {
	// #nosec G204 -- fixed git and go commands.
	commit, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return benchmarks.Tool{}, err
	}
	version := strings.TrimSpace(string(commit))
	// #nosec G204 -- a fixed git command.
	if status, err := exec.CommandContext(ctx, "git", "-C", root, "status", "--porcelain").Output(); err == nil && len(status) > 0 {
		version += "-dirty"
	}
	binary := filepath.Join(root, ".cache", "bench", "pico")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/pico") // #nosec G204 -- fixed command.
	build.Dir = root
	if output, err := build.CombinedOutput(); err != nil {
		return benchmarks.Tool{}, fmt.Errorf("go build: %w\n%s", err, output)
	}
	return benchmarks.Tool{Name: "pico", Version: version, Argv: []string{binary}}, nil
}

func machine(ctx context.Context, php, workDir string) map[string]string {
	info := map[string]string{"os": runtime.GOOS, "arch": runtime.GOARCH, "cpus": fmt.Sprint(runtime.NumCPU())}
	if mode := os.Getenv("PICO_STORE_MODE"); mode != "" {
		info["pico store mode"] = mode
	}
	commands := map[string][]string{
		"cpu":        {"sh", "-c", "grep -m1 'model name' /proc/cpuinfo | cut -d: -f2"},
		"memory":     {"sh", "-c", "grep MemTotal /proc/meminfo | awk '{print $2 \" kB\"}'"},
		"kernel":     {"uname", "-r"},
		"filesystem": {"findmnt", "-n", "-o", "FSTYPE,SOURCE", "-T", workDir},
		"php":        {php, "-r", "echo PHP_VERSION;"},
	}
	for key, argv := range commands {
		// #nosec G204 -- fixed diagnostic commands.
		output, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
		if err == nil {
			info[key] = strings.TrimSpace(string(output))
		}
	}
	return info
}

func summary(r report) string {
	var page strings.Builder
	fmt.Fprintf(&page, "# %s %s benchmarks (%s mode)\n\n%s\n\n", r.Tool.Name, r.Tool.Version, r.Mode, r.Date)
	keys := make([]string, 0, len(r.Machine))
	for key := range r.Machine {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		fmt.Fprintf(&page, "- %s: %s\n", key, r.Machine[key])
	}
	page.WriteString("\nTimes are medians in milliseconds, with min and max. Tree RSS is the median, in MB, of each run's peak summed memory across the tool and its child processes; largest process is the biggest single process. Rows marked Pico-owned are script-free runs on a workload without Composer plugins, so their wall time is Pico-owned time.\n\n")
	page.WriteString("| Workload | Variant | Scenario | Pico-owned | Wall (min-max) | User+sys CPU | Tree RSS | Largest process | Mirror bytes |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, result := range r.Results {
		switch {
		case result.NotRun != "":
			fmt.Fprintf(&page, "| %s | %s | %s | | not run: %s | | | | |\n", result.Workload, result.Variant, result.Scenario, result.NotRun)
		case result.DiskBytes > 0:
			fmt.Fprintf(&page, "| %s | %s | %s | | disk %.1f MB | | | | |\n", result.Workload, result.Variant, result.Scenario, float64(result.DiskBytes)/1e6)
		default:
			wall := pick(result.Runs, func(run benchmarks.Run) float64 { return run.WallMS })
			cpu := pick(result.Runs, func(run benchmarks.Run) float64 { return run.UserMS + run.SystemMS })
			tree := pick(result.Runs, func(run benchmarks.Run) float64 { return float64(run.TreeRSSKB) / 1024 })
			largest := pick(result.Runs, func(run benchmarks.Run) float64 { return float64(run.MaxRSSKB) / 1024 })
			picoOwned := ""
			if result.PicoOwned {
				picoOwned = "yes"
			}
			bytesServed := pick(result.Runs, func(run benchmarks.Run) float64 { return float64(run.BytesServed) / 1e6 })
			fmt.Fprintf(&page, "| %s | %s | %s | %s | %.0f (%.0f-%.0f) | %.0f | %.0f | %.0f | %.1f MB |\n",
				result.Workload, result.Variant, result.Scenario, picoOwned, median(wall), wall[0], wall[len(wall)-1], median(cpu), median(tree), median(largest), median(bytesServed))
		}
	}
	return page.String()
}

func pick(runs []benchmarks.Run, value func(benchmarks.Run) float64) []float64 {
	values := make([]float64, len(runs))
	for i, run := range runs {
		values[i] = value(run)
	}
	slices.Sort(values)
	return values
}

func median(sorted []float64) float64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}
