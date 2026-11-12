// Package lock reads and writes composer.lock exactly as Composer does, computes Composer's content hash,
// and holds Pico's compact pico.lock and the machine-local index built from it (decision 0002).
package lock

import (
	"crypto/md5" // #nosec G501 -- Composer's content-hash is MD5; it detects edits, it does not protect anything.
	"encoding/hex"
	"fmt"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/phpjson"
)

// contentHashKeys are the composer.json keys whose changes make a lock out of date (Locker::getContentHash).
var contentHashKeys = []string{
	"name", "version", "require", "require-dev", "conflict", "replace", "provide",
	"minimum-stability", "prefer-stable", "repositories", "extra",
}

// ContentHash computes composer.lock's "content-hash" for a composer.json, as Composer 2.11.1 does.
func ContentHash(composerJSON []byte) (string, error) {
	root, err := phpjson.Parse(composerJSON)
	if err != nil {
		return "", err
	}
	if root.Kind == '[' {
		// A JSON list has none of the relevant keys, so PHP hashes an empty array.
		sum := md5.Sum([]byte("[]")) // #nosec G401 -- see the import comment.
		return hex.EncodeToString(sum[:]), nil
	}
	if root.Kind != '{' {
		return "", fmt.Errorf("composer.json is not an object")
	}
	relevant := phpjson.Value{Kind: '{'}
	for i, key := range root.Keys {
		if slices.Contains(contentHashKeys, key) {
			relevant.Keys, relevant.Values = append(relevant.Keys, key), append(relevant.Values, root.Values[i])
		}
	}
	if config, ok := root.Get("config"); ok && config.Kind == '{' {
		kept := phpjson.Value{Kind: '{'}
		for _, key := range []string{"platform", "policy"} {
			if v, ok := config.Get(key); ok {
				kept.Keys, kept.Values = append(kept.Keys, key), append(kept.Values, v)
			}
		}
		if len(kept.Keys) > 0 {
			relevant.Keys, relevant.Values = append(relevant.Keys, "config"), append(relevant.Values, kept)
		}
	}
	sortKeys(&relevant)
	sum := md5.Sum(phpjson.EncodePHPArray(relevant)) // #nosec G401 -- see the import comment.
	return hex.EncodeToString(sum[:]), nil
}

// sortKeys orders an object's keys by bytes. The keys here are fixed non-numeric names, where PHP's ksort does the same.
func sortKeys(v *phpjson.Value) {
	order := make([]int, len(v.Keys))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int { return strings.Compare(v.Keys[a], v.Keys[b]) })
	keys, values := make([]string, len(order)), make([]phpjson.Value, len(order))
	for i, j := range order {
		keys[i], values[i] = v.Keys[j], v.Values[j]
	}
	v.Keys, v.Values = keys, values
}

// Package is the part of a locked package Pico needs to find or fetch its files.
type Package struct {
	Name, Version, Type string
	Dev                 bool
	Dist, Source        Origin
}

// Origin is a dist or source entry of a locked package.
type Origin struct {
	Type, URL, Reference, Shasum string
}

// Packages lists the locked packages, production first, in lock order.
func Packages(lock phpjson.Value) []Package {
	var packages []Package
	for _, section := range []string{"packages", "packages-dev"} {
		list, _ := lock.Get(section)
		for _, item := range list.Values {
			p := Package{Name: text(item, "name"), Version: text(item, "version"), Type: text(item, "type"), Dev: section == "packages-dev"}
			p.Dist, p.Source = origin(item, "dist"), origin(item, "source")
			packages = append(packages, p)
		}
	}
	return packages
}

func origin(pkg phpjson.Value, key string) Origin {
	v, ok := pkg.Get(key)
	if !ok {
		return Origin{}
	}
	return Origin{Type: text(v, "type"), URL: text(v, "url"), Reference: text(v, "reference"), Shasum: text(v, "shasum")}
}

func text(v phpjson.Value, key string) string {
	item, _ := v.Get(key)
	return item.Text
}
