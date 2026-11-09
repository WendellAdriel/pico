package lock

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// PicoLock is the compact lock: one line per package, holding only what an install needs before any
// files are fetched. Autoload, bin, type and extra come from each package's own composer.json in the store.
type PicoLock struct {
	Format      int
	ContentHash string // composer.json's content hash, computed as Composer computes it
	// ComposerLock is the digest of the composer.lock written or imported together with this lock. A
	// different composer.lock on disk was changed after this lock, by Composer or by hand.
	ComposerLock string
	Packages     []Locked // production first, then dev, each sorted by name
}

// Locked is one package line: ["version", "dist", "source", "integrity", {require}, {extras}].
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
	pl := PicoLock{Format: 1, ContentHash: text(lock, "content-hash"), ComposerLock: composerLockDigest(composerLock)}
	for _, section := range []string{"packages", "packages-dev"} {
		list, _ := lock.Get(section)
		for _, item := range list.Values {
			p := Locked{Name: text(item, "name"), Version: text(item, "version"), Dev: section == "packages-dev"}
			p.Dist, p.Source = origin(item, "dist"), origin(item, "source")
			if strings.Contains(p.Dist.Reference, "#") || strings.Contains(p.Source.Reference, "#") {
				return PicoLock{}, fmt.Errorf("%s: a reference containing # cannot be written to pico.lock", p.Name)
			}
			p.Require, _ = item.Get("require")
			p.Extras = phpjson.Value{Kind: '{'}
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

// Encode writes the lock as JSON with one package per line, so a version bump changes one line in a diff.
func (pl PicoLock) Encode() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "{\n    \"format\": %d,\n    \"content-hash\": ", pl.Format)
	phpjson.WriteString(&b, pl.ContentHash, true)
	if pl.ComposerLock != "" {
		b.WriteString(",\n    \"composer-lock\": ")
		phpjson.WriteString(&b, pl.ComposerLock, true)
	}
	for _, dev := range []bool{false, true} {
		section := "packages"
		if dev {
			section = "packages-dev"
		}
		fmt.Fprintf(&b, ",\n    %q: {", section)
		first := true
		for _, p := range pl.Packages {
			if p.Dev != dev {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			b.WriteString("\n        ")
			phpjson.WriteString(&b, p.Name, true)
			b.WriteString(": [")
			for i, s := range []string{p.Version, originText(p.Dist), originText(p.Source), p.Integrity} {
				if i > 0 {
					b.WriteString(", ")
				}
				phpjson.WriteString(&b, s, true)
			}
			b.WriteString(", ")
			phpjson.WriteCompact(&b, objectOrEmpty(p.Require))
			if len(p.Extras.Keys) > 0 {
				b.WriteString(", ")
				phpjson.WriteCompact(&b, p.Extras)
			}
			b.WriteByte(']')
		}
		if !first {
			b.WriteString("\n    ")
		}
		b.WriteByte('}')
	}
	b.WriteString("\n}\n")
	return []byte(b.String())
}

// ParsePicoLock reads a lock written by Encode, or edited by hand as long as it stays valid JSON.
func ParsePicoLock(data []byte) (PicoLock, error) {
	root, err := phpjson.Parse(data)
	if err != nil {
		return PicoLock{}, err
	}
	format, _ := root.Get("format")
	if format.Text != "1" {
		return PicoLock{}, fmt.Errorf("pico.lock format %q is not supported", format.Text)
	}
	pl := PicoLock{Format: 1, ContentHash: text(root, "content-hash"), ComposerLock: text(root, "composer-lock")}
	for _, section := range []string{"packages", "packages-dev"} {
		list, _ := root.Get(section)
		for i, name := range list.Keys {
			fields := list.Values[i].Values
			if list.Values[i].Kind != '[' || len(fields) < 5 || len(fields) > 6 {
				return PicoLock{}, fmt.Errorf("pico.lock: %s has %d fields, want 5 or 6", name, len(fields))
			}
			p := Locked{Name: name, Version: fields[0].Text, Dev: section == "packages-dev", Integrity: fields[3].Text}
			p.Dist, p.Source = parseOrigin(fields[1].Text), parseOrigin(fields[2].Text)
			p.Require, p.Extras = fields[4], phpjson.Value{Kind: '{'}
			if len(fields) == 6 {
				p.Extras = fields[5]
			}
			if shasum, ok := p.Extras.Get("dist-shasum"); ok {
				p.Dist.Shasum = shasum.Text
			}
			pl.Packages = append(pl.Packages, p)
		}
	}
	return pl, nil
}

// originText writes "type url#reference". The type never holds a space and a reference never holds #,
// so the first space and the last # split it back even when a path or URL contains either.
func originText(o Origin) string {
	if o.Type == "" {
		return ""
	}
	return o.Type + " " + o.URL + "#" + o.Reference
}

func parseOrigin(s string) Origin {
	kind, rest, ok := strings.Cut(s, " ")
	if !ok {
		return Origin{}
	}
	hash := strings.LastIndexByte(rest, '#')
	if hash < 0 {
		return Origin{Type: kind, URL: rest}
	}
	return Origin{Type: kind, URL: rest[:hash], Reference: rest[hash+1:]}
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
	if pl.ComposerLock == composerLockDigest(composerLock) {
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

// composerLockDigest ignores line endings, so a Windows checkout with CRLF is not a newer composer.lock.
func composerLockDigest(data []byte) string {
	return Digest(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
}

// Digest is the SRI-style SHA-256 of a file's bytes.
func Digest(data []byte) string {
	sum := sha256.Sum256(data)
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}
