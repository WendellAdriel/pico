package lock

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/yamlfile"
)

// PicoLock is the compact lock, holding only what an install needs before any files are fetched.
// Autoload, bin, type and extra come from each package's own composer.json in the store.
type PicoLock struct {
	Format      int
	ContentHash string // composer.json's content hash, computed as Composer computes it
	// ComposerLock is the digest of the composer.lock written or imported together with this lock. A
	// different composer.lock on disk was changed after this lock, by Composer or by hand.
	ComposerLock string
	// ComposerJSON is the digest of the composer.json Pico generated from pico.yaml, empty without pico.yaml.
	ComposerJSON string
	Packages     []Locked // production first, then dev, each sorted by name
}

// Locked is one package of the lock.
type Locked struct {
	Name, Version string
	Dev           bool
	Dist, Source  Origin
	Integrity     string // tree hash of the package files; empty until Pico has stored them
	Require       phpjson.Value
	// Extras holds the other install-relevant fields under their composer.lock names: conflict, provide,
	// replace, transport-options, and dist-shasum when a repository provides one.
	Extras phpjson.Value
}

// extraKeys are the composer.lock package fields that change what gets installed or how, beyond the fixed positions.
var extraKeys = []string{"conflict", "provide", "replace", "transport-options"}

// Import converts composer.lock to a compact lock without resolving anything: every package keeps its exact
// version, references and production or dev section. composer.lock itself is only read.
func Import(composerLock []byte) (PicoLock, error) {
	lock, err := phpjson.Parse(composerLock)
	if err != nil {
		return PicoLock{}, err
	}
	pl := PicoLock{Format: 2, ContentHash: text(lock, "content-hash"), ComposerLock: TextDigest(composerLock)}
	for _, section := range []string{"packages", "packages-dev"} {
		list, _ := lock.Get(section)
		for _, item := range list.Values {
			p := Locked{Name: text(item, "name"), Version: text(item, "version"), Dev: section == "packages-dev"}
			p.Dist, p.Source = origin(item, "dist"), origin(item, "source")
			require, _ := item.Get("require")
			p.Require = objectOrEmpty(require)
			p.Extras = phpjson.Value{Kind: '{'}
			for _, key := range append([]string{"require"}, extraKeys...) {
				if v, _ := item.Get(key); key != "transport-options" && !stringMap(v) {
					return PicoLock{}, fmt.Errorf("%s: %s must map package names to constraints", p.Name, key)
				}
			}
			for _, key := range extraKeys {
				if v, ok := item.Get(key); ok {
					p.Extras.Keys, p.Extras.Values = append(p.Extras.Keys, key), append(p.Extras.Values, v)
				}
			}
			if p.Dist.Shasum != "" {
				p.Extras.Keys = append(p.Extras.Keys, "dist-shasum")
				p.Extras.Values = append(p.Extras.Values, phpjson.Value{Kind: '"', Text: p.Dist.Shasum})
			}
			pl.Packages = append(pl.Packages, p)
		}
	}
	pl.sort()
	return pl, nil
}

func (pl *PicoLock) sort() {
	slices.SortStableFunc(pl.Packages, func(a, b Locked) int {
		if a.Dev != b.Dev {
			if a.Dev {
				return 1
			}
			return -1
		}
		return strings.Compare(a.Name, b.Name)
	})
}

// flowWidth is the longest line a dependency map stays on; a longer map gets one entry per line.
const flowWidth = 100

// Encode writes the lock as YAML: one block per package with named fields, every value a string.
func (pl PicoLock) Encode() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "# pico.lock: written by Pico. Do not edit.\nformat: %d\nhash: ", pl.Format)
	yamlfile.WriteScalar(&b, pl.ContentHash, false)
	b.WriteByte('\n')
	writeField(&b, "", "composer-lock", pl.ComposerLock)
	writeField(&b, "", "composer-json", pl.ComposerJSON)
	for _, dev := range []bool{false, true} {
		first := true
		for _, p := range pl.Packages {
			if p.Dev != dev {
				continue
			}
			if first {
				b.WriteString("\n" + sectionName(dev) + ":\n")
				first = false
			}
			p.encode(&b)
		}
	}
	return []byte(b.String())
}

