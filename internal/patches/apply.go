package patches

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/ui"
)

// patcher applies patches as the plugin's GitPatcher and GitInitPatcher do. The FreeformPatcher, which
// runs a command the patch names, is not supported.
type patcher struct {
	ctx      context.Context
	out      Output
	git      *gitutil.Git
	disabled []string
}

// apply is Patcher::applyPatch: the first patcher that applies the patch wins.
func (a *patcher) apply(p *Patch, dir string) bool {
	for _, try := range []struct {
		class string
		run   func(*Patch, string) bool
	}{
		{gitPatcher, a.gitApply},
		{gitInitPatcher, a.gitInitApply},
	} {
		if slices.Contains(a.disabled, try.class) {
			a.out.WriteAt(ui.Verbose, "<info>  - Skipping patcher "+try.class+"</info>")
			continue
		}
		if try.run(p, dir) {
			return true
		}
	}
	return false
}

// gitApply is GitPatcher::apply: a dry run first, then git apply in a directory that is a git repository.
func (a *patcher) gitApply(p *Patch, dir string) bool {
	if !isDir(filepath.Join(dir, ".git")) {
		a.out.WriteAt(ui.Verbose, dir+" is not a git repo. Skipping Git patcher.")
		return false
	}
	depth := "-p" + strconv.FormatInt(*p.Depth, 10)
	_, stderr, ok := a.run("git", "-C", dir, "apply", "--check", "--verbose", depth, p.localPath)
	if !ok || strings.HasPrefix(stderr, "Skipped") {
		return false
	}
	_, _, ok = a.run("git", "-C", dir, "apply", depth, "--verbose", p.localPath)
	return ok
}

// gitInitApply is GitInitPatcher::apply: a temporary repository, so git applies paths from dir even when
// the project itself is a repository.
func (a *patcher) gitInitApply(p *Patch, dir string) bool {
	gitDir := filepath.Join(dir, ".git")
	if isDir(gitDir) {
		return false
	}
	a.out.WriteAt(ui.Verbose, "Creating temporary git repo in "+dir+" to apply patch")
	if _, _, ok := a.run("git", "-C", dir, "init"); !ok {
		return false
	}
	ok := a.gitApply(p, dir)
	if err := os.RemoveAll(gitDir); err != nil {
		return false
	}
	return ok
}

func (a *patcher) run(args ...string) (string, string, bool) {
	a.out.WriteAt(ui.Verbose, "<comment>"+ui.Escape(strings.Join(args, " "))+"</comment>")
	stdout, stderr, ok := a.git.Run(a.ctx, "", args...)
	if output := strings.TrimRight(stdout+stderr, "\n"); output != "" {
		a.out.WriteAt(ui.Verbose, ui.Escape(output))
	}
	return stdout, stderr, ok
}

func isDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
