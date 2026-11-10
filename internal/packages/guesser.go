package packages

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/version"
)

// VersionData is a guessed root version. Commit is empty when the VCS gives none.
type VersionData struct {
	Version, PrettyVersion, Commit       string
	FeatureVersion, FeaturePrettyVersion string
}

// Guesser is Composer's VersionGuesser: it reads the root package's version from the git, Mercurial,
// fossil or Subversion checkout it lives in.
type Guesser struct {
	// Environ is the environment the VCS commands start from; nil is the process environment.
	Environ []string
	// Warn receives git's ownership refusal and guessing goes on, as Composer does with an IO.
	// Without it the refusal is an error.
	Warn func(message string)
}

// Guess returns the version of the checkout at dir, or nil when no VCS knows it.
func (g Guesser) Guess(ctx context.Context, config *phpjson.Array, dir string) (*VersionData, error) {
	r := &vcs{ctx: ctx, dir: dir, environ: g.Environ, warn: g.Warn}
	if r.environ == nil {
		r.environ = os.Environ()
	}
	r.cleanGitEnv()

	if data, err := r.gitVersion(config); err != nil || data.Version != "" {
		return postprocess(data), err
	}
	if data, ok := r.hgVersion(); ok {
		return postprocess(data), nil
	}
	if data := r.fossilVersion(); data.Version != "" {
		return postprocess(data), nil
	}
	data, ok, err := r.svnVersion(config)
	if err != nil || !ok {
		return nil, err
	}
	return postprocess(data), nil
}

var nineSevensDev = regexp.MustCompile(`\.9{7}`)

func postprocess(data VersionData) *VersionData {
	if data.FeatureVersion != "" && data.FeatureVersion == data.Version && data.FeaturePrettyVersion == data.PrettyVersion {
		data.FeatureVersion, data.FeaturePrettyVersion = "", ""
	}
	if strings.HasSuffix(data.Version, "-dev") && nineSevensDev.MatchString(data.Version) {
		data.PrettyVersion = nineSevens.ReplaceAllString(data.Version, ".x")
	}
	if strings.HasSuffix(data.FeatureVersion, "-dev") && nineSevensDev.MatchString(data.FeatureVersion) {
		data.FeaturePrettyVersion = nineSevens.ReplaceAllString(data.FeatureVersion, ".x")
	}
	return &data
}

var (
	currentBranch  = regexp.MustCompile(`^(?:\* ) *(\(no branch\)|\(detached from \S+\)|\(HEAD detached at \S+\)|\S+) *([a-f0-9]+) .*$`)
	remoteHead     = regexp.MustCompile(`^ *.+/HEAD `)
	listedBranch   = regexp.MustCompile(`^(?:\* )? *((?:remotes/(?:origin|upstream)/)?[^\s/]+) *([a-f0-9]+) .*$`)
	remotePrefix   = regexp.MustCompile(`^remotes/\S+/`)
	commitHeader   = regexp.MustCompile(`(?m)^commit [a-f0-9]{40}\n?`)
	gitVersionLine = regexp.MustCompile(`(?m)^git version (\d+(?:\.\d+)+)`)
	lineBreak      = regexp.MustCompile(`\r?\n`)
)