func sectionName(dev bool) string {
	if dev {
		return "dev"
	}
	return "packages"
}

func (p Locked) encode(b *strings.Builder) {
	const indent = "    "
	b.WriteString("  ")
	yamlfile.WriteScalar(b, p.Name, false)
	b.WriteString(":\n")
	writeField(b, indent, "version", p.Version)
	if p.Dist.Type != "" && p.Source.Type != "" && p.Dist.Reference != p.Source.Reference {
		writeField(b, indent, "dist-ref", p.Dist.Reference)
		writeField(b, indent, "source-ref", p.Source.Reference)
	} else {
		ref := p.Dist.Reference
		if p.Dist.Type == "" {
			ref = p.Source.Reference
		}
		writeField(b, indent, "ref", ref)
	}
	writeField(b, indent, "dist", originValue(p.Dist, "zip"))
	writeField(b, indent, "source", originValue(p.Source, "git"))
	writeField(b, indent, "integrity", p.Integrity)
	if len(p.Require.Keys) > 0 {
		writeLinks(b, "require", p.Require)
	}
	for _, key := range extraKeys {
		v, ok := p.Extras.Get(key)
		switch {
		case !ok:
		case key == "transport-options":
			b.WriteString(indent + key + ": ")
			phpjson.WriteCompact(b, v)
			b.WriteByte('\n')
		default:
			writeLinks(b, key, v)
		}
	}
	writeField(b, indent, "shasum", p.Dist.Shasum)
}

// writeField writes key: value, leaving out an empty value.
func writeField(b *strings.Builder, indent, key, value string) {
	if value == "" {
		return
	}
	b.WriteString(indent + key + ": ")
	yamlfile.WriteScalar(b, value, false)
	b.WriteByte('\n')
}

// writeLinks writes a map of package names to constraints on one line when it fits, one entry per line otherwise.
func writeLinks(b *strings.Builder, key string, links phpjson.Value) {
	var flow strings.Builder
	flow.WriteString("    " + key + ": {")
	for i, name := range links.Keys {
		if i > 0 {
			flow.WriteString(", ")
		}
		yamlfile.WriteScalar(&flow, name, true)
		flow.WriteString(": ")
		yamlfile.WriteScalar(&flow, links.Values[i].Text, true)
	}
	flow.WriteString("}\n")
	if flow.Len() <= flowWidth+1 || len(links.Keys) == 0 {
		b.WriteString(flow.String())
		return
	}
	b.WriteString("    " + key + ":\n")
	for i, name := range links.Keys {
		b.WriteString("      ")
		yamlfile.WriteScalar(b, name, false)
		b.WriteString(": ")
		yamlfile.WriteScalar(b, links.Values[i].Text, false)
		b.WriteByte('\n')
	}
}

// originValue writes the URL alone for the usual type, and "type url" otherwise or when the URL holds a space.
func originValue(o Origin, usual string) string {
	if o.Type == "" {
		return ""
	}
	if o.Type == usual && o.URL != "" && !strings.Contains(o.URL, " ") {
		return o.URL
	}
	return o.Type + " " + o.URL
}

func parseOriginValue(s, usual string) Origin {
	kind, url, ok := strings.Cut(s, " ")
	if !ok {
		return Origin{Type: usual, URL: s}
	}
	return Origin{Type: kind, URL: url}
}

// ComposerJSONDigest reads the composer-json digest from a pico.lock's header, without reading its packages.
func ComposerJSONDigest(data []byte) string {
	for line := range strings.Lines(string(data)) {
		line = strings.TrimRight(line, "\r\n")
		if line == "packages:" || line == "dev:" {
			break
		}
		if value, ok := strings.CutPrefix(line, "composer-json: "); ok {
			digest, _ := scalar(value, false)
			return digest
		}
	}
	return ""
}

