// Package patches applies the patches that cweagans/composer-patches 2.0.0 reads, without running the
// plugin: root extra.patches, the patches file and the patches dependencies define. It keeps
// patches.lock.json in the plugin's format and applies each patch with git, as the plugin's git patchers do.
package patches

import (
	"crypto/sha256"
	"encoding/hex"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Patch is one patch for one package, as the plugin's Patch class holds it.
type Patch struct {
	Package     string
	Description string
	URL         string
	// SHA256 is the patch file's checksum, "" until known.
	SHA256 string
	// Depth is the -p value for git apply, nil until guessed.
	Depth *int64
	// Extra is the definition's extra data, with the resolver's provenance added.
	Extra *phpjson.Array

	// localPath is the file to apply, set once the patch is fetched.
	localPath string
}

// json is Patch::jsonSerialize.
func (p *Patch) json() *phpjson.Array {
	a := phpjson.NewArray()
	a.SetString("package", p.Package)
	a.SetString("description", p.Description)
	a.SetString("url", p.URL)
	a.SetString("sha256", nil)
	if p.SHA256 != "" {
		a.SetString("sha256", p.SHA256)
	}
	a.SetString("depth", nil)
	if p.Depth != nil {
		a.SetString("depth", *p.Depth)
	}
	a.SetString("extra", p.Extra)
	return a
}

// patchFromJSON is Patch::fromJson: each property that is set and not null.
func patchFromJSON(a *phpjson.Array) *Patch {
	p := &Patch{Extra: phpjson.NewArray()}
	if v, _ := a.GetString("package"); v != nil {
		p.Package = phpjson.ToString(v)
	}
	if v, _ := a.GetString("description"); v != nil {
		p.Description = phpjson.ToString(v)
	}
	if v, _ := a.GetString("url"); v != nil {
		p.URL = phpjson.ToString(v)
	}
	if v, _ := a.GetString("sha256"); v != nil {
		p.SHA256 = phpjson.ToString(v)
	}
	if v, _ := a.GetString("depth"); v != nil {
		depth := phpjson.ToInt(v)
		p.Depth = &depth
	}
	if v, ok := phpjson.Path(a, "extra").(*phpjson.Array); ok {
		p.Extra = v.DeepClone()
	}
	return p
}

// Collection is PatchCollection: the patches of each package, packages in the order they were first added.
type Collection struct {
	names   []string
	patches map[string][]*Patch
}

func NewCollection() *Collection {
	return &Collection{patches: map[string][]*Patch{}}
}

// Add is addPatch: a patch whose URL, or known checksum, a patch of the same package already has is dropped.
func (c *Collection) Add(p *Patch) {
	existing, ok := c.patches[p.Package]
	for _, e := range existing {
		if p.URL == e.URL || (p.SHA256 != "" && p.SHA256 == e.SHA256) {
			return
		}
	}
	if !ok {
		c.names = append(c.names, p.Package)
	}
	c.patches[p.Package] = append(existing, p)
}

// For lists a package's patches in the order they apply.
func (c *Collection) For(name string) []*Patch { return c.patches[name] }

// Packages lists the patched packages.
func (c *Collection) Packages() []string { return c.names }

// json is PatchCollection::jsonSerialize: {"patches": {package: [patch, ...]}}, an empty list without patches.
func (c *Collection) json() *phpjson.Array {
	byName := phpjson.NewArray()
	for _, name := range c.names {
		list := phpjson.NewArray()
		for _, p := range c.patches[name] {
			list.Append(p.json())
		}
		byName.SetString(name, list)
	}
	out := phpjson.NewArray()
	out.SetString("patches", byName)
	return out
}

// collectionFromJSON is PatchCollection::fromJson on lock data.
func collectionFromJSON(data *phpjson.Array) *Collection {
	c := NewCollection()
	byName, _ := phpjson.Path(data, "patches").(*phpjson.Array)
	if byName == nil {
		return c
	}
	for _, list := range byName.Values() {
		patches, _ := list.(*phpjson.Array)
		if patches == nil {
			continue
		}
		for _, value := range patches.Values() {
			if def, ok := value.(*phpjson.Array); ok {
				c.Add(patchFromJSON(def))
			}
		}
	}
	return c
}

// Hash is Locker::getCollectionHash: the SHA-256 of the collection encoded as json_encode does with no flags.
func (c *Collection) Hash() string {
	return sha256Hex(phpjson.MustEncode(c.json(), 0))
}

// Digest identifies what a package's patches do: their files, depths and order. It is "" without patches.
func (c *Collection) Digest(name string) string {
	patches := c.patches[name]
	if len(patches) == 0 {
		return ""
	}
	list := phpjson.NewArray()
	for _, p := range patches {
		list.Append(p.json())
	}
	return sha256Hex(phpjson.MustEncode(list, 0))
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