func (r *vcs) gitVersion(config *phpjson.Array) (VersionData, error) {
	var data VersionData
	detached := false
	if out, ok := r.run("git", "branch", "-a", "--no-color", "--no-abbrev", "-v"); ok {
		var branches []string
		feature := false
		for _, line := range splitLines(out) {
			if m := currentBranch.FindStringSubmatch(line); phpjson.Truthy(line) && m != nil {
				if m[1] == "(no branch)" || strings.HasPrefix(m[1], "(detached ") || strings.HasPrefix(m[1], "(HEAD detached at") {
					data.Version = "dev-" + m[2]
					data.PrettyVersion = data.Version
					feature, detached = true, true
				} else {
					data.Version = version.NormalizeBranch(m[1])
					data.PrettyVersion = "dev-" + m[1]
					var err error
					if feature, err = r.isFeatureBranch(config, m[1]); err != nil {
						return data, err
					}
				}
				data.Commit = m[2]
			}
			if phpjson.Truthy(line) && !remoteHead.MatchString(line) {
				if m := listedBranch.FindStringSubmatch(line); m != nil {
					branches = append(branches, m[1])
				}
			}
		}
		if feature {
			data.FeatureVersion, data.FeaturePrettyVersion = data.Version, data.PrettyVersion
			var err error
			data.Version, data.PrettyVersion, err = r.featureVersion(config, data.Version, branches, func(candidate, branch string) []string {
				return []string{"git", "rev-list", candidate + ".." + branch}
			})
			if err != nil {
				return data, err
			}
		}
	}
	if strings.Contains(r.stderr, "fatal: detected dubious ownership") {
		message := `The repository at "` + r.dir + `" does not have the correct ownership and git refuses to use it:` + eol() + eol() + r.stderr
		if r.warn == nil {
			return data, errors.New(message)
		}
		r.warn(message)
	}

	if data.Version == "" || detached {
		if out, ok := r.run("git", "describe", "--exact-match", "--tags"); ok {
			tag := strings.Trim(out, phpTrimChars)
			if normalized, err := version.Normalize(tag); err == nil {
				data.Version, data.PrettyVersion = normalized, tag
				data.FeatureVersion, data.FeaturePrettyVersion = "", ""
			}
		}
	}

	if data.Commit == "" {
		args := []string{"git", "rev-list"}
		if r.gitAtLeast("2.33.0-rc0") {
			args = append(args, "--no-commit-header")
		}
		args = append(args, "--format=%H", "-n1", "HEAD")
		if r.gitAtLeast("2.10.0-rc0") {
			args = append(args, "--no-show-signature")
		}
		if out, ok := r.run(args...); ok {
			if !r.gitAtLeast("2.33.0-rc0") {
				out = commitHeader.ReplaceAllString(out, "")
			}
			data.Commit = strings.Trim(out, phpTrimChars)
			if !phpjson.Truthy(data.Commit) {
				data.Commit = ""
			}
		}
	}
	return data, nil
}

// hgVersion reads the Mercurial branch. For a feature branch, Composer looks for the nearest version
// branch through its Mercurial driver, which Pico does not have yet; it keeps the feature branch.
func (r *vcs) hgVersion() (VersionData, bool) {
	out, ok := r.run("hg", "branch")
	if !ok {
		return VersionData{}, false
	}
	branch := strings.Trim(out, phpTrimChars)
	v := version.NormalizeBranch(branch)
	if v == version.DefaultBranchAlias {
		return VersionData{Version: v, PrettyVersion: "dev-" + branch}, true
	}
	if !strings.HasPrefix(v, "dev-") {
		return VersionData{Version: v, PrettyVersion: v}, true
	}
	return VersionData{Version: v, PrettyVersion: v, FeatureVersion: v, FeaturePrettyVersion: v}, true
}

func (r *vcs) fossilVersion() VersionData {
	var data VersionData
	if out, ok := r.run("fossil", "branch", "list"); ok {
		branch := strings.Trim(out, phpTrimChars)
		data.Version, data.PrettyVersion = version.NormalizeBranch(branch), "dev-"+branch
	}
	if out, ok := r.run("fossil", "tag", "list"); ok {
		tag := strings.Trim(out, phpTrimChars)
		if normalized, err := version.Normalize(tag); err == nil {
			data.Version, data.PrettyVersion = normalized, tag
		}
	}
	return data
}