// SetComposerJSONDigest records digest as the composer.json Pico generated in a pico.lock's header,
// replacing the one it holds or adding the field after the header's other fields.
func SetComposerJSONDigest(data []byte, digest string) []byte {
	var field strings.Builder
	writeField(&field, "", "composer-json", digest)
	var out strings.Builder
	done := false
	for line := range strings.Lines(string(data)) {
		trimmed := strings.TrimRight(line, "\r\n")
		switch {
		case done:
		case strings.HasPrefix(trimmed, "composer-json: "):
			out.WriteString(field.String())
			done = true
			continue
		case trimmed == "packages:" || trimmed == "dev:":
			out.WriteString(field.String())
			done = true
		}
		out.WriteString(line)
	}
	if !done {
		out.WriteString(field.String())
	}
	return []byte(out.String())
}

// scalarFields and mapFields are the fields a package can have in pico.lock. The map fields after require
// are extraKeys, in the same order.
var (
	scalarFields = [...]string{"version", "ref", "dist-ref", "source-ref", "dist", "source", "integrity", "shasum"}
	mapFields    = [...]string{"require", "conflict", "provide", "replace", "transport-options"}
)

const (
	fieldVersion = iota
	fieldRef
	fieldDistRef
	fieldSourceRef
	fieldDist
	fieldSource
	fieldIntegrity
	fieldShasum
)

const transportOptions = len(mapFields) - 1

// ParsePicoLock reads a lock written by Encode. It is strict: an unknown or repeated key, an anchor, alias,
// tag or comment after a value, and a plain value YAML would read as another type are errors.
func ParsePicoLock(data []byte) (PicoLock, error) {
	if bytes.HasPrefix(bytes.TrimSpace(data), []byte("{")) {
		return PicoLock{}, errors.New("pico.lock is in the JSON format of an earlier Pico build. Delete it and run pico install to write it again")
	}
	r := lockReader{header: map[string]string{}, names: map[string]bool{}, block: -1}
	r.lock.Packages = make([]Locked, 0, bytes.Count(data, []byte("\n  "))-bytes.Count(data, []byte("\n    ")))
	rest := string(data)
	for n := 1; rest != ""; n++ {
		var line string
		line, rest, _ = strings.Cut(rest, "\n")
		if err := r.line(line); err != nil {
			return PicoLock{}, fmt.Errorf("pico.lock: line %d: %w", n, err)
		}
	}
	if err := r.finishPackage(); err != nil {
		return PicoLock{}, fmt.Errorf("pico.lock: %w", err)
	}
	if r.header["format"] != "2" {
		return PicoLock{}, fmt.Errorf("pico.lock: format %q is not supported", r.header["format"])
	}
	if _, ok := r.header["hash"]; !ok {
		return PicoLock{}, errors.New("pico.lock: the hash is missing")
	}
	r.lock.Format, r.lock.ContentHash = 2, r.header["hash"]
	r.lock.ComposerLock, r.lock.ComposerJSON = r.header["composer-lock"], r.header["composer-json"]
	return r.lock, nil
}

type lockReader struct {
	lock    PicoLock
	header  map[string]string
	section string
	names   map[string]bool
	open    bool // a package is being read into current
	current Locked
	fields  [len(scalarFields)]string
	read    [len(scalarFields)]bool
	maps    [len(mapFields)]phpjson.Value // Kind is 0 until read
	block   int                           // the map field whose entries follow one per line, or -1
}

func (r *lockReader) line(line string) error {
	indent := 0
	for indent < len(line) && line[indent] == ' ' {
		indent++
	}
	body := line[indent:]
	if body == "" || body[0] == '#' {
		return nil
	}
	if body[0] == '\t' {
		return errors.New("tabs cannot indent YAML")
	}
	key, value, err := splitEntry(body)
	if err != nil {
		return err
	}
	switch indent {
	case 0:
		return r.headerLine(key, value)
	case 2:
		return r.packageLine(key, value)
	case 4:
		return r.fieldLine(key, value)
	case 6:
		return r.blockLine(key, value)
	}
	return errors.New("unexpected indentation")
}

