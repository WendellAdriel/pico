package jsonfile

import (
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Manipulator edits JSON text in place, as Composer's JsonManipulator does, so untouched parts keep their
// formatting. Each edit reports false when it cannot be made textually; callers then rewrite the file.
type Manipulator struct {
	contents string
	newline  string
	indent   string
}

// NewManipulator starts from contents, which must be a JSON object.
func NewManipulator(contents string) (*Manipulator, error) {
	contents = strings.Trim(contents, " \t\n\r\x00\x0B")
	if contents == "" {
		contents = "{}"
	}
	if !strings.HasPrefix(contents, "{") || !strings.HasSuffix(contents, "}") {
		return nil, errors.New("The json file must be an object ({})")
	}
	m := &Manipulator{newline: "\n"}
	if strings.Contains(contents, "\r\n") {
		m.newline = "\r\n"
	}
	if contents == "{}" {
		contents = "{" + m.newline + "}"
	}
	m.contents = contents
	m.indent = DetectIndenting(contents)
	return m, nil
}

// Contents returns the edited text with a final newline.
func (m *Manipulator) Contents() string {
	return m.contents + m.newline
}

func (m *Manipulator) decode() (*phpjson.Array, error) {
	data, err := ParseJSON(m.contents, "")
	if err != nil {
		return nil, err
	}
	decoded, _ := data.(*phpjson.Array)
	if decoded == nil {
		decoded = phpjson.NewArray()
	}
	return decoded, nil
}

func assoc(key string, value any) *phpjson.Array {
	a := phpjson.NewArray()
	a.SetString(key, value)
	return a
}

// AddLink sets a package link in the type section, as JsonManipulator::addLink does.
func (m *Manipulator) AddLink(typ, pkg, constraint string, sortPackages bool) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	if !decoded.Isset(typ) {
		return m.AddMainKey(typ, assoc(pkg, constraint))
	}
	c := m.contents
	var propertyStart, valueStart, valueEnd int
	key := xLiteral(typ)
	_, ok := findMember(c, 0, func(pos int) bool {
		value := keyValue(c, pos, key)
		if value < 0 {
			return false
		}
		end := scanJSON(c, value)
		if end < 0 {
			return false
		}
		propertyStart, valueStart, valueEnd = pos, value, end
		return true
	})
	if !ok {
		return false, nil
	}
	links := c[valueStart:valueEnd]
	pattern := keyPattern{text: strings.ReplaceAll(pkg, " ", ""), foldCase: true, escapedSlashes: true}
	if existing, found := findPackage(links, pattern); found {
		existingPattern := keyPattern{text: strings.ReplaceAll(existing, " ", ""), foldCase: true, escapedSlashes: true}
		links = replacePackage(links, existingPattern, EncodeValue(strings.ReplaceAll(existing, `\/`, "/")), `"`+constraint+`"`)
	} else if suffix, ok := objectTail(links); ok {
		links = links[:len(links)-len(suffix)] + "," + m.newline + m.indent + m.indent + EncodeValue(pkg) + ": " +
			EncodeValue(constraint) + suffix
	} else {
		links = "{" + m.newline + m.indent + m.indent + EncodeValue(pkg) + ": " + EncodeValue(constraint) + m.newline +
			m.indent + "}"
	}
	if sortPackages {
		if requirements, err := phpjson.DecodeString(links, true); err == nil {
			if list, ok := requirements.(*phpjson.Array); ok {
				links = m.format(sortedPackages(list), 0, false)
			}
		}
	}
	m.contents = c[:propertyStart] + c[propertyStart:valueStart] + links + c[valueEnd:]
	return true, nil
}

// packageAt matches "PKG"\s*:\s*(?&json) at i and returns where the name and the match end.
func packageAt(s string, i int, pkg keyPattern) (nameEnd, separatorEnd, end int) {
	if s[i] != '"' {
		return -1, -1, -1
	}
	nameEnd = pkg.match(s, i+1)
	if nameEnd < 0 || nameEnd >= len(s) || s[nameEnd] != '"' {
		return -1, -1, -1
	}
	separatorEnd = keyValue(s, nameEnd+1, keyPattern{})
	if separatorEnd < 0 {
		return -1, -1, -1
	}
	end = scanJSON(s, separatorEnd)
	return nameEnd, separatorEnd, end
}

// findPackage returns the first spelling of the package in links, searched anywhere as addLink's regex is.
func findPackage(links string, pkg keyPattern) (string, bool) {
	for i := range len(links) {
		if nameEnd, _, end := packageAt(links, i, pkg); end >= 0 {
			return links[i+1 : nameEnd], true
		}
	}
	return "", false
}