func (r *vcs) svnVersion(config *phpjson.Array) (VersionData, bool, error) {
	out, ok := r.run("svn", "info", "--xml")
	if !ok {
		return VersionData{}, false, nil
	}
	path := func(key, fallback string) string {
		if config.Isset(key) {
			return pregQuote(phpjson.ToString(get(config, key)))
		}
		return fallback
	}
	trunk, branches, tags := path("trunk-path", "trunk"), path("branches-path", "branches"), path("tags-path", "tags")
	pattern, err := regexp.Compile(`<url>.*/(` + trunk + `|(` + branches + `|` + tags + `)/(.*))</url>`)
	if err != nil {
		return VersionData{}, false, err
	}
	m := pattern.FindStringSubmatchIndex(out)
	if m == nil {
		return VersionData{}, false, nil
	}
	if m[4] >= 0 && m[6] >= 0 {
		if dir := out[m[4]:m[5]]; dir == branches || dir == tags {
			name := out[m[6]:m[7]]
			return VersionData{Version: version.NormalizeBranch(name), PrettyVersion: "dev-" + name}, true, nil
		}
	}
	pretty := strings.Trim(out[m[2]:m[3]], phpTrimChars)
	if pretty == "trunk" {
		return VersionData{Version: "dev-trunk", PrettyVersion: pretty}, true, nil
	}
	normalized, err := version.Normalize(pretty)
	if err != nil {
		return VersionData{}, false, err
	}
	return VersionData{Version: normalized, PrettyVersion: pretty}, true, nil
}

// featureVersion is guessFeatureVersion: the version branch nearest to the feature branch, by the
// length of the VCS's list of commits between them.
func (r *vcs) featureVersion(config *phpjson.Array, v string, branches []string, command func(candidate, branch string) []string) (string, string, error) {
	pretty := v
	if phpjson.Path(config, "extra", "branch-alias", v) != nil && !strings.Contains(phpjson.MustEncode(config, 0), `"self.version"`) {
		return v, pretty, nil
	}
	branch := strings.TrimPrefix(v, "dev-")
	if feature, err := r.isFeatureBranch(config, branch); err != nil || !feature {
		return v, pretty, err
	}

	slices.SortStableFunc(branches, func(a, b string) int {
		aRemote, bRemote := strings.HasPrefix(a, "remotes/"), strings.HasPrefix(b, "remotes/")
		if aRemote != bRemote {
			if aRemote {
				return 1
			}
			return -1
		}
		return strnatcmp(b, a, true)
	})

	type candidate struct {
		index   int
		version string
	}
	var candidates []candidate
	for i, name := range branches {
		candidateVersion := remotePrefix.ReplaceAllString(name, "")
		if name == branch {
			continue
		}
		if feature, err := r.isFeatureBranch(config, candidateVersion); err != nil || feature {
			if err != nil {
				return v, pretty, err
			}
			continue
		}
		candidates = append(candidates, candidate{i, candidateVersion})
	}

	// Composer runs up to 30 at once and takes the shortest list, the later branch on a tie. It checks
	// finished jobs in start order and cancels the rest at the first empty list.
	lengths := make([]int, len(candidates))
	var wg sync.WaitGroup
	limit := make(chan struct{}, 30)
	for i, c := range candidates {
		wg.Go(func() {
			limit <- struct{}{}
			defer func() { <-limit }()
			args := command(branches[c.index], branch)
			out, ok := r.output(args...)
			lengths[i] = -1
			if ok {
				lengths[i] = len(out)
			}
		})
	}
	wg.Wait()

	best, bestIndex := -1, -1
	for i, c := range candidates {
		if lengths[i] < 0 {
			continue
		}
		if best < 0 || lengths[i] < best || lengths[i] == best && bestIndex < c.index {
			best, bestIndex = lengths[i], c.index
			v, pretty = version.NormalizeBranch(c.version), "dev-"+c.version
			if best == 0 {
				break
			}
		}
	}
	return v, pretty, nil
}

