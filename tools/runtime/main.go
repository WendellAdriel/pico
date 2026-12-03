// Command runtime builds the PHP runtime Pico ships for scripts and plugins (decision 0004): the pinned
// Composer PHAR's classes without the install engine, written to internal/composerruntime/composer.tar.gz.
package main

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/archive"
	"github.com/WendellAdriel/pico/tests/parity"
)

// removed are the install engine's classes, which Go replaces and plugin code must not run.
var removed = []string{
	"src/Composer/Installer.php",
	"src/Composer/DependencyResolver/Decisions.php",
	"src/Composer/DependencyResolver/DefaultPolicy.php",
	"src/Composer/DependencyResolver/GenericRule.php",
	"src/Composer/DependencyResolver/MultiConflictRule.php",
	"src/Composer/DependencyResolver/PolicyInterface.php",
	"src/Composer/DependencyResolver/PoolBuilder.php",
	"src/Composer/DependencyResolver/PoolOptimizer.php",
	"src/Composer/DependencyResolver/Problem.php",
	"src/Composer/DependencyResolver/Rule2Literals.php",
	"src/Composer/DependencyResolver/Rule.php",
	"src/Composer/DependencyResolver/RuleSetGenerator.php",
	"src/Composer/DependencyResolver/RuleSetIterator.php",
	"src/Composer/DependencyResolver/RuleSet.php",
	"src/Composer/DependencyResolver/RuleWatchChain.php",
	"src/Composer/DependencyResolver/RuleWatchGraph.php",
	"src/Composer/DependencyResolver/RuleWatchNode.php",
	"src/Composer/DependencyResolver/SolverBugException.php",
	"src/Composer/DependencyResolver/Solver.php",
	"src/Composer/DependencyResolver/SolverProblemsException.php",
}

// patches gives methods of the runtime's Composer classes new bodies that call Pico, by file.
var patches = map[string]map[string]string{
	// The Factory methods that load a project, so a plugin's call builds from what Go loads.
	"src/Composer/Factory.php": {
		"public static function createConfig(": "return \\Pico\\Bridge\\PicoFactory::createConfig($io, $cwd);",
		"public function createComposer(":      "return \\Pico\\Bridge\\PicoFactory::createComposer($io, $localConfig, $disablePlugins, $cwd, $fullLoad, $disableScripts);",
	},
	// installed.php is checked before it runs, as Composer's e9fcd9bf9 does (unreleased after 2.11.3).
	"src/Composer/Repository/FilesystemRepository.php": {
		"public static function safelyLoadInstalledVersions(": "return \\Pico\\Bridge\\SafeInstalledVersions::load($path);",
	},
	"src/Composer/Plugin/PluginManager.php": {
		"private function registerAutoloads(": registerAutoloads,
	},
}

// registerAutoloads is PluginManager::registerAutoloads with e9fcd9bf9's priming of InstalledVersions.
const registerAutoloads = `$generator = $this->composer->getAutoloadGenerator();
$map = $generator->parseAutoloads($autoloads, $rootPackage);
$vendorDir = $this->composer->getConfig()->get('vendor-dir');
\Pico\Bridge\SafeInstalledVersions::prime($vendorDir);
$classLoader = $generator->createLoader($map, $vendorDir);
$classLoader->register(false);
foreach ($map['files'] as $fileIdentifier => $file) {
    // Composer skips laminas/laminas-zendframework-bridge:src/autoload.php (composer/composer#10349).
    if ($fileIdentifier === '7e9bd612cc444b3eed788ebbe46263a0') {
        continue;
    }
    \Composer\Autoload\composerRequire($fileIdentifier, $file);
}
return $classLoader;`

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	root, err := parity.RootDir()
	if err != nil {
		return err
	}
	pin, err := parity.LoadPin(filepath.Join(root, "tests", "parity", "COMPOSER_PIN.json"))
	if err != nil {
		return err
	}
	phar, err := parity.EnsurePhar(context.Background(), pin, filepath.Join(root, ".cache", "oracle"))
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "pico-runtime-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := archive.Extract(context.Background(), archive.Request{Package: "composer/composer", Type: "phar", File: phar, Dir: dir, Limits: archive.DefaultLimits}); err != nil {
		return err
	}
	for _, file := range removed {
		if err := os.Remove(filepath.Join(dir, filepath.FromSlash(file))); err != nil {
			return err
		}
	}
	for file, methods := range patches {
		if err := patch(filepath.Join(dir, filepath.FromSlash(file)), methods); err != nil {
			return err
		}
	}
	target := filepath.Join(root, "internal", "composerruntime", "composer.tar.gz")
	if err := writeTarball(dir, target); err != nil {
		return err
	}
	data, err := os.ReadFile(target) // #nosec G304 -- the file this command just wrote.
	if err != nil {
		return err
	}
	sum := sha256.Sum256(data)
	version := pin.Version + " " + hex.EncodeToString(sum[:]) + "\n"
	return os.WriteFile(filepath.Join(root, "internal", "composerruntime", "VERSION"), []byte(version), 0o644) // #nosec G306 G703 -- committed source file.
}

