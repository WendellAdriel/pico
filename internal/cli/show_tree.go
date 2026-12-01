package cli

import (
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/packages"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/version"
)

// treeColors are the colors show --tree gives each level, as Composer's initStyles defines them.
var treeColors = []string{"green", "yellow", "cyan", "magenta", "blue"}

// undecoratedTree draws the tree in ASCII when stdout shows no colors.
var undecoratedTree = strings.NewReplacer("└", "`-", "├", "|-", "──", "-", "│", "|")

// writeTreeList prints the tree of every package the root requires directly, sorted as Composer sorts
// packages by their unique name.
func (s *show) writeTreeList() error {
	rootRequires := s.rootRequires()
	pkgs, err := s.repo.Packages()
	if err != nil {
		return err
	}
	pkgs = slices.Clone(pkgs)
	slices.SortStableFunc(pkgs, func(a, b packages.Interface) int { return strings.Compare(packageString(a), packageString(b)) })
	var trees []*phpjson.Array
	for _, pkg := range pkgs {
		if !slices.Contains(rootRequires, pkg.Name()) {
			continue
		}
		tree, err := s.packageTree(pkg)
		if err != nil {
			return err
		}
		trees = append(trees, tree)
	}
	return s.writeTrees(trees)
}

// packageString is BasePackage::__toString, the unique name, which an alias follows with what it aliases.
func packageString(pkg packages.Interface) string {
	if alias, ok := pkg.(*packages.Alias); ok {
		return packages.UniqueName(pkg) + " (alias of " + alias.AliasOf().Version() + ")"
	}
	return packages.UniqueName(pkg)
}

// writeTrees prints trees as JSON under "installed", or drawn as text.
func (s *show) writeTrees(trees []*phpjson.Array) error {
	if s.format == "json" {
		list := phpjson.NewArray()
		for _, tree := range trees {
			list.Append(tree)
		}
		view := phpjson.NewArray()
		view.SetString("installed", list)
		return s.writeJSON(view)
	}
	if s.view != nil {
		s.drawTrees(trees)
		return nil
	}
	for _, tree := range trees {
		s.displayPackageTree(tree)
	}
	return nil
}

// drawTrees shows each dependency tree in a panel titled with the root package: its description, then its
// requirements on rounded branches with the constraint and the installed version.
func (s *show) drawTrees(trees []*phpjson.Array) {
	io := s.c.IO
	branch, last, pipe := "├─ ", "╰─ ", "│  "
	if io.ASCII {
		branch, last, pipe = "|- ", "`- ", "|  "
	}
	for _, tree := range trees {
		var lines []string
		var draw func(node *phpjson.Array, prefix string, inTree []string)
		draw = func(node *phpjson.Array, prefix string, inTree []string) {
			requires := treeRequires(node)
			for i, require := range requires {
				connector, next := branch, pipe
				if i == len(requires)-1 {
					connector, next = last, "   "
				}
				name := phpjson.ToString(get(require, "name"))
				line := prefix + "<pico-muted>" + connector + "</pico-muted><pico-name>" + ui.Escape(name) + "</pico-name> <pico-muted>" + ui.Escape(phpjson.ToString(get(require, "version"))) + "</pico-muted>"
				if installed := get(require, "installed"); installed != nil {
					line += " " + ui.Escape(phpjson.ToString(installed))
				}
				if slices.Contains(inTree, name) {
					line += " <pico-warning>circular</pico-warning>"
				}
				lines = append(lines, line)
				draw(require, prefix+"<pico-muted>"+next+"</pico-muted>", append(slices.Clone(inTree), name))
			}
		}
		name := phpjson.ToString(get(tree, "name"))
		if description := get(tree, "description"); description != nil && phpjson.ToString(description) != "" {
			lines = append(lines, "<pico-muted>"+ui.Escape(strtok(phpjson.ToString(description)))+"</pico-muted>")
		}
		draw(tree, "", []string{name})
		if len(lines) == 0 {
			lines = append(lines, "<pico-muted>No requirements</pico-muted>")
		}
		s.view.textSection(name+" "+phpjson.ToString(get(tree, "version")), lines)
	}
	s.view.flush()
}

// packageTree is generatePackageTree: the package with each requirement and what that requires in turn.
func (s *show) packageTree(pkg packages.Interface) (*phpjson.Array, error) {
	children := phpjson.NewArray()
	for _, link := range sortedRequires(pkg) {
		child, err := s.treeChild(link, []string{pkg.Name(), link.Target}, true)
		if err != nil {
			return nil, err
		}
		children.Append(child)
	}
	tree := phpjson.NewArray()
	tree.SetString("name", pkg.PrettyName())
	tree.SetString("version", pkg.PrettyVersion())
	if isComplete(pkg) {
		tree.SetString("description", phpString(pkg.Data().Description))
	} else {
		tree.SetString("description", "")
	}
	if children.Len() > 0 {
		tree.SetString("requires", children)
	}
	return tree, nil
}

