// Command bench measures the pinned Composer, or Pico built from this checkout, on the benchmark workloads.
//
//	go run ./benchmarks/cmd/bench -mode mirror -runs 5
//	go run ./benchmarks/cmd/bench -mode live -runs 1
//	go run ./benchmarks/cmd/bench -tool pico -mode mirror -runs 5 -out /path/to/results
//	go run ./benchmarks/cmd/bench -tool pico -baseline main -workloads targets
//	go run ./benchmarks/cmd/bench -tool pico -baseline main -only "laravel/no-scripts/cold install"
//
// Results go to -out, by default .cache/bench/results/, as raw JSON and a Markdown summary.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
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

// options are the command's flags.
type options struct {
	tool, mode, out, baseline string
	runs                      int
	workloads                 []benchmarks.Workload
	only                      []string
}

func main() {
	mode := flag.String("mode", "mirror", "mirror (local package mirror) or live (Packagist and GitHub)")
	runs := flag.Int("runs", 5, "measured runs per scenario")
	tool := flag.String("tool", "composer", "composer (the pinned PHAR) or pico (built from this checkout)")
	out := flag.String("out", "", "folder for the results (default .cache/bench/results in the checkout)")
	workloads := flag.String("workloads", "all", "comma-separated workloads to run, \"targets\" (laravel, symfony) or \"all\"")
	baseline := flag.String("baseline", "", "with -tool pico: a git ref, or a source directory, to build too and run interleaved with this checkout, checked against the regression budget")
	compare := flag.String("compare", "", "two written reports, base.json,candidate.json: check that every resolved set and audit outcome matches, such as Composer's against Pico's, and run nothing")
	only := flag.String("only", "", "semicolon-separated rows to run, as workload/variant/scenario, such as \"laravel/no-scripts/cold install\"")
	flag.Parse()
	if *compare != "" {
		passed, err := compareReports(*compare)
		if err != nil {
			fail(1, err.Error())
		}
		if !passed {
			os.Exit(1)
		}
		return
	}
	if *tool != "composer" && *tool != "pico" {
		fail(2, "-tool must be composer or pico")
	}
	if *mode != "mirror" && *mode != "live" {
		fail(2, "-mode must be mirror or live")
	}
	if *runs < 1 {
		fail(2, "-runs must be at least 1")
	}
	if *baseline != "" && (*tool != "pico" || *mode != "mirror") {
		fail(2, "-baseline needs -tool pico and -mode mirror")
	}
	opts := options{tool: *tool, mode: *mode, out: *out, baseline: *baseline, runs: *runs}
	var err error
	if opts.workloads, err = selectWorkloads(*workloads); err != nil {
		fail(2, err.Error())
	}
	if *only != "" {
		opts.only = strings.Split(*only, ";")
	}
	passed, err := run(context.Background(), opts)
	if err != nil {
		fail(1, err.Error())
	}
	if !passed {
		os.Exit(1)
	}
}

func fail(code int, message string) {
	_, _ = fmt.Fprintln(os.Stderr, message)
	os.Exit(code)
}

// compareReports loads two reports written by this command and checks their outcomes only.
func compareReports(paths string) (bool, error) {
	basePath, candidatePath, ok := strings.Cut(paths, ",")
	if !ok {
		return false, fmt.Errorf("-compare needs base.json,candidate.json")
	}
	var reports [2]report
	for i, path := range []string{basePath, candidatePath} {
		data, err := os.ReadFile(path) // #nosec G304 G703 -- a developer-chosen report.
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(data, &reports[i]); err != nil {
			return false, fmt.Errorf("%s: %w", path, err)
		}
	}
	base, candidate := reports[0], reports[1]
	fmt.Printf("# Outcomes: %s %s against %s %s\n\n", candidate.Tool.Name, candidate.Tool.Version, base.Tool.Name, base.Tool.Version)
	fmt.Print("| Result | Workload | Variant | Scenario | Reason |\n| --- | --- | --- | --- | --- |\n")
	passed := true
	for _, row := range benchmarks.CompareOutcomes(base.Results, candidate.Results) {
		verdict := "pass"
		if !row.Pass {
			verdict, passed = "FAIL", false
		}
		fmt.Printf("| %s | %s | %s | %s | %s |\n", verdict, row.Workload, row.Variant, row.Scenario, row.Reason)
	}
	return passed, nil
}