func (r *lockReader) headerLine(key, value string) error {
	if err := r.finishPackage(); err != nil {
		return err
	}
	if key == "packages" || key == "dev" {
		if value != "" || r.header[key] != "" {
			return fmt.Errorf("%s must appear once, as a section", key)
		}
		r.header[key], r.section = "section", key
		return nil
	}
	if !slices.Contains([]string{"format", "hash", "composer-lock", "composer-json"}, key) {
		return fmt.Errorf("unknown key %q", key)
	}
	if _, ok := r.header[key]; ok {
		return fmt.Errorf("%s appears twice", key)
	}
	if key == "format" {
		r.header[key] = value
		return nil
	}
	text, err := scalar(value, false)
	r.header[key] = text
	return err
}

func (r *lockReader) packageLine(name, value string) error {
	if r.section == "" || value != "" {
		return fmt.Errorf("unexpected %q", name)
	}
	if err := r.finishPackage(); err != nil {
		return err
	}
	if r.names[name] {
		return fmt.Errorf("%s is locked twice", name)
	}
	r.names[name] = true
	r.open, r.current = true, Locked{Name: name, Dev: r.section == "dev"}
	r.fields, r.read, r.maps = [len(scalarFields)]string{}, [len(scalarFields)]bool{}, [len(mapFields)]phpjson.Value{}
	return nil
}

func (r *lockReader) fieldLine(key, value string) error {
	if !r.open {
		return fmt.Errorf("unexpected %q", key)
	}
	if err := r.finishBlock(); err != nil {
		return err
	}
	if field := slices.Index(scalarFields[:], key); field >= 0 {
		if r.read[field] {
			return fmt.Errorf("%s: %s appears twice", r.current.Name, key)
		}
		r.read[field] = true
		var err error
		r.fields[field], err = scalar(value, false)
		return err
	}
	field := slices.Index(mapFields[:], key)
	switch {
	case field < 0:
		return fmt.Errorf("%s: unknown field %q", r.current.Name, key)
	case r.maps[field].Kind != 0:
		return fmt.Errorf("%s: %s appears twice", r.current.Name, key)
	case field == transportOptions:
		options, err := phpjson.Parse([]byte(value))
		if err == nil && options.Kind != '{' {
			err = errors.New("transport-options must be a JSON object")
		}
		r.maps[field] = options
		return err
	case value == "":
		r.block, r.maps[field] = field, phpjson.Value{Kind: '{'}
		return nil
	}
	links, err := flowMap(value)
	r.maps[field] = links
	return err
}

func (r *lockReader) blockLine(key, value string) error {
	if r.block < 0 {
		return fmt.Errorf("unexpected %q", key)
	}
	links := &r.maps[r.block]
	if slices.Contains(links.Keys, key) {
		return fmt.Errorf("%s: %s appears twice in %s", r.current.Name, key, mapFields[r.block])
	}
	text, err := scalar(value, false)
	links.Keys, links.Values = append(links.Keys, key), append(links.Values, phpjson.Value{Kind: '"', Text: text})
	return err
}

func (r *lockReader) finishBlock() error {
	if r.block >= 0 && len(r.maps[r.block].Keys) == 0 {
		return fmt.Errorf("%s: %s has no entries", r.current.Name, mapFields[r.block])
	}
	r.block = -1
	return nil
}