// treeChild describes one requirement: its name, constraint and installed version, and, unless it would
// go round a cycle, what the package that meets it requires.
func (s *show) treeChild(link *packages.Link, inTree []string, expand bool) (*phpjson.Array, error) {
	child := phpjson.NewArray()
	child.SetString("name", link.Target)
	child.SetString("version", link.PrettyConstraint)
	installed, err := s.repo.FindPackagesWithReplacersAndProviders(link.Target, nil)
	if err != nil {
		return nil, err
	}
	if len(installed) > 0 {
		pkg := installed[0]
		for {
			alias, ok := pkg.(*packages.Alias)
			if !ok {
				break
			}
			pkg = alias.AliasOf()
		}
		child.SetString("installed", pkg.PrettyVersion())
	}
	if expand {
		deep, err := s.addTree(link, inTree)
		if err != nil {
			return nil, err
		}
		if deep.Len() > 0 {
			child.SetString("requires", deep)
		}
	}
	return child, nil
}

// addTree is ShowCommand::addTree: the requirements of the package that meets link, each expanded
// unless it is already in the branch.
func (s *show) addTree(link *packages.Link, inTree []string) (*phpjson.Array, error) {
	children := phpjson.NewArray()
	constraint := link.Constraint
	if link.PrettyConstraint != "self.version" {
		var err error
		if constraint, err = version.ParseConstraints(link.PrettyConstraint); err != nil {
			return nil, err
		}
	}
	pkg, _, err := s.findPackage(link.Target, constraint, true)
	if err != nil || pkg == nil {
		return children, err
	}
	for _, require := range sortedRequires(pkg) {
		expand := !slices.Contains(inTree, require.Target)
		branch := inTree
		if expand {
			branch = append(slices.Clone(inTree), require.Target)
		}
		child, err := s.treeChild(require, branch, expand)
		if err != nil {
			return nil, err
		}
		children.Append(child)
	}
	return children, nil
}

// sortedRequires is the package's requirements sorted by name, as ksort sorts them.
func sortedRequires(pkg packages.Interface) []*packages.Link {
	links := slices.Clone(pkg.Links(packages.Require))
	slices.SortFunc(links, func(a, b *packages.Link) int { return strings.Compare(a.Target, b.Target) })
	return links
}

// displayPackageTree draws one package and its requirements.
func (s *show) displayPackageTree(tree *phpjson.Array) {
	name, _ := tree.GetString("name")
	ver, _ := tree.GetString("version")
	line := "<info>" + phpjson.ToString(name) + "</info> " + ui.Escape(phpjson.ToString(ver))
	if description, _ := tree.GetString("description"); description != nil {
		line += " " + ui.Escape(strtok(phpjson.ToString(description)))
	}
	s.c.IO.Write(line)

	requires := treeRequires(tree)
	treeBar := "├"
	for j, require := range requires {
		if j == len(requires)-1 {
			treeBar = "└"
		}
		requireName := phpjson.ToString(get(require, "name"))
		s.writeTreeLine(treeBar + "──<fg=" + treeColors[1] + ">" + ui.Escape(requireName) + "</> " + ui.Escape(phpjson.ToString(get(require, "version"))))
		treeBar = strings.ReplaceAll(treeBar, "└", " ")
		s.displayTree(require, []string{phpjson.ToString(name), requireName}, treeBar, 2)
	}
}

// displayTree draws the requirements below one requirement, marking where a cycle stops the branch.
func (s *show) displayTree(pkg *phpjson.Array, inTree []string, previousTreeBar string, level int) {
	previousTreeBar = strings.ReplaceAll(previousTreeBar, "├", "│")
	requires := treeRequires(pkg)
	treeBar := previousTreeBar + "  ├"
	for i, require := range requires {
		if i == len(requires)-1 {
			treeBar = previousTreeBar + "  └"
		}
		requireName := phpjson.ToString(get(require, "name"))
		circular := ""
		if slices.Contains(inTree, requireName) {
			circular = "(circular dependency aborted here)"
		}
		color := treeColors[level%len(treeColors)]
		s.writeTreeLine(strings.TrimRight(treeBar+"──<fg="+color+">"+ui.Escape(requireName)+"</> "+ui.Escape(phpjson.ToString(get(require, "version")))+" "+circular, " \t\n\r\x00\x0B"))
		treeBar = strings.ReplaceAll(treeBar, "└", " ")
		s.displayTree(require, append(slices.Clone(inTree), requireName), treeBar, level+1)
	}
}

func (s *show) writeTreeLine(line string) {
	if !s.c.IO.Decorated() {
		line = undecoratedTree.Replace(line)
	}
	s.c.IO.Write(line)
}

func treeRequires(node *phpjson.Array) []*phpjson.Array {
	list, _ := get(node, "requires").(*phpjson.Array)
	if list == nil {
		return nil
	}
	var out []*phpjson.Array
	for _, value := range list.Values() {
		if child, ok := value.(*phpjson.Array); ok {
			out = append(out, child)
		}
	}
	return out
}

func get(a *phpjson.Array, key string) any {
	value, _ := a.GetString(key)
	return value
}