// selectWorkloads turns the -workloads flag into the workloads to run, in the flag's order.
func selectWorkloads(flagValue string) ([]benchmarks.Workload, error) {
	all := append(slices.Clone(benchmarks.Workloads), benchmarks.Informational...)
	switch flagValue {
	case "all":
		return all, nil
	case "targets":
		return slices.Clone(benchmarks.Workloads), nil
	}
	var chosen []benchmarks.Workload
	var unknown []string
	for _, name := range strings.Split(flagValue, ",") {
		index := slices.IndexFunc(all, func(w benchmarks.Workload) bool { return w.Name == name })
		switch {
		case index < 0:
			unknown = append(unknown, name)
		case !slices.ContainsFunc(chosen, func(w benchmarks.Workload) bool { return w.Name == name }):
			chosen = append(chosen, all[index])
		}
	}
	if len(unknown) > 0 {
		return nil, fmt.Errorf("-workloads: unknown workload %s", strings.Join(unknown, ", "))
	}
	return chosen, nil
}

// run measures the suite and writes its reports. With a baseline it reports whether every row passed the
// regression budget; otherwise it always passes.
func run(ctx context.Context, opts options) (bool, error) {
	mode, workloads := opts.mode, opts.workloads
	root, err := parity.RootDir()
	if err != nil {
		return false, err
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		return false, err
	}
	phar, err := parity.EnsurePhar(ctx, pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		return false, err
	}
	php, err := exec.LookPath("php")
	if err != nil {
		return false, err
	}

	mirrorDir := filepath.Join(root, ".cache", "bench", "mirror")
	ignored, err := prepareWorkloads(ctx, root, php, mirrorDir, workloads)
	if err != nil {
		return false, err
	}
	if mode == "mirror" {
		var locks [][]byte
		for _, workload := range workloads {
			if workload.NoDists {
				continue
			}
			lock, err := os.ReadFile(filepath.Join(benchmarks.WorkloadDir(root, workload), "composer.lock"))
			if err != nil {
				return false, err
			}
			locks = append(locks, lock)
		}
		fmt.Println("building mirror in", mirrorDir)
		if err := benchmarks.BuildMirror(ctx, &http.Client{Timeout: 2 * time.Minute}, mirrorDir, locks); err != nil {
			return false, err
		}
	}

	outDir := opts.out
	if outDir == "" {
		outDir = filepath.Join(root, ".cache", "bench", "results")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return false, err
	}
	newSuite := func(tool benchmarks.Tool, work string) (*benchmarks.Suite, error) {
		workDir := filepath.Join(root, ".cache", "bench", work)
		return &benchmarks.Suite{Root: root, Mode: mode, Runs: opts.runs, WorkDir: workDir, MirrorDir: mirrorDir, Tool: tool,
			Workloads: workloads, Only: opts.only}, os.RemoveAll(workDir)
	}
	newReport := func(suite *benchmarks.Suite, results []benchmarks.Result) report {
		r := report{Date: time.Now().Format(time.RFC3339), Tool: suite.Tool, Mode: mode, Machine: machine(ctx, php, suite.WorkDir), Results: results}
		for name, exts := range ignored {
			r.Machine["ignored platform requirements, "+name] = strings.Join(exts, ", ")
		}
		return r
	}

	if opts.baseline == "" {
		tool := benchmarks.Tool{Name: "composer", Version: pin.Version, Argv: []string{php, phar}}
		if opts.tool == "pico" {
			if tool, err = buildPico(ctx, root, root, "pico"); err != nil {
				return false, err
			}
		}
		suite, err := newSuite(tool, "work-"+mode)
		if err != nil {
			return false, err
		}
		results, err := suite.Execute(ctx)
		if err != nil {
			return false, err
		}
		_, err = writeReport(outDir, newReport(suite, results))
		return true, err
	}

	candidateTool, err := buildPico(ctx, root, root, "pico")
	if err != nil {
		return false, err
	}
	baselineTree, err := checkout(ctx, root, opts.baseline)
	if err != nil {
		return false, err
	}
	baselineTool, err := buildPico(ctx, root, baselineTree, "pico-baseline")
	if err != nil {
		return false, err
	}
	candidate, err := newSuite(candidateTool, "work-ab-candidate")
	if err != nil {
		return false, err
	}
	base, err := newSuite(baselineTool, "work-ab-baseline")
	if err != nil {
		return false, err
	}
	baton := benchmarks.NewBaton()
	candidate.Baton, candidate.Side = baton, 0
	base.Baton, base.Side = baton, 1
	var candidateResults, baseResults []benchmarks.Result
	var candidateErr, baseErr error
	var wg sync.WaitGroup
	wg.Go(func() { candidateResults, candidateErr = candidate.Execute(ctx) })
	wg.Go(func() { baseResults, baseErr = base.Execute(ctx) })
	wg.Wait()
	if err := errors.Join(candidateErr, baseErr); err != nil {
		return false, err
	}
	baseReport := newReport(base, baseResults)
	baseReport.Tool.Name = "pico-baseline" // so the two reports never share a file name
	if _, err := writeReport(outDir, baseReport); err != nil {
		return false, err
	}
	name, err := writeReport(outDir, newReport(candidate, candidateResults))
	if err != nil {
		return false, err
	}
	rows := benchmarks.Compare(baseResults, candidateResults)
	page, passed := comparison(baselineTool, candidateTool, rows)
	if err := os.WriteFile(name+"-vs-"+baselineTool.Version+".md", []byte(page), 0o644); err != nil {
		return false, err
	}
	fmt.Print(page)
	fmt.Println("wrote", name+"-vs-"+baselineTool.Version+".md")
	return passed, nil
}