func replacePackage(links string, pkg keyPattern, name, constraint string) string {
	var b strings.Builder
	for i := 0; i < len(links); {
		nameEnd, separatorEnd, end := packageAt(links, i, pkg)
		if end < 0 {
			b.WriteByte(links[i])
			i++
			continue
		}
		b.WriteString(name + links[nameEnd+1:separatorEnd] + constraint)
		i = end
	}
	return b.String()
}

// objectTail returns the whitespace and closing brace that end a non-empty object, as
// #^\s*\{\s*\S+.*?(\s*\}\s*)$#s captures them.
func objectTail(text string) (string, bool) {
	open := skipSpace(text, 0)
	if open >= len(text) || text[open] != '{' {
		return "", false
	}
	first := skipSpace(text, open+1)
	trimmed := strings.TrimRightFunc(text, isSpaceRune)
	closing := len(trimmed) - 1
	if closing < 0 || trimmed[closing] != '}' || first >= closing {
		return "", false
	}
	tail := closing
	for tail > first+1 && isSpace(text[tail-1]) {
		tail--
	}
	return text[tail:], true
}

// RemoveLink removes a package link and the section when it becomes empty.
func (m *Manipulator) RemoveLink(typ, pkg string) (bool, error) {
	before := m.contents
	ok, err := m.RemoveSubNode(typ, pkg)
	if err != nil || !ok || before == m.contents {
		return ok, err
	}
	return m.RemoveMainKeyIfEmpty(typ)
}

var platformPackage = regexp.MustCompile(`(?i)^(?:php(?:-64bit|-ipv6|-zts|-debug)?|hhvm|(?:ext|lib)-[a-z0-9](?:[_.-]?[a-z0-9]+)*|composer(?:-(?:plugin|runtime)-api)?)$`)

// sortedPackages orders links as JsonManipulator::sortPackages does: platform packages first, then the
// rest, each in natural order.
func sortedPackages(links *phpjson.Array) *phpjson.Array {
	prefix := func(name string) string {
		if !platformPackage.MatchString(name) {
			return "5-" + name
		}
		for i, p := range []string{"php", "hhvm", "ext", "lib"} {
			if strings.HasPrefix(name, p) {
				return string(rune('0'+i)) + "-" + name
			}
		}
		if name != "" && !isDigit(name[0]) {
			return "4-" + name
		}
		return name
	}
	keys := slices.Clone(links.Keys())
	slices.SortStableFunc(keys, func(a, b phpjson.Key) int {
		return strnatcmp(prefix(a.String()), prefix(b.String()))
	})
	sorted := phpjson.NewArray()
	for _, k := range keys {
		v, _ := links.Get(k)
		sorted.Set(k, v)
	}
	return sorted
}

