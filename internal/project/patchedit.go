package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/gitutil"
	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/patches"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/store"
	"github.com/WendellAdriel/pico/internal/ui"
)

// editRecord sits in an edit folder's .git, naming the package and the git tree of its files before editing.
type editRecord struct {
	Package string `json:"package"`
	Tree    string `json:"tree"`
}

const editRecordName = "pico-patch.json"

// DefaultPatchDescription describes a patch that patch-commit writes when no description is given.
const DefaultPatchDescription = "Changes made with pico patch"

// StartPatch copies an installed package, with the patches it already has, into a folder to edit, and
// returns the folder. CommitPatch turns the edits into a patch.
func (p *Project) StartPatch(name string) (string, error) {
	pkg, err := p.Local.FindPackage(name, nil)
	if err != nil {
		return "", err
	}
	if pkg == nil {
		return "", fmt.Errorf("Package %s is not installed.", name)
	}
	if data := pkg.Data(); data.DistType != nil && *data.DistType == "path" && (data.InstallationSource == nil || *data.InstallationSource == "dist") {
		return "", fmt.Errorf("%s is a path package. Edit its folder instead, as Pico does not patch path packages.", pkg.PrettyName())
	}
	if pkg.Data().PackageType() == "metapackage" {
		return "", fmt.Errorf("%s is a metapackage, which has no files to patch.", pkg.PrettyName())
	}
	src := filepath.Join(p.VendorDir, pkg.PrettyName())
	if !fsutil.Exists(src) {
		return "", fmt.Errorf("The files of %s are missing from %s. Run pico install first.", pkg.PrettyName(), src)
	}
	dir := filepath.Join(p.VendorDir, install.PicoDir, "patch", pkg.PrettyName())
	if fsutil.Exists(dir) {
		return "", fmt.Errorf("%s is already being edited in %s. Run pico patch-commit on that folder, or delete it to start again.", pkg.PrettyName(), dir)
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o777); err != nil {
		return "", err
	}
	if err := store.MaterializeTree(src, dir, store.Copy); err != nil {
		return "", err
	}
	// A source install's own repository would hide the edits from the one made here.
	if err := os.RemoveAll(filepath.Join(dir, ".git")); err != nil {
		return "", err
	}
	definers, err := patches.DependencyDefiners(p.Paths.Composer, pkg.Name())
	if err != nil {
		return "", err
	}
	if len(definers) > 0 {
		source := "Patches defined by " + strings.Join(definers, ", ")
		if len(definers) == 1 && definers[0] == pkg.Name() {
			source = "Patches " + pkg.PrettyName() + " defines for itself"
		}
		p.warn(ui.Warning("<warning>"+pkg.PrettyName()+" also gets patches defined by "+strings.Join(definers, ", ")+". Those apply after the patch made here, so it may not apply if it changes the same lines.</warning>",
			ui.Escape(pkg.PrettyName()+" has other patches"),
			ui.Escape(source+" apply after this one, so it may fail if they change the same lines.")))
	}
	git := gitutil.New(p.Ctx, p.Environ)
	tree, err := snapshot(git, p, dir, "init", "--quiet")
	if err != nil {
		return "", err
	}
	record, err := json.Marshal(editRecord{Package: pkg.Name(), Tree: tree})
	if err != nil {
		return "", err
	}
	return dir, os.WriteFile(filepath.Join(dir, ".git", editRecordName), record, 0o666)
}