// writeReport writes the report's JSON and Markdown summary and returns their shared path without extension.
func writeReport(outDir string, r report) (string, error) {
	base := filepath.Join(outDir, fmt.Sprintf("%s-%s-%s-%s", time.Now().Format("2006-01-02-15-04"), r.Tool.Name, r.Tool.Version, r.Mode))
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(base+".json", append(data, '\n'), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(base+".md", []byte(summary(r)), 0o644); err != nil {
		return "", err
	}
	fmt.Println("wrote", base+".json", "and", base+".md")
	return base, nil
}

// comparison renders the budget check of every row, failures first, and reports whether all rows passed.
func comparison(base, candidate benchmarks.Tool, rows []benchmarks.Comparison) (string, bool) {
	var page strings.Builder
	fmt.Fprintf(&page, "# pico %s against %s (regression budget)\n\n", candidate.Version, base.Version)
	page.WriteString("A row fails when its median wall time is more than 10% and at least 5 ms slower, its median tree RSS more than 10% higher, or its outcome differs. Rerun failed rows with -only to confirm them.\n\n")
	page.WriteString("| Result | Workload | Variant | Scenario | Wall ms (base → new) | Tree RSS or disk MB (base → new) | Reason |\n| --- | --- | --- | --- | --- | --- | --- |\n")
	passed := true
	slices.SortStableFunc(rows, func(a, b benchmarks.Comparison) int {
		switch {
		case a.Pass == b.Pass:
			return 0
		case !a.Pass:
			return -1
		}
		return 1
	})
	for _, row := range rows {
		verdict := "pass"
		if !row.Pass {
			verdict, passed = "FAIL", false
		}
		base, candidate := row.BaseRSSKB, row.RSSKB
		if row.BaseDiskKB > 0 || row.DiskKB > 0 {
			base, candidate = row.BaseDiskKB, row.DiskKB
		}
		fmt.Fprintf(&page, "| %s | %s | %s | %s | %.0f → %.0f | %.1f → %.1f | %s |\n", verdict, row.Workload, row.Variant, row.Scenario,
			row.BaseWallMS, row.WallMS, base/1024, candidate/1024, row.Reason)
	}
	return page.String(), passed
}

// checkout puts the ref into a detached worktree under .cache/bench/baseline and returns its path. A ref that
// is a directory is used as the baseline's source tree as it is.
func checkout(ctx context.Context, root, ref string) (string, error) {
	if info, err := os.Stat(ref); err == nil && info.IsDir() {
		return filepath.Abs(ref)
	}
	tree := filepath.Join(root, ".cache", "bench", "baseline")
	git := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...) // #nosec G204 -- fixed git commands.
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w\n%s", args, err, output)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(tree, ".git")); err != nil {
		_ = git("worktree", "prune")
		return tree, git("worktree", "add", "--force", "--detach", tree, ref)
	}
	cmd := exec.CommandContext(ctx, "git", "-C", tree, "checkout", "--quiet", "--detach", ref) // #nosec G204 -- fixed git command.
	if output, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("git checkout %s: %w\n%s", ref, err, output)
	}
	return tree, nil
}