// strnatcmp is PHP's case-sensitive natural order comparison.
func strnatcmp(a, b string) int {
	if a == "" || b == "" {
		return cmpInt(len(a), len(b))
	}
	at := func(s string, i int) byte {
		if i < len(s) {
			return s[i]
		}
		return 0
	}
	ai, bi := 0, 0
	leading := true
	for {
		ca, cb := at(a, ai), at(b, bi)
		for leading && ca == '0' && ai+1 < len(a) && isDigit(a[ai+1]) {
			ai++
			ca = a[ai]
		}
		for leading && cb == '0' && bi+1 < len(b) && isDigit(b[bi+1]) {
			bi++
			cb = b[bi]
		}
		leading = false
		for isSpace(ca) {
			ai++
			ca = at(a, ai)
		}
		for isSpace(cb) {
			bi++
			cb = at(b, bi)
		}
		if isDigit(ca) && isDigit(cb) {
			var result int
			if ca == '0' || cb == '0' {
				result = compareLeft(a, &ai, b, &bi)
			} else {
				result = compareRight(a, &ai, b, &bi)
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
		if ca != cb {
			return cmpInt(int(ca), int(cb))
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

func digitAt(s string, i int) bool {
	return i < len(s) && isDigit(s[i])
}

func compareRight(a string, ai *int, b string, bi *int) int {
	bias := 0
	for ; ; *ai, *bi = *ai+1, *bi+1 {
		da, db := digitAt(a, *ai), digitAt(b, *bi)
		switch {
		case !da && !db:
			return bias
		case !da:
			return -1
		case !db:
			return 1
		case bias == 0:
			bias = cmpInt(int(a[*ai]), int(b[*bi]))
		}
	}
}

func compareLeft(a string, ai *int, b string, bi *int) int {
	for ; ; *ai, *bi = *ai+1, *bi+1 {
		da, db := digitAt(a, *ai), digitAt(b, *bi)
		switch {
		case !da && !db:
			return 0
		case !da:
			return -1
		case !db:
			return 1
		case a[*ai] != b[*bi]:
			return cmpInt(int(a[*ai]), int(b[*bi]))
		}
	}
}

func cmpInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// AddRepository adds a repository to the list, converting an object of repositories to a list first.
func (m *Manipulator) AddRepository(name string, config any, appendItem bool) (bool, error) {
	if name != "" {
		if ok, err := m.doRemoveRepository(name); err != nil || !ok {
			return false, err
		}
	}
	if ok, err := m.convertRepositoriesToList(); err != nil || !ok {
		return false, err
	}
	return m.AddListItem("repositories", repositoryItem(name, config, name), appendItem)
}

// repositoryItem names an array config, or wraps false as {name: false}. insertRepository wraps false
// under the key "name" instead, which falseKey selects.
func repositoryItem(name string, config any, falseKey string) any {
	if arr, ok := config.(*phpjson.Array); ok && !arr.Object && !isNumericString(name) && name != "" {
		named := phpjson.NewArray()
		named.SetString("name", name)
		return phpjson.Union(named, arr)
	}
	if config == false {
		return assoc(falseKey, false)
	}
	return config
}

func (m *Manipulator) convertRepositoriesToList() (bool, error) {
	decoded, _ := phpjson.Decode([]byte(m.contents), false)
	root, _ := decoded.(*phpjson.Array)
	if root == nil {
		return true, nil
	}
	value, _ := root.GetString("repositories")
	repositories, ok := value.(*phpjson.Array)
	if !ok || !repositories.Object {
		return true, nil
	}
	keys := repositories.Keys()
	for i := len(keys) - 1; i >= 0; i-- {
		if ok, err := m.RemoveSubNode("repositories", keys[i].String()); err != nil || !ok {
			return false, err
		}
	}
	if _, err := m.ChangeEmptyMainKeyFromAssocToList("repositories"); err != nil {
		return false, err
	}
	for _, key := range keys {
		repository, _ := repositories.Get(key)
		var item any
		object, isObject := repository.(*phpjson.Array)
		switch {
		case !isObject || !object.Object:
			wrapped := phpjson.NewArray()
			wrapped.Set(key, repository)
			item = wrapped
		case key.IsInt() || isNumericString(key.String()):
			item = repository
		default:
			named := phpjson.NewArray()
			named.SetString("name", key.String())
			item = phpjson.Union(named, object.ToArray())
		}
		if ok, err := m.AddListItem("repositories", item, true); err != nil || !ok {
			return false, err
		}
	}
	return true, nil
}

// SetRepositoryURL replaces the url of the named repository.
func (m *Manipulator) SetRepositoryURL(name, url string) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	repositories, _ := decoded.GetString("repositories")
	var index *phpjson.Key
	if list, ok := repositories.(*phpjson.Array); ok {
		for _, k := range list.Keys() {
			repository, _ := list.Get(k)
			if !k.IsInt() && k.String() == name {
				index = &k
				break
			}
			if repoName, ok := phpjson.Path(repository, "name").(string); ok && repoName == name {
				index = &k
				break
			}
		}
	}
	if index == nil {
		return false, nil
	}
	c := m.contents
	repoStart, repoEnd := -1, -1
	try := func(pos int, value func(int) bool) bool {
		v := keyValue(c, pos, keyPattern{text: `"repositories"`})
		return v >= 0 && value(v)
	}
	if index.IsInt() {
		findMember(c, 0, func(pos int) bool {
			return try(pos, func(v int) bool {
				if c[v] != '[' {
					return false
				}
				i := skipSpace(c, v+1)
				for range index.Int() {
					end := scanJSON(c, i)
					if end < 0 {
						return false
					}
					end = skipSpace(c, end)
					if end >= len(c) || c[end] != ',' {
						return false
					}
					i = skipSpace(c, end+1)
				}
				if end := scanObject(c, i); end >= 0 {
					repoStart, repoEnd = i, end
					return true
				}
				return false
			})
		})
	}
	if repoStart < 0 {
		literal := xLiteral(keyValueOf(*index))
		findMember(c, 0, func(pos int) bool {
			return try(pos, func(v int) bool {
				_, ok := findMember(c, v, func(inner int) bool {
					start := keyValue(c, inner, literal)
					if start < 0 {
						return false
					}
					if end := scanObject(c, start); end >= 0 {
						repoStart, repoEnd = start, end
						return true
					}
					return false
				})
				return ok
			})
		})
	}
	if repoStart < 0 {
		return false, nil
	}
	repository := c[repoStart:repoEnd]
	urlStart, urlEnd := -1, -1
	findMember(repository, 0, func(pos int) bool {
		start := keyValue(repository, pos, keyPattern{text: `"url"`})
		if start < 0 {
			return false
		}
		end := scanString(repository, start)
		if end < 0 {
			return false
		}
		urlStart, urlEnd = start, end
		return true
	})
	if urlStart >= 0 {
		repository = repository[:urlStart] + EncodeValue(url) + repository[urlEnd:]
	}
	m.contents = c[:repoStart] + repository + c[repoEnd:]
	return true, nil
}

// keyValueOf is the PHP value of an array key: an integer or a string.
func keyValueOf(k phpjson.Key) any {
	if k.IsInt() {
		return k.Int()
	}
	return k.String()
}

// InsertRepository inserts a repository relative to the reference repository.
func (m *Manipulator) InsertRepository(name string, config any, referenceName string, offset int) (bool, error) {
	if name != "" {
		if ok, err := m.doRemoveRepository(name); err != nil || !ok {
			return false, err
		}
	}
	if ok, err := m.convertRepositoriesToList(); err != nil || !ok {
		return false, err
	}
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	index := -1
	value, _ := decoded.GetString("repositories")
	if list, ok := value.(*phpjson.Array); ok {
		for _, k := range list.Keys() {
			repository, _ := list.Get(k)
			if repoName, ok := phpjson.Path(repository, "name").(string); ok && repoName == referenceName {
				index = int(k.Int())
				break
			}
			if arr, ok := repository.(*phpjson.Array); ok && arr.Len() == 1 {
				only, has := arr.GetString(referenceName)
				if has && only == false && arr.Keys()[0] == phpjson.StrKey(referenceName) {
					index = int(k.Int())
					break
				}
			}
		}
	}
	if index < 0 {
		return false, nil
	}
	return m.InsertListItem("repositories", repositoryItem(name, config, "name"), index+offset)
}

// RemoveRepository removes the named repository and the section when it becomes empty.
func (m *Manipulator) RemoveRepository(name string) (bool, error) {
	before := m.contents
	ok, err := m.doRemoveRepository(name)
	if err != nil || !ok || before == m.contents {
		return ok, err
	}
	return m.RemoveMainKeyIfEmpty("repositories")
}

func (m *Manipulator) doRemoveRepository(name string) (bool, error) {
	decoded, _ := phpjson.Decode([]byte(m.contents), false)
	root, _ := decoded.(*phpjson.Array)
	var value any
	if root != nil {
		value, _ = root.GetString("repositories")
	}
	repositories, isArray := value.(*phpjson.Array)
	isAssoc := isArray && repositories.Object
	entries := castToArray(value)
	for _, k := range entries.Keys() {
		repository, _ := entries.Get(k)
		if !k.IsInt() && k.String() == name && isAssoc {
			return m.RemoveSubNode("repositories", k.String())
		}
		if object, ok := repository.(*phpjson.Array); ok && object.Object {
			if repoName, _ := object.GetString("name"); repoName == name {
				if isAssoc {
					return m.RemoveSubNode("repositories", k.String())
				}
				return m.RemoveListItem("repositories", int(k.Int()))
			}
		}
		if isAssoc {
			continue
		}
		asArray := castToArray(repository)
		if only, _ := asArray.GetString(name); only == false && asArray.Len() == 1 {
			return m.RemoveListItem("repositories", int(k.Int()))
		}
	}
	return true, nil
}

// castToArray is PHP's (array) cast: objects and arrays keep their entries, null is empty and scalars
// become a one-item list.
func castToArray(v any) *phpjson.Array {
	switch x := v.(type) {
	case nil:
		return phpjson.NewArray()
	case *phpjson.Array:
		return x.ToArray()
	}
	return phpjson.List(v)
}

// AddConfigSetting sets a config key, merging into a policy list block for policy.<list>.<field> keys.
func (m *Manipulator) AddConfigSetting(name string, value any) (bool, error) {
	if listName, fieldName, ok := policyField(name); ok {
		if strings.Contains(fieldName, ".") {
			return false, nil
		}
		block, err := m.policyListBlock(listName)
		if err != nil {
			return false, err
		}
		block.SetString(fieldName, value)
		return m.AddSubNode("config", "policy."+listName, block, true)
	}
	return m.AddSubNode("config", name, value, true)
}

// RemoveConfigSetting removes a config key, as removeConfigSetting does for policy fields too.
func (m *Manipulator) RemoveConfigSetting(name string) (bool, error) {
	if listName, fieldName, ok := policyField(name); ok {
		if strings.Contains(fieldName, ".") {
			return false, nil
		}
		block, err := m.policyListBlock(listName)
		if err != nil {
			return false, err
		}
		if !block.Has(fieldName) {
			return true, nil
		}
		block.DeleteString(fieldName)
		if block.Len() == 0 {
			return m.RemoveConfigSetting("policy." + listName)
		}
		return m.AddSubNode("config", "policy."+listName, block, true)
	}
	return m.RemoveSubNode("config", name)
}

func policyField(name string) (listName, fieldName string, ok bool) {
	if !strings.HasPrefix(name, "policy.") || strings.Count(name, ".") < 2 {
		return "", "", false
	}
	listName, fieldName, _ = strings.Cut(name[len("policy."):], ".")
	return listName, fieldName, true
}

func (m *Manipulator) policyListBlock(listName string) (*phpjson.Array, error) {
	decoded, err := m.decode()
	if err != nil {
		return nil, err
	}
	block, ok := phpjson.Path(decoded, "config", "policy", listName).(*phpjson.Array)
	if !ok {
		return phpjson.NewArray(), nil
	}
	return block.DeepClone(), nil
}

// AddProperty sets a root property, or an entry of suggest, extra or scripts.
func (m *Manipulator) AddProperty(name string, value any) (bool, error) {
	for _, node := range []string{"suggest", "extra", "scripts"} {
		if rest, ok := strings.CutPrefix(name, node+"."); ok {
			return m.AddSubNode(node, rest, value, true)
		}
	}
	return m.AddMainKey(name, value)
}

// RemoveProperty removes a root property, or an entry of suggest, extra, scripts, autoload or
// autoload-dev.
func (m *Manipulator) RemoveProperty(name string) (bool, error) {
	for _, node := range []string{"suggest", "extra", "scripts", "autoload", "autoload-dev"} {
		if rest, ok := strings.CutPrefix(name, node+"."); ok {
			return m.RemoveSubNode(node, rest)
		}
	}
	return m.RemoveMainKey(name)
}

func splitSubName(mainNode, name string) (string, *string) {
	if mainNode != "config" && mainNode != "extra" && mainNode != "scripts" {
		return name, nil
	}
	first, rest, found := strings.Cut(name, ".")
	if !found {
		return name, nil
	}
	return first, &rest
}

// AddSubNode sets name inside the mainNode object, adding the object when it is missing.
func (m *Manipulator) AddSubNode(mainNode, name string, value any, appendItem bool) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	name, subName := splitSubName(mainNode, name)
	if !decoded.Isset(mainNode) {
		if subName != nil {
			value = assoc(*subName, value)
		}
		_, err := m.AddMainKey(mainNode, assoc(name, value))
		return err == nil, err
	}
	node, ok := findMainNode(m.contents, xLiteral(mainNode), scanObject)
	if !ok {
		return false, nil
	}
	children := m.contents[node.contentStart:node.contentEnd]
	if section, ok := decoded.GetString(mainNode); ok && isArray(section) && section.(*phpjson.Array).Has(name) {
		child, ok := matchChild(name, children)
		if !ok {
			return false, nil
		}
		if subName != nil {
			value = withSubValue(children[child.contentStart:child.contentEnd], *subName, value)
		}
		children = children[:child.contentStart] + m.format(value, 1, false) + children[child.contentEnd:child.end] +
			children[child.end:]
	} else {
		leading, _, trailing, hasContent := braces(children)
		if subName != nil {
			value = assoc(*subName, value)
		}
		entry := EncodeValue(name) + ": " + m.format(value, 1, false)
		switch {
		case hasContent && appendItem:
			children = children[:len(children)-len(trailing)-1] + "," + m.newline + m.indent + m.indent + entry + trailing + "}"
		case hasContent:
			children = "{" + leading + entry + "," + m.newline + m.indent + m.indent + children[1+len(leading):]
		default:
			children = "{" + m.newline + m.indent + m.indent + entry + trailing + "}"
		}
	}
	m.contents = m.contents[:node.contentStart] + children + m.contents[node.contentEnd:]
	return true, nil
}

func isArray(v any) bool {
	_, ok := v.(*phpjson.Array)
	return ok
}

// withSubValue sets sub in the JSON value text, as addSubNode does for dotted config, extra and scripts
// names.
func withSubValue(text, sub string, value any) any {
	current, _ := phpjson.DecodeString(text, false)
	arr, ok := current.(*phpjson.Array)
	if !ok {
		arr = phpjson.NewArray()
	}
	arr.SetString(sub, value)
	return arr
}

// RemoveSubNode removes name from the mainNode object.
func (m *Manipulator) RemoveSubNode(mainNode, name string) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	section, _ := decoded.GetString(mainNode)
	if !phpjson.Truthy(section) {
		return true, nil
	}
	node, ok := findMainNode(m.contents, xLiteral(mainNode), scanObject)
	if !ok {
		return false, nil
	}
	children := m.contents[node.contentStart:node.contentEnd]
	// Children that do not decode count as empty, as json_decode's null does.
	if parsed, _ := phpjson.DecodeString(children, true); !phpjson.Truthy(parsed) {
		return false, nil
	}
	name, subName := splitSubName(mainNode, name)
	sectionArray, ok := section.(*phpjson.Array)
	if !ok || !sectionArray.Has(name) {
		return true, nil
	}
	if subName != nil {
		child, _ := sectionArray.GetString(name)
		childArray, ok := child.(*phpjson.Array)
		if !ok || !childArray.Has(*subName) {
			return true, nil
		}
	}
	child, ok := matchChild(name, children)
	if !ok {
		return false, nil
	}
	prefix := children[:child.prefixEnd]
	rest := children[child.contentEnd:]
	var clean string
	if trimmed := strings.TrimRightFunc(prefix, isSpaceRune); strings.HasSuffix(trimmed, ",") {
		clean = trimmed[:len(trimmed)-1] + rest
	} else {
		rest = strings.TrimLeftFunc(rest, isSpaceRune)
		rest = strings.TrimPrefix(rest, ",")
		clean = prefix + strings.TrimLeftFunc(rest, isSpaceRune)
	}
	if _, _, _, hasContent := braces(clean); !hasContent {
		m.contents = m.contents[:node.contentStart] + "{" + m.newline + m.indent + "}" + m.contents[node.contentEnd:]
		if subName != nil {
			current, _ := phpjson.DecodeString(children, false)
			value, _ := current.(*phpjson.Array).GetString(name)
			return m.AddSubNode(mainNode, name, removeKey(value, *subName), true)
		}
		return true, nil
	}
	if subName != nil {
		current, _ := phpjson.DecodeString(children, false)
		object := current.(*phpjson.Array)
		value, _ := object.GetString(name)
		object.SetString(name, removeKey(value, *subName))
		clean = m.format(object, 0, false)
	}
	m.contents = m.contents[:node.contentStart] + clean + m.contents[node.contentEnd:]
	return true, nil
}

// removeKey unsets key, renumbering arrays as array_values does.
func removeKey(node any, key string) any {
	arr, ok := node.(*phpjson.Array)
	if !ok {
		return node
	}
	arr.DeleteString(key)
	if arr.Object {
		return arr
	}
	return arr.ArrayValues()
}

// childMatch is the match of matchChild's regex inside an object's text.
type childMatch struct {
	prefixEnd, contentStart, contentEnd, end int
}

// matchChild finds the member name in the object text, skipping other members as the possessive loop
// does, so a name only matches before a member that cannot be skipped.
func matchChild(name, children string) (childMatch, bool) {
	key := keyPattern{text: EncodeValue(name), escapedSlashes: true}
	isKey := func(i int) bool {
		end := key.match(children, i)
		if end < 0 {
			return false
		}
		end = skipSpace(children, end)
		return end < len(children) && children[end] == ':'
	}
	i := skipSpace(children, 1)
	for !isKey(i) {
		end := scanString(children, i)
		if end < 0 {
			break
		}
		end = skipSpace(children, end)
		if end >= len(children) || children[end] != ':' {
			break
		}
		if end = scanJSON(children, end+1); end < 0 {
			break
		}
		end = skipSpace(children, end)
		if end >= len(children) || children[end] != ',' {
			break
		}
		i = skipSpace(children, end+1)
	}
	contentStart := keyValue(children, i, key)
	if contentStart < 0 {
		return childMatch{}, false
	}
	contentEnd := scanJSON(children, contentStart)
	if contentEnd < 0 {
		return childMatch{}, false
	}
	end := contentEnd
	if end < len(children) && children[end] == ',' {
		end++
	}
	return childMatch{prefixEnd: i, contentStart: contentStart, contentEnd: contentEnd, end: end}, true
}

// AddListItem adds value to the mainNode list, at the end or the start.
func (m *Manipulator) AddListItem(mainNode string, value any, appendItem bool) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	if !decoded.Isset(mainNode) {
		if ok, err := m.AddMainKey(mainNode, phpjson.NewArray()); err != nil || !ok {
			return false, err
		}
	}
	node, ok := findMainNode(m.contents, xLiteral(mainNode), scanArray)
	if !ok {
		return false, nil
	}
	children := m.contents[node.contentStart:node.contentEnd]
	leading, _, trailing, hasContent := braces(children)
	itemLeading := m.newline + m.indent + m.indent
	itemTrailing := trailing
	depth := 1
	if !strings.Contains(trailing, m.newline) {
		itemLeading, itemTrailing, depth = leading, leading, 0
	}
	item := m.format(value, depth, false)
	switch {
	case hasContent && appendItem:
		children = children[:len(children)-len(trailing)-1] + "," + itemLeading + item + itemTrailing + "]"
	case hasContent:
		children = "[" + leading + item + "," + itemLeading + children[1+len(leading):]
	default:
		children = "[" + itemLeading + item + itemTrailing + "]"
	}
	m.contents = m.contents[:node.contentStart] + children + m.contents[node.contentEnd:]
	return true, nil
}

// InsertListItem inserts value at index in the mainNode list.
func (m *Manipulator) InsertListItem(mainNode string, value any, index int) (bool, error) {
	if index < 0 {
		return false, errors.New("Index can only be positive integer")
	}
	if index == 0 {
		return m.AddListItem(mainNode, value, false)
	}
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	section, _ := decoded.GetString(mainNode)
	if !decoded.Isset(mainNode) {
		if ok, err := m.AddMainKey(mainNode, phpjson.NewArray()); err != nil || !ok {
			return false, err
		}
	}
	list, ok := section.(*phpjson.Array)
	if !ok {
		return false, errors.New("count(): Argument #1 ($value) must be of type Countable|array, " + typeName(section) + " given")
	}
	if list.Len() == index {
		return m.AddListItem(mainNode, value, true)
	}
	node, ok := findMainNode(m.contents, xLiteral(mainNode), scanArray)
	if !ok {
		return false, nil
	}
	children := m.contents[node.contentStart:node.contentEnd]
	i := skipSpace(children, 1)
	skipped := true
	for range index {
		end := scanJSON(children, i)
		if end >= 0 {
			end = skipSpace(children, end)
		}
		if end < 0 || end >= len(children) || children[end] != ',' {
			skipped = false
			break
		}
		i = end + 1
	}
	if skipped {
		spaceEnd := skipSpace(children, i)
		space := children[i:spaceEnd]
		children = children[:i] + space + m.format(value, 1, false) + "," + space + children[spaceEnd:]
	}
	m.contents = m.contents[:node.contentStart] + children + m.contents[node.contentEnd:]
	return true, nil
}

func typeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "bool"
	case int64:
		return "int"
	case float64:
		return "float"
	case string:
		return "string"
	}
	return "array"
}