// isFeatureBranch reports whether a branch is not a version, default or configured non-feature branch.
// The pattern is compiled on first use, as Composer only reads non-feature-branches when it checks one.
func (r *vcs) isFeatureBranch(config *phpjson.Array, branch string) (bool, error) {
	if r.nonFeature == nil {
		custom := ""
		if names, ok := get(config, "non-feature-branches").(*phpjson.Array); ok && names.Len() > 0 {
			parts := make([]string, 0, names.Len())
			for _, name := range names.Values() {
				parts = append(parts, phpjson.ToString(name))
			}
			custom = strings.Join(parts, "|")
		}
		pattern, err := regexp.Compile(`^(` + custom + `|master|main|latest|next|current|support|tip|trunk|default|develop|\d+\..+)$`)
		if err != nil {
			// RE2 has no lookarounds or backreferences, which PCRE accepts.
			return false, errors.New(`non-feature-branches "` + custom + `" is not a pattern Pico can use: ` + err.Error())
		}
		r.nonFeature = pattern
	}
	return !r.nonFeature.MatchString(branch), nil
}

type vcs struct {
	ctx     context.Context
	dir     string
	environ []string
	stderr  string
	git     string
	warn    func(string)
	// nonFeature is the compiled non-feature-branches pattern.
	nonFeature *regexp.Regexp
}

// cleanGitEnv is GitUtil::cleanEnv: no credential prompts, no hook variables, C messages.
func (r *vcs) cleanGitEnv() {
	if out, ok := r.output("git", "--version"); ok {
		if m := gitVersionLine.FindStringSubmatch(out); m != nil {
			r.git = m[1]
		}
	}
	if r.gitAtLeast("2.3.0") {
		r.environ = setEnv(r.environ, "GIT_TERMINAL_PROMPT", "0")
	} else {
		r.environ = setEnv(r.environ, "GIT_ASKPASS", "echo")
	}
	for _, name := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if value, ok := lookupEnv(r.environ, name); ok && phpjson.Truthy(value) {
			r.environ = unsetEnv(r.environ, name)
		}
	}
	r.environ = setEnv(r.environ, "LANGUAGE", "C")
	r.environ = unsetEnv(r.environ, "DYLD_LIBRARY_PATH")
}

func (r *vcs) gitAtLeast(min string) bool {
	return r.git != "" && version.VersionCompare(r.git, min, ">=")
}

// run executes a command in the checkout, keeping its error output as ProcessExecutor does.
func (r *vcs) run(args ...string) (string, bool) {
	out, stderr, ok := r.exec(args...)
	r.stderr = stderr
	return out, ok
}

// output executes a command without recording its error output, for concurrent use.
func (r *vcs) output(args ...string) (string, bool) {
	out, _, ok := r.exec(args...)
	return out, ok
}

func (r *vcs) exec(args ...string) (string, string, bool) {
	program, err := lookPath(args[0], r.environ)
	if err != nil {
		return "", "", false
	}
	cmd := exec.CommandContext(r.ctx, program, args[1:]...) // #nosec G204 -- fixed VCS commands.
	cmd.Dir = r.dir
	cmd.Env = r.environ
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	return stdout.String(), stderr.String(), err == nil
}

// lookPath finds a program on the PATH of the environment the commands run in.
func lookPath(name string, environ []string) (string, error) {
	path, ok := lookupEnv(environ, "PATH")
	if !ok {
		return exec.LookPath(name)
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		if program, err := exec.LookPath(filepath.Join(dir, name)); err == nil {
			return program, nil
		}
	}
	return "", exec.ErrNotFound
}

// splitLines is ProcessExecutor::splitLines.
func splitLines(output string) []string {
	output = strings.Trim(output, phpTrimChars)
	if output == "" {
		return nil
	}
	return lineBreak.Split(output, -1)
}

func lookupEnv(environ []string, name string) (string, bool) {
	for _, entry := range slices.Backward(environ) {
		if key, value, ok := strings.Cut(entry, "="); ok && key == name {
			return value, true
		}
	}
	return "", false
}