func (r *lockReader) finishPackage() error {
	if !r.open {
		return nil
	}
	if err := r.finishBlock(); err != nil {
		return err
	}
	p, f := &r.current, &r.fields
	p.Version, p.Integrity = f[fieldVersion], f[fieldIntegrity]
	if r.read[fieldDist] {
		p.Dist = parseOriginValue(f[fieldDist], "zip")
	}
	if r.read[fieldSource] {
		p.Source = parseOriginValue(f[fieldSource], "git")
	}
	p.Dist.Shasum = f[fieldShasum]
	if r.read[fieldRef] {
		if p.Dist.Type == "" && p.Source.Type == "" {
			return fmt.Errorf("%s has a ref but no dist or source", p.Name)
		}
		if p.Dist.Type != "" {
			p.Dist.Reference = f[fieldRef]
		}
		if p.Source.Type != "" {
			p.Source.Reference = f[fieldRef]
		}
	}
	if r.read[fieldDistRef] {
		if p.Dist.Type == "" {
			return fmt.Errorf("%s has a dist-ref but no dist", p.Name)
		}
		p.Dist.Reference = f[fieldDistRef]
	}
	if r.read[fieldSourceRef] {
		if p.Source.Type == "" {
			return fmt.Errorf("%s has a source-ref but no source", p.Name)
		}
		p.Source.Reference = f[fieldSourceRef]
	}
	p.Require = objectOrEmpty(r.maps[0])
	p.Extras = phpjson.Value{Kind: '{'}
	for i, key := range extraKeys {
		if v := r.maps[i+1]; v.Kind != 0 {
			p.Extras.Keys, p.Extras.Values = append(p.Extras.Keys, key), append(p.Extras.Values, v)
		}
	}
	if p.Dist.Shasum != "" {
		p.Extras.Keys = append(p.Extras.Keys, "dist-shasum")
		p.Extras.Values = append(p.Extras.Values, phpjson.Value{Kind: '"', Text: p.Dist.Shasum})
	}
	r.lock.Packages = append(r.lock.Packages, *p)
	r.open = false
	return nil
}

// splitEntry splits "key: value" or "key:", where the key is plain or a double-quoted string.
func splitEntry(body string) (key, value string, err error) {
	rest := ""
	if body[0] == '"' {
		end := quotedEnd(body)
		if key, err = scalar(body[:end], false); err != nil {
			return "", "", err
		}
		rest = body[end:]
	} else {
		colon := strings.Index(body, ": ")
		if colon < 0 {
			if !strings.HasSuffix(body, ":") {
				return "", "", fmt.Errorf("%q is not a key and value", body)
			}
			colon = len(body) - 1
		}
		key, rest = body[:colon], body[colon:]
		if !yamlfile.Plain(key, false) {
			return "", "", fmt.Errorf("key %q must be quoted", key)
		}
	}
	if rest == ":" {
		return key, "", nil
	}
	value, ok := strings.CutPrefix(rest, ": ")
	if !ok || value == "" {
		return "", "", fmt.Errorf("%q is not a key and value", body)
	}
	return key, value, nil
}

// scalar reads a plain or double-quoted value. A plain value must be one Encode would write plain.
func scalar(value string, flow bool) (string, error) {
	if value != "" && value[0] == '"' {
		if len(value) > 1 && value[len(value)-1] == '"' {
			if inner := value[1 : len(value)-1]; !strings.ContainsAny(inner, "\\\"") && yamlfile.PlainRunes(inner) && !yamlfile.HasControl(inner) {
				return inner, nil
			}
		}
		v, err := phpjson.Parse([]byte(value))
		if err != nil || v.Kind != '"' {
			return "", fmt.Errorf("%s is not a valid quoted string", value)
		}
		return v.Text, nil
	}
	if !yamlfile.Plain(value, flow) {
		return "", fmt.Errorf("%q must be quoted", value)
	}
	return value, nil
}

// quotedEnd returns the index just past the double-quoted string that s starts with.
func quotedEnd(s string) int {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(s)
}

// flowMap reads {name: constraint, ...} with plain or double-quoted names and constraints.
func flowMap(value string) (phpjson.Value, error) {
	links := phpjson.Value{Kind: '{'}
	inner, opens := strings.CutPrefix(value, "{")
	inner, closes := strings.CutSuffix(inner, "}")
	if !opens || !closes {
		return links, fmt.Errorf("%s is not a map", value)
	}
	for inner != "" {
		var key, text string
		var err error
		if key, inner, err = flowScalar(inner, ": "); err != nil {
			return links, err
		}
		if text, inner, err = flowScalar(inner, ", "); err != nil {
			return links, err
		}
		if slices.Contains(links.Keys, key) {
			return links, fmt.Errorf("%s appears twice", key)
		}
		links.Keys, links.Values = append(links.Keys, key), append(links.Values, phpjson.Value{Kind: '"', Text: text})
	}
	return links, nil
}