// RemoveListItem removes the item at index from the mainNode list.
func (m *Manipulator) RemoveListItem(mainNode string, index int) (bool, error) {
	if index < 0 {
		return true, nil
	}
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	section, _ := decoded.GetString(mainNode)
	if arr, ok := section.(*phpjson.Array); ok && arr.Len() == 0 {
		return true, nil
	}
	node, ok := findMainNode(m.contents, xLiteral(mainNode), scanArray)
	if !ok {
		return false, nil
	}
	list, ok := section.(*phpjson.Array)
	if !ok {
		return true, nil
	}
	if _, ok := list.Get(phpjson.IntKey(int64(index))); !ok {
		return true, nil
	}
	children := m.contents[node.contentStart:node.contentEnd]
	var ends []int
	for i := 1; ; {
		end := scanJSON(children, i)
		if end < 0 {
			break
		}
		ends = append(ends, end)
		i = skipSpace(children, end)
		if i >= len(children) || children[i] != ',' {
			break
		}
		i++
	}
	if index >= len(ends) {
		return false, nil
	}
	var clean string
	if index == 0 {
		open := skipSpace(children, 1)
		rest := skipSpace(children, ends[0])
		if rest < len(children) && children[rest] == ',' {
			rest = skipSpace(children, rest+1)
		}
		clean = children[:open] + children[rest:]
	} else {
		clean = children[:skipSpace(children, ends[index-1])] + children[ends[index]:]
	}
	m.contents = m.contents[:node.contentStart] + clean + m.contents[node.contentEnd:]
	return true, nil
}

