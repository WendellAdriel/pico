package benchmarks

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
)

// Synthetic graph size: packages × versions, with conflicts and replaces that make the newest versions
// incompatible, so a solver has to backtrack. Every package's 1.0.0 requires only ^1.0 and conflicts with
// nothing below 1.1, so the graph always has a solution.
const (
	syntheticPackages = 200
	syntheticVersions = 20
	syntheticSeed     = 15
	syntheticRoots    = 20
)

func syntheticName(i int) string { return fmt.Sprintf("synthetic/p%03d", i) }

// GenerateSynthetic writes the synthetic graph's p2 metadata into mirrorDir and its root composer.json into
// projectDir. The same seed always writes the same bytes.
func GenerateSynthetic(mirrorDir, projectDir string) error {
	random := rand.New(rand.NewPCG(syntheticSeed, syntheticSeed)) // #nosec G404 -- a fixed seed for a reproducible graph, not a secret.
	for i := range syntheticPackages {
		name := syntheticName(i)
		var versions []map[string]any
		for v := syntheticVersions - 1; v >= 0; v-- {
			version := fmt.Sprintf("1.%d.0", v)
			entry := map[string]any{"name": name, "version": version, "version_normalized": version + ".0", "type": "library"}
			require, conflict := map[string]string{}, map[string]string{}
			for range 2 + random.IntN(3) {
				j := i + 1 + random.IntN(30)
				if j >= syntheticPackages {
					continue
				}
				require[syntheticName(j)] = fmt.Sprintf("^1.%d", random.IntN(v+1))
				if v > 0 && random.IntN(3) == 0 {
					// A newer version of this package rejects the newer versions of one of its dependencies.
					conflict[syntheticName(j)] = fmt.Sprintf(">=1.%d", 1+random.IntN(syntheticVersions-1))
				}
			}
			if v > 0 && random.IntN(4) == 0 {
				// And sometimes a package it doesn't require, so conflicts reach across branches.
				j := random.IntN(syntheticPackages)
				if j != i {
					conflict[syntheticName(j)] = fmt.Sprintf(">=1.%d", 1+random.IntN(syntheticVersions-1))
				}
			}
			if i%20 == 19 {
				entry["replace"] = map[string]string{fmt.Sprintf("synthetic/legacy%03d", i): "self.version"}
			}
			if k := i + 5; k < syntheticPackages && k%20 == 19 {
				// Required through the name a later package replaces, with that package required too.
				require[fmt.Sprintf("synthetic/legacy%03d", k)] = "^1.0"
				require[syntheticName(k)] = "^1.0"
			}
			if len(require) > 0 {
				entry["require"] = require
			}
			if len(conflict) > 0 {
				entry["conflict"] = conflict
			}
			versions = append(versions, entry)
		}
		data, err := json.Marshal(map[string]any{"packages": map[string]any{name: versions}})
		if err != nil {
			return err
		}
		path := filepath.Join(mirrorDir, "p2", filepath.FromSlash(name)+".json")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
	}
	root := map[string]string{}
	for i := range syntheticRoots {
		root[syntheticName(i)] = "^1.0"
	}
	data, err := json.MarshalIndent(map[string]any{"name": "bench/synthetic", "require": root, "minimum-stability": "stable"}, "", "    ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(projectDir, "composer.json"), append(data, '\n'), 0o644)
}