// prepareWorkloads exports cloned workloads at their pinned commit and generates generated ones, then adds
// --ignore-platform-req for every required extension the machine's PHP lacks. It returns those per workload.
func prepareWorkloads(ctx context.Context, root, php, mirrorDir string, workloads []benchmarks.Workload) (map[string][]string, error) {
	// #nosec G204 -- php from PATH with a fixed argument.
	modules, err := exec.CommandContext(ctx, php, "-m").Output()
	if err != nil {
		return nil, err
	}
	loaded := map[string]bool{}
	for _, line := range strings.Fields(strings.ToLower(string(modules))) {
		loaded[line] = true
	}
	ignored := map[string][]string{}
	for i, w := range workloads {
		dir := benchmarks.WorkloadDir(root, w)
		switch {
		case w.Repo != "":
			if err := export(ctx, root, w, dir); err != nil {
				return nil, err
			}
		case w.Generate != nil:
			if err := w.Generate(mirrorDir, dir); err != nil {
				return nil, err
			}
		}
		for _, ext := range w.Extensions {
			if !loaded[ext] {
				workloads[i].Args = append(slices.Clone(workloads[i].Args), "--ignore-platform-req=ext-"+ext)
				ignored[w.Name] = append(ignored[w.Name], "ext-"+ext)
			}
		}
	}
	return ignored, nil
}

// export writes the workload's files at its pinned commit into dir, without .git, from a partial clone kept
// under .cache/bench/repos. A marker file skips the export when dir already holds that commit.
func export(ctx context.Context, root string, w benchmarks.Workload, dir string) error {
	marker := filepath.Join(dir, ".bench-commit")
	if data, err := os.ReadFile(marker); err == nil && strings.TrimSpace(string(data)) == w.Commit { // #nosec G304 -- the bench cache.
		return nil
	}
	clone := filepath.Join(root, ".cache", "bench", "repos", w.Name)
	git := func(args ...string) error {
		cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- fixed git commands on the bench cache.
		if output, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %v: %w\n%s", args, err, output)
		}
		return nil
	}
	if _, err := os.Stat(filepath.Join(clone, ".git")); err != nil {
		fmt.Println("cloning", w.Repo)
		if err := git("clone", "--quiet", "--filter=blob:none", "--no-checkout", w.Repo, clone); err != nil {
			return err
		}
	}
	if err := git("-C", clone, "cat-file", "-e", w.Commit+"^{commit}"); err != nil {
		if err := git("-C", clone, "fetch", "--quiet", "origin", w.Commit); err != nil {
			return err
		}
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// #nosec G204 -- fixed commands; the archive is the pinned commit of a configured workload.
	archive := exec.CommandContext(ctx, "sh", "-c", `git -C "$1" archive "$2" | tar -x -C "$3"`, "export", clone, w.Commit, dir)
	if output, err := archive.CombinedOutput(); err != nil {
		return fmt.Errorf("export %s at %s: %w\n%s", w.Name, w.Commit, err, output)
	}
	return os.WriteFile(marker, []byte(w.Commit+"\n"), 0o644)
}