// AddMainKey sets a root key, replacing its value or appending it.
func (m *Manipulator) AddMainKey(key string, content any) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	text := m.format(content, 0, false)
	c := m.contents
	if decoded.Has(key) {
		literal := xLiteral(key)
		var start, end int
		if _, ok := findMember(c, 0, func(pos int) bool {
			value := keyValue(c, pos, literal)
			if value < 0 {
				return false
			}
			end = scanJSON(c, value)
			start = pos
			return end >= 0
		}); ok {
			m.contents = c[:start] + EncodeValue(key) + ": " + text + c[end:]
			return true, nil
		}
	}
	closing := len(c) - 1
	if closing < 0 || c[closing] != '}' {
		return true, nil
	}
	space := closing
	for space > 0 && isSpace(c[space-1]) {
		space--
	}
	entry := EncodeValue(key) + ": " + text + m.newline + "}"
	if space > 0 && c[space-1] != '{' {
		m.contents = c[:space] + "," + m.newline + m.indent + entry
	} else {
		m.contents = c[:closing] + m.indent + entry
	}
	return true, nil
}

// RemoveMainKey removes a root key.
func (m *Manipulator) RemoveMainKey(key string) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	if !decoded.Has(key) {
		return true, nil
	}
	c := m.contents
	literal := xLiteral(key)
	var start, removalEnd int
	if _, ok := findMember(c, 0, func(pos int) bool {
		value := keyValue(c, pos, literal)
		if value < 0 {
			return false
		}
		removalEnd = scanJSON(c, value)
		start = pos
		return removalEnd >= 0
	}); !ok {
		return false, nil
	}
	endStart := skipSpace(c, removalEnd)
	if endStart < len(c) && c[endStart] == ',' {
		endStart++
	}
	endStart = skipSpace(c, endStart)
	head, tail := c[:start], c[endStart:]
	if trimmed := strings.TrimRightFunc(head, isSpaceRune); strings.HasSuffix(trimmed, ",") && tail == "}" {
		head = strings.TrimRight(trimmed[:len(trimmed)-1]+head[len(trimmed):], m.indent)
	}
	m.contents = head + tail
	if inner := strings.TrimFunc(m.contents[1:], isSpaceRune); strings.HasPrefix(m.contents, "{") && inner == "}" {
		m.contents = "{\n}"
	}
	return true, nil
}