// CommitPatch writes the edits made in dir as a new patch under patches/ and adds it to the patches
// file, the plugin's patches.json unless its patches-file setting names another. It returns the
// package's name and the patch's path. The caller then reinstalls the package to apply it.
func (p *Project) CommitPatch(dir, description string) (string, string, error) {
	data, err := os.ReadFile(filepath.Join(dir, ".git", editRecordName)) // #nosec G304 -- a folder pico patch made.
	if err != nil {
		return "", "", fmt.Errorf("%s is not a folder that pico patch made.", dir)
	}
	var record editRecord
	if err := json.Unmarshal(data, &record); err != nil || record.Package == "" || record.Tree == "" {
		return "", "", fmt.Errorf("%s is not a folder that pico patch made.", dir)
	}
	git := gitutil.New(p.Ctx, p.Environ)
	if _, err := snapshot(git, p, dir); err != nil {
		return "", "", err
	}
	diff, stderr, ok := git.Run(p.Ctx, dir, append(slices.Clone(editSettings), "diff", "--cached", "--binary", "--no-color", "--no-ext-diff", "--no-renames", "--src-prefix=a/", "--dst-prefix=b/", record.Tree)...)
	if !ok {
		return "", "", errors.New("git diff failed in " + dir + ":\n" + stderr)
	}
	if diff == "" {
		return "", "", fmt.Errorf("There are no changes to %s in %s.", record.Package, dir)
	}

	extra, _ := phpjson.Path(p.Manifest, "extra").(*phpjson.Array)
	patchesFile := patches.ReadConfig(extra, p.Getenv).PatchesFile
	if patchesFile == "" {
		return "", "", errors.New("The patches-file setting is empty, so the patch cannot be recorded.")
	}
	if !filepath.IsAbs(patchesFile) {
		patchesFile = filepath.Join(p.Dir, patchesFile)
	}
	url, path, err := p.newPatchPath(record.Package)
	if err != nil {
		return "", "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return "", "", err
	}
	if err := os.WriteFile(path, []byte(diff), 0o666); err != nil {
		return "", "", err
	}
	if err := recordPatch(patchesFile, record.Package, description, url); err != nil {
		_ = os.Remove(path)
		return "", "", err
	}
	if err := os.RemoveAll(dir); err != nil {
		return "", "", err
	}
	removeEmptyParents(dir, filepath.Join(p.VendorDir, install.PicoDir, "patch"))
	return record.Package, path, nil
}

// removeEmptyParents removes the folders above dir up to root, root included, while they are empty.
func removeEmptyParents(dir, root string) {
	for parent := filepath.Dir(dir); strings.HasPrefix(parent, root); parent = filepath.Dir(parent) {
		if os.Remove(parent) != nil || parent == root {
			return
		}
	}
}

// editSettings keep the user's git settings from changing line endings or file names in a patch.
var editSettings = []string{"git", "-c", "core.autocrlf=false", "-c", "core.safecrlf=false", "-c", "core.quotepath=false"}

// snapshot stages every file in dir, ignored ones too, after running the git command before when given,
// and returns the tree they make.
func snapshot(git *gitutil.Git, p *Project, dir string, before ...string) (string, error) {
	for _, args := range [][]string{before, {"add", "--all", "--force", "."}, {"write-tree"}} {
		if len(args) == 0 {
			continue
		}
		stdout, stderr, ok := git.Run(p.Ctx, dir, append(slices.Clone(editSettings), args...)...)
		if !ok {
			return "", fmt.Errorf("git %s failed in %s:\n%s", args[0], dir, stderr)
		}
		if args[0] == "write-tree" {
			return strings.TrimSpace(stdout), nil
		}
	}
	return "", nil
}

// newPatchPath names a new patch file: patches/<vendor>-<name>.patch, numbered when that file exists.
func (p *Project) newPatchPath(name string) (url, path string, err error) {
	base := strings.ReplaceAll(name, "/", "-")
	for n := 1; ; n++ {
		file := base + ".patch"
		if n > 1 {
			file = base + "-" + strconv.Itoa(n) + ".patch"
		}
		path := filepath.Join(p.Dir, "patches", file)
		if !fsutil.Exists(path) {
			return "patches/" + file, path, nil
		}
	}
}

// recordPatch adds a patch to the patches file, creating it when missing. A package whose patches use the
// expanded format gets another entry; otherwise the description maps to the URL.
func recordPatch(file, name, description, url string) error {
	root := phpjson.NewArray()
	if data, err := os.ReadFile(file); err == nil { // #nosec G304 -- the project's patches file.
		decoded, err := phpjson.Decode(data, true)
		if err != nil {
			return fmt.Errorf("%s does not contain valid JSON: %w", file, err)
		}
		if root, _ = decoded.(*phpjson.Array); root == nil {
			return fmt.Errorf("%s must contain a JSON object.", file)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	all, _ := phpjson.Path(root, "patches").(*phpjson.Array)
	if all == nil {
		all = phpjson.NewObject()
		root.SetString("patches", all)
	}
	list, _ := phpjson.Path(all, name).(*phpjson.Array)
	if list == nil {
		list = phpjson.NewObject()
		all.SetString(name, list)
	}
	if first, _ := list.Get(phpjson.IntKey(0)); first != nil && list.IsList() {
		entry := phpjson.NewObject()
		entry.SetString("description", description)
		entry.SetString("url", url)
		list.Append(entry)
	} else {
		unique := description
		for n := 2; list.Has(unique); n++ {
			unique = description + " (" + strconv.Itoa(n) + ")"
		}
		list.SetString(unique, url)
	}
	encoded, err := phpjson.Encode(root, phpjson.ComposerFlags)
	if err != nil {
		return err
	}
	return fsutil.SafeFilePutContents(file, []byte(encoded+"\n"), 0o666)
}