// buildPico builds the Pico source tree at dir into the bench cache under binaryName, named by its commit and
// whether the tree has changes.
func buildPico(ctx context.Context, root, dir, binaryName string) (benchmarks.Tool, error) {
	version := "unversioned" // a source tree without git, such as a Mac satellite's mirror
	// #nosec G204 -- a fixed git command.
	if commit, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--short", "HEAD").Output(); err == nil {
		version = strings.TrimSpace(string(commit))
		// #nosec G204 -- a fixed git command.
		if status, err := exec.CommandContext(ctx, "git", "-C", dir, "status", "--porcelain").Output(); err == nil && len(status) > 0 {
			version += "-dirty"
		}
	}
	binary := filepath.Join(root, ".cache", "bench", binaryName)
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, "./cmd/pico") // #nosec G204 -- fixed command.
	build.Dir = dir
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
	if runtime.GOOS == "darwin" {
		commands["cpu"] = []string{"sysctl", "-n", "machdep.cpu.brand_string"}
		commands["memory"] = []string{"sh", "-c", "echo $(( $(sysctl -n hw.memsize) / 1024 )) kB"}
		commands["filesystem"] = []string{"sh", "-c", `mount | awk -v d="$(df "$1" | awk 'NR==2 {print $1}')" '$1 == d {print $4, $1}' | tr -d '(,'`, "fs", workDir}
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
	page.WriteString("\nTimes are medians in milliseconds, with min and max. Tree RSS is the median, in MB, of each run's peak summed memory across the tool and its child processes; largest process is the biggest single process. Rows marked Pico-owned run no scripts and no Composer plugins, so their wall time is Pico-owned time.\n\n")
	page.WriteString("| Workload | Variant | Scenario | Pico-owned | Wall (min-max) | User+sys CPU | Tree RSS | Largest process | Mirror bytes | Outcome |\n| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
	for _, result := range r.Results {
		switch {
		case result.NotRun != "":
			fmt.Fprintf(&page, "| %s | %s | %s | | not run: %s | | | | | |\n", result.Workload, result.Variant, result.Scenario, result.NotRun)
		case len(result.Runs) == 0 && result.DiskBytes == 0:
			fmt.Fprintf(&page, "| %s | %s | %s | | no runs | | | | | |\n", result.Workload, result.Variant, result.Scenario)
		case result.DiskBytes > 0:
			fmt.Fprintf(&page, "| %s | %s | %s | | disk %.1f MB | | | | | |\n", result.Workload, result.Variant, result.Scenario, float64(result.DiskBytes)/1e6)
		default:
			wall := benchmarks.Sorted(result.Runs, func(run benchmarks.Run) float64 { return run.WallMS })
			cpu := benchmarks.Sorted(result.Runs, func(run benchmarks.Run) float64 { return run.UserMS + run.SystemMS })
			tree := benchmarks.Sorted(result.Runs, func(run benchmarks.Run) float64 { return float64(run.TreeRSSKB) / 1024 })
			largest := benchmarks.Sorted(result.Runs, func(run benchmarks.Run) float64 { return float64(run.MaxRSSKB) / 1024 })
			picoOwned := ""
			if result.PicoOwned {
				picoOwned = "yes"
			}
			bytesServed := benchmarks.Sorted(result.Runs, func(run benchmarks.Run) float64 { return float64(run.BytesServed) / 1e6 })
			fmt.Fprintf(&page, "| %s | %s | %s | %s | %.0f (%.0f-%.0f) | %.0f | %.0f | %.0f | %.1f MB | %s |\n",
				result.Workload, result.Variant, result.Scenario, picoOwned, benchmarks.Median(wall), wall[0], wall[len(wall)-1], benchmarks.Median(cpu), benchmarks.Median(tree), benchmarks.Median(largest), benchmarks.Median(bytesServed), result.Outcome)
		}
	}
	return page.String()
}