// ChangeEmptyMainKeyFromAssocToList turns an empty object value of key into an empty list.
func (m *Manipulator) ChangeEmptyMainKeyFromAssocToList(key string) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	if !decoded.Has(key) {
		return true, nil
	}
	c := m.contents
	literal := xLiteral(key)
	var open, closing int
	if _, ok := findMember(c, 0, func(pos int) bool {
		value := keyValue(c, pos, literal)
		if value < 0 || c[value] != '{' {
			return false
		}
		open = value
		closing = skipSpace(c, value+1)
		return closing < len(c) && c[closing] == '}'
	}); !ok {
		return false, nil
	}
	m.contents = c[:open] + "[" + c[open+1:closing] + "]" + c[closing+1:]
	return true, nil
}

// RemoveMainKeyIfEmpty removes key when its value is an empty object or list.
func (m *Manipulator) RemoveMainKeyIfEmpty(key string) (bool, error) {
	decoded, err := m.decode()
	if err != nil {
		return false, err
	}
	if !decoded.Has(key) {
		return true, nil
	}
	if value, _ := decoded.GetString(key); isArray(value) && value.(*phpjson.Array).Len() == 0 {
		return m.RemoveMainKey(key)
	}
	return true, nil
}

// format renders a value as JsonManipulator::format does: lists on one line, objects one member per line.
func (m *Manipulator) format(data any, depth int, wasObject bool) string {
	arr, ok := data.(*phpjson.Array)
	if !ok {
		return EncodeValue(data)
	}
	wasObject = wasObject || arr.Object
	if arr.Len() == 0 {
		if wasObject {
			return "{" + m.newline + strings.Repeat(m.indent, depth+1) + "}"
		}
		return "[]"
	}
	if !wasObject && arr.IsList() {
		items := make([]string, 0, arr.Len())
		for _, v := range arr.Values() {
			items = append(items, m.format(v, depth+1, false))
		}
		return "[" + strings.Join(items, ", ") + "]"
	}
	elems := make([]string, 0, arr.Len())
	for _, k := range arr.Keys() {
		v, _ := arr.Get(k)
		elems = append(elems, strings.Repeat(m.indent, depth+2)+EncodeValue(k.String())+": "+m.format(v, depth+1, false))
	}
	return "{" + m.newline + strings.Join(elems, ","+m.newline) + m.newline + strings.Repeat(m.indent, depth+1) + "}"
}

// isNumericString is PHP's is_numeric for a string.
func isNumericString(s string) bool {
	trimmed := strings.Trim(s, " \t\n\r\v\f")
	if trimmed == "" {
		return false
	}
	i := 0
	if trimmed[0] == '+' || trimmed[0] == '-' {
		i++
	}
	digits := 0
	for i < len(trimmed) && isDigit(trimmed[i]) {
		i++
		digits++
	}
	if i < len(trimmed) && trimmed[i] == '.' {
		i++
		for i < len(trimmed) && isDigit(trimmed[i]) {
			i++
			digits++
		}
	}
	if digits == 0 {
		return false
	}
	if i < len(trimmed) && (trimmed[i] == 'e' || trimmed[i] == 'E') {
		j := i + 1
		if j < len(trimmed) && (trimmed[j] == '+' || trimmed[j] == '-') {
			j++
		}
		if j < len(trimmed) && isDigit(trimmed[j]) {
			i = skipDigits(trimmed, j)
		}
	}
	return i == len(trimmed)
}