// writeTarball writes dir as a gzipped tar with sorted entries and fixed times, so a rebuild is identical.
func writeTarball(dir, target string) error {
	var files []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, path)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	if err != nil {
		return err
	}
	slices.Sort(files)
	out, err := os.Create(target) // #nosec G304 -- the repository's own file.
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	zipped, err := gzip.NewWriterLevel(out, gzip.BestCompression)
	if err != nil {
		return err
	}
	tw := tar.NewWriter(zipped)
	for _, file := range files {
		if err := addFile(tw, dir, file); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := zipped.Close(); err != nil {
		return err
	}
	return out.Close()
}

func addFile(tw *tar.Writer, dir, file string) error {
	f, err := os.Open(filepath.Join(dir, filepath.FromSlash(file))) // #nosec G304 -- a file of the extracted PHAR.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	mode := int64(0o644)
	if strings.HasPrefix(file, "bin/") {
		mode = 0o755
	}
	if err := tw.WriteHeader(&tar.Header{Name: file, Mode: mode, Size: info.Size(), Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return err
	}
	_, err = io.Copy(tw, f)
	return err
}

// patch gives each method in methods, keyed by its signature, a new body.
func patch(path string, methods map[string]string) error {
	data, err := os.ReadFile(path) // #nosec G304 -- a file of the extracted PHAR.
	if err != nil {
		return err
	}
	source := string(data)
	for signature, body := range methods {
		if source, err = replaceBody(source, signature, body); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
	}
	return os.WriteFile(path, []byte(source), 0o644) // #nosec G306 G703 -- a file of the extracted PHAR.
}

// replaceBody replaces the body of the method declared by signature, skipping braces in strings and comments.
func replaceBody(source, signature, body string) (string, error) {
	start := strings.Index(source, signature)
	if start < 0 {
		return "", fmt.Errorf("no %q", signature)
	}
	open := start + strings.IndexByte(source[start:], '{')
	depth := 0
	for i := open; i < len(source); i++ {
		switch c := source[i]; {
		case c == '\'' || c == '"':
			i = closingQuote(source, i)
		case strings.HasPrefix(source[i:], "//"):
			i += strings.IndexByte(source[i:], '\n')
		case strings.HasPrefix(source[i:], "/*"):
			i += strings.Index(source[i:], "*/") + 1
		case c == '{':
			depth++
		case c == '}':
			depth--
			if depth == 0 {
				return source[:open] + "{\n" + body + "\n}" + source[i+1:], nil
			}
		}
	}
	return "", fmt.Errorf("%q has no closing brace", signature)
}

// closingQuote is the index of the quote that ends the PHP string starting at i.
func closingQuote(source string, i int) int {
	quote := source[i]
	for i++; i < len(source) && source[i] != quote; i++ {
		if source[i] == '\\' {
			i++
		}
	}
	return i
}