func setEnv(environ []string, name, value string) []string {
	return append(unsetEnv(environ, name), name+"="+value)
}

func unsetEnv(environ []string, name string) []string {
	return slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		key, _, _ := strings.Cut(entry, "=")
		return key == name
	})
}

// pregQuote is preg_quote with "#" as the delimiter.
func pregQuote(s string) string {
	var b strings.Builder
	for i := range len(s) {
		c := s[i]
		switch {
		case c == 0:
			b.WriteString(`\000`)
		case strings.IndexByte(`.\+*?[^]$(){}=!<>|:-#/`, c) >= 0:
			b.WriteByte('\\')
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// strnatcmp is PHP's strnatcmp_ex: digit runs compare as numbers, or left-aligned after a leading zero.
func strnatcmp(a, b string, caseInsensitive bool) int {
	if a == "" || b == "" {
		return cmp.Compare(len(a), len(b))
	}
	ai, bi := 0, 0
	leading := true
	for {
		if leading {
			for ai+1 < len(a) && a[ai] == '0' && isDigit(a[ai+1]) {
				ai++
			}
			for bi+1 < len(b) && b[bi] == '0' && isDigit(b[bi+1]) {
				bi++
			}
			leading = false
		}
		for ai < len(a) && isSpace(a[ai]) {
			ai++
		}
		for bi < len(b) && isSpace(b[bi]) {
			bi++
		}
		ca, cb := byteAt(a, ai), byteAt(b, bi)
		if isDigit(ca) && isDigit(cb) {
			var result int
			if ca == '0' || cb == '0' {
				result, ai, bi = compareLeft(a, ai, b, bi)
			} else {
				result, ai, bi = compareRight(a, ai, b, bi)
			}
			switch {
			case result != 0:
				return result
			case ai == len(a) && bi == len(b):
				return 0
			case ai == len(a):
				return -1
			case bi == len(b):
				return 1
			}
			ca, cb = a[ai], b[bi]
		}
		if caseInsensitive {
			ca, cb = upper(ca), upper(cb)
		}
		if ca != cb {
			return cmp.Compare(int(ca), int(cb))
		}
		ai++
		bi++
		switch {
		case ai >= len(a) && bi >= len(b):
			return 0
		case ai >= len(a):
			return -1
		case bi >= len(b):
			return 1
		}
	}
}

// compareRight compares right-aligned digit runs: the longer run wins, then the first difference.
func compareRight(a string, ai int, b string, bi int) (int, int, int) {
	bias := 0
	for ; ; ai, bi = ai+1, bi+1 {
		aDigit, bDigit := ai < len(a) && isDigit(a[ai]), bi < len(b) && isDigit(b[bi])
		switch {
		case !aDigit && !bDigit:
			return bias, ai, bi
		case !aDigit:
			return -1, ai, bi
		case !bDigit:
			return 1, ai, bi
		case bias == 0 && a[ai] != b[bi]:
			bias = cmp.Compare(int(a[ai]), int(b[bi]))
		}
	}
}

// compareLeft compares left-aligned digit runs: the first difference wins.
func compareLeft(a string, ai int, b string, bi int) (int, int, int) {
	for ; ; ai, bi = ai+1, bi+1 {
		aDigit, bDigit := ai < len(a) && isDigit(a[ai]), bi < len(b) && isDigit(b[bi])
		switch {
		case !aDigit && !bDigit:
			return 0, ai, bi
		case !aDigit:
			return -1, ai, bi
		case !bDigit:
			return 1, ai, bi
		case a[ai] != b[bi]:
			return cmp.Compare(int(a[ai]), int(b[bi])), ai, bi
		}
	}
}

func byteAt(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return 0
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isSpace(c byte) bool { return c == ' ' || c >= '\t' && c <= '\r' }

func upper(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - 'a' + 'A'
	}
	return c
}
