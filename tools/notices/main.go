// Command notices writes THIRD_PARTY_NOTICES.md: the license of every Go module the release binaries are
// built from, the Go standard library's, and those of Composer and the PHP libraries in the runtime the
// binary embeds. Run it from the repository root after a dependency or runtime change.
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/release"
)

// File is the generated file, at the repository root.
const File = "THIRD_PARTY_NOTICES.md"

var licenseName = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice)(\.md|\.txt)?$`)

func main() {
	text, err := Notices()
	if err == nil {
		err = os.WriteFile(File, []byte(text), 0o644) // #nosec G306 -- a public file of the repository.
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// Notices builds the file's content from the module cache and the embedded runtime.
func Notices() (string, error) {
	var b strings.Builder
	b.WriteString("# Third-party notices\n\nPico's release binaries contain the following software. Each section names it and gives its license\nnotice. Pico's own license is in LICENSE.\n")
	goroot, err := goEnv("GOROOT")
	if err != nil {
		return "", err
	}
	if err := section(&b, "The Go standard library", goroot); err != nil {
		return "", err
	}
	modules, err := modules()
	if err != nil {
		return "", err
	}
	for _, m := range modules {
		if err := section(&b, m.path+" "+m.version, m.dir); err != nil {
			return "", err
		}
	}
	if err := runtimeNotices(&b); err != nil {
		return "", err
	}
	return b.String(), nil
}

type module struct{ path, version, dir string }

// modules lists the non-main modules compiled into any release binary.
func modules() ([]module, error) {
	seen := map[string]module{}
	for _, t := range release.Targets {
		// #nosec G204 -- go and its arguments are fixed.
		cmd := exec.CommandContext(context.Background(), "go", "list", "-deps", "-f", "{{with .Module}}{{if not .Main}}{{.Path}}\t{{.Version}}\t{{.Dir}}{{end}}{{end}}", "./cmd/pico")
		cmd.Env = append(os.Environ(), "GOOS="+t.OS, "GOARCH="+t.Arch, "CGO_ENABLED=0", "GOFLAGS=")
		cmd.Stderr = os.Stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list for %s/%s: %w", t.OS, t.Arch, err)
		}
		for line := range strings.Lines(string(out)) {
			fields := strings.Split(strings.TrimSpace(line), "\t")
			if len(fields) == 3 {
				seen[fields[0]] = module{fields[0], fields[1], fields[2]}
			}
		}
	}
	list := make([]module, 0, len(seen))
	for _, m := range seen {
		list = append(list, m)
	}
	slices.SortFunc(list, func(a, b module) int { return strings.Compare(a.path, b.path) })
	return list, nil
}

// section writes a heading and every license or notice file at the root of dir.
func section(b *strings.Builder, title, dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	found := false
	for _, e := range entries {
		if e.IsDir() || !licenseName.MatchString(e.Name()) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name())) // #nosec G304 -- a file of the module cache.
		if err != nil {
			return err
		}
		if !found {
			fmt.Fprintf(b, "\n## %s\n", title)
		}
		found = true
		writeText(b, e.Name(), data)
	}
	if !found {
		return fmt.Errorf("%s has no license file in %s", title, dir)
	}
	return nil
}

// runtimeNotices writes the license files of the runtime: Composer's at its root and each vendored
// library's under vendor/.
func runtimeNotices(b *strings.Builder) error {
	data, err := os.ReadFile(filepath.Join("internal", "composerruntime", "composer.tar.gz"))
	if err != nil {
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	files := map[string][]byte{}
	packages := map[string]bool{}
	r := tar.NewReader(gz)
	for {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		if parts := strings.Split(h.Name, "/"); len(parts) > 3 && parts[0] == "vendor" {
			packages[parts[0]+"/"+parts[1]+"/"+parts[2]] = true
		}
		dir, name := path.Split(h.Name)
		owner := strings.TrimSuffix(dir, "/")
		if !licenseName.MatchString(name) || (owner != "" && strings.Count(owner, "/") != 2) {
			continue
		}
		if owner != "" && !strings.HasPrefix(owner, "vendor/") {
			continue
		}
		content, err := io.ReadAll(r)
		if err != nil {
			return err
		}
		files[h.Name] = content
	}
	for pkg := range packages {
		licensed := false
		for name := range files {
			licensed = licensed || strings.HasPrefix(name, pkg+"/")
		}
		if !licensed {
			return fmt.Errorf("the runtime's %s has no license file", pkg)
		}
	}
	names := slices.Sorted(func(yield func(string) bool) {
		for name := range files {
			if !yield(name) {
				return
			}
		}
	})
	if len(names) == 0 {
		return errors.New("the runtime holds no license files")
	}
	b.WriteString("\n## Composer\n\nPico follows Composer's behavior, and the binary embeds a trimmed copy of the pinned Composer release, which\nscripts and plugins run on.\n")
	for _, name := range names {
		dir, file := path.Split(name)
		if dir == "" {
			writeText(b, file, files[name])
		}
	}
	for _, name := range names {
		dir, file := path.Split(name)
		if dir != "" {
			fmt.Fprintf(b, "\n## %s (in Composer's runtime)\n", strings.TrimPrefix(strings.TrimSuffix(dir, "/"), "vendor/"))
			writeText(b, file, files[name])
		}
	}
	return nil
}

func writeText(b *strings.Builder, name string, data []byte) {
	fmt.Fprintf(b, "\n%s:\n\n````text\n%s\n````\n", name, strings.TrimRight(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n"))
}

func goEnv(name string) (string, error) {
	out, err := exec.CommandContext(context.Background(), "go", "env", name).Output() // #nosec G204 -- a fixed go env query.
	return strings.TrimSpace(string(out)), err
}