// flowScalar reads one scalar from the front of s and the separator after it, unless s ends there.
func flowScalar(s, separator string) (string, string, error) {
	end := strings.Index(s, separator)
	if s != "" && s[0] == '"' {
		end = quotedEnd(s)
	}
	if end < 0 {
		end = len(s)
	}
	text, err := scalar(s[:end], true)
	if err != nil {
		return "", "", err
	}
	rest := s[end:]
	if rest == "" && separator == ", " {
		return text, "", nil
	}
	if rest, ok := strings.CutPrefix(rest, separator); ok && rest != "" {
		return text, rest, nil
	}
	return "", "", fmt.Errorf("%q is not a map entry", s)
}

func objectOrEmpty(v phpjson.Value) phpjson.Value {
	if v.Kind == 0 {
		return phpjson.Value{Kind: '{'}
	}
	return v
}

// Package returns the fields the index and the store need, in the same shape composer.lock gives.
func (p Locked) Package() Package {
	return Package{Name: p.Name, Version: p.Version, Dev: p.Dev, Dist: p.Dist, Source: p.Source}
}

// LockSource says which lock file an install reads.
type LockSource int

const (
	FromPicoLock     LockSource = iota // pico.lock is current
	FromComposerLock                   // import composer.lock: there is no pico.lock, or composer.lock changed after it
	NeedsUpdate                        // there is no lock at all
)

// Choose decides between the two lock files. Pico always writes both together and records composer.lock's
// digest in pico.lock, so a composer.lock with another digest was changed afterwards and is the newer one.
// The one exception is a composer.lock that no longer matches composer.json while pico.lock still does.
// A nil slice means the file does not exist. contentHash is the current composer.json's content hash.
func Choose(picoLock, composerLock []byte, contentHash string) (LockSource, error) {
	switch {
	case picoLock == nil && composerLock == nil:
		return NeedsUpdate, nil
	case picoLock == nil:
		return FromComposerLock, nil
	case composerLock == nil:
		return FromPicoLock, nil
	}
	pl, err := ParsePicoLock(picoLock)
	if err != nil {
		return 0, err
	}
	if pl.ComposerLock == TextDigest(composerLock) {
		return FromPicoLock, nil
	}
	cl, err := phpjson.Parse(composerLock)
	if err != nil {
		return 0, err
	}
	if pl.ContentHash == contentHash && text(cl, "content-hash") != contentHash {
		return FromPicoLock, nil
	}
	return FromComposerLock, nil
}

// KeepIntegrity copies integrity values from an earlier lock for every package whose version and
// references did not change, so re-importing a changed composer.lock keeps the hashes already committed.
func (pl *PicoLock) KeepIntegrity(previous PicoLock) {
	known := map[string]Locked{}
	for _, p := range previous.Packages {
		known[p.Name] = p
	}
	for i, p := range pl.Packages {
		old, ok := known[p.Name]
		if ok && p.Integrity == "" && old.Version == p.Version && old.Dist == p.Dist && old.Source == p.Source {
			pl.Packages[i].Integrity = old.Integrity
		}
	}
}

// TextDigest is Digest with CRLF read as LF, so a Windows checkout of composer.lock or of a generated
// composer.json is not a changed file.
func TextDigest(data []byte) string {
	return Digest(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
}

// Digest is the SRI-style SHA-256 of a file's bytes.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// stringMap reports whether v is absent, empty, or an object of strings, the only shape pico.lock keeps for links.
func stringMap(v phpjson.Value) bool {
	if v.Kind == 0 || (v.Kind == '[' && len(v.Values) == 0) {
		return true
	}
	if v.Kind != '{' {
		return false
	}
	for _, item := range v.Values {
		if item.Kind != '"' {
			return false
		}
	}
	return true
}
