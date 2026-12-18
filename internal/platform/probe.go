// Package platform ports Composer's platform repository: the php, ext-*, lib-* and composer packages
// a PHP runtime provides, probed from that runtime and adjusted by config.platform.
package platform

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Facts is what Composer's Runtime reads from PHP: constants, extensions and a few library calls.
type Facts struct {
	// PHPVersionID is the probed PHP's PHP_VERSION_ID, which decides whether MB_ONIGURUMA_VERSION is read.
	PHPVersionID int64
	// Constants holds the defined constants Composer reads, class constants as "Class::NAME".
	Constants         *phpjson.Array
	Extensions        []string
	ExtensionVersions map[string]string
	// ExtensionInfo is ReflectionExtension::info() text for the extensions Composer parses it for.
	ExtensionInfo         map[string]*string
	CurlVersion           *string
	InetPton              bool
	ResourceBundleVersion *string
	IntlUnicodeVersion    *string
	ImagickVersion        *string
	HHVMVersion           *string
	// Ini holds the ini values @php scripts get from Composer: allow_url_fopen, disable_functions and
	// memory_limit.
	Ini map[string]string
}

type factsJSON struct {
	PHPVersionID          int64              `json:"phpVersionId"`
	Constants             json.RawMessage    `json:"constants"`
	Extensions            []string           `json:"extensions"`
	ExtensionVersions     map[string]string  `json:"extensionVersions"`
	ExtensionInfo         map[string]*string `json:"extensionInfo"`
	CurlVersion           *string            `json:"curlVersion"`
	InetPton              bool               `json:"inetPton"`
	ResourceBundleVersion *string            `json:"resourceBundleVersion"`
	IntlUnicodeVersion    *string            `json:"intlUnicodeVersion"`
	ImagickVersion        *string            `json:"imagickVersion"`
	HHVMVersion           *string            `json:"hhvmVersion"`
	Ini                   map[string]string  `json:"ini"`
}

// ParseFacts reads facts as the probe prints them. Constants keep PHP's types.
func ParseFacts(data []byte) (*Facts, error) {
	var raw factsJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	constants := phpjson.NewArray()
	if len(raw.Constants) > 0 {
		decoded, err := phpjson.Decode(raw.Constants, true)
		if err != nil {
			return nil, err
		}
		if a, ok := decoded.(*phpjson.Array); ok {
			constants = a
		}
	}
	return &Facts{
		PHPVersionID: raw.PHPVersionID, Constants: constants, Extensions: raw.Extensions,
		ExtensionVersions: raw.ExtensionVersions, ExtensionInfo: raw.ExtensionInfo, CurlVersion: raw.CurlVersion,
		InetPton: raw.InetPton, ResourceBundleVersion: raw.ResourceBundleVersion, IntlUnicodeVersion: raw.IntlUnicodeVersion,
		ImagickVersion: raw.ImagickVersion, HHVMVersion: raw.HHVMVersion, Ini: raw.Ini,
	}, nil
}

// probeScript prints the facts as JSON. It stays compatible with PHP 7.2, Composer 2's oldest PHP.
const probeScript = `
$constants = array();
foreach (array('PHP_VERSION', 'PHP_DEBUG', 'PHP_ZTS', 'PHP_INT_SIZE', 'AF_INET6', 'GD_VERSION', 'GMP_VERSION', 'ICONV_VERSION',
	'INTL_ICU_VERSION', 'LIBXML_DOTTED_VERSION', 'OPENSSL_VERSION_TEXT', 'PCRE_VERSION', 'PGSQL_LIBPQ_VERSION', 'RD_KAFKA_VERSION',
	'SODIUM_LIBRARY_VERSION', 'LIBXSLT_DOTTED_VERSION', 'ZLIB_VERSION', 'HHVM_VERSION') as $name) {
	if (defined($name)) {
		$constants[$name] = constant($name);
	}
}
// Reading MB_ONIGURUMA_VERSION is deprecated as of PHP 8.6, so Composer only reads it before.
if (PHP_VERSION_ID < 80600 && defined('MB_ONIGURUMA_VERSION')) {
	$constants['MB_ONIGURUMA_VERSION'] = MB_ONIGURUMA_VERSION;
}
if (class_exists('ZipArchive', false) && defined('ZipArchive::LIBZIP_VERSION')) {
	$constants['ZipArchive::LIBZIP_VERSION'] = constant('ZipArchive::LIBZIP_VERSION');
}

$extensions = get_loaded_extensions();
$versions = array();
$info = array();
$parsed = array('amqp', 'bz2', 'curl', 'date', 'fileinfo', 'gd', 'intl', 'ldap', 'mbstring', 'memcached', 'pcre', 'mysqlnd',
	'pdo_mysql', 'mongodb', 'pgsql', 'pdo_pgsql', 'pq', 'sqlite3', 'pdo_sqlite', 'ssh2', 'xsl', 'yaml', 'zlib');
foreach ($extensions as $name) {
	$version = phpversion($name);
	$versions[$name] = $version === false ? '0' : $version;
	if (in_array($name, $parsed, true)) {
		$reflector = new ReflectionExtension($name);
		ob_start();
		$reflector->info();
		$info[$name] = (string) ob_get_clean();
	}
}

$facts = array(
	'phpVersionId' => PHP_VERSION_ID,
	'constants' => (object) $constants,
	'extensions' => $extensions,
	'extensionVersions' => (object) $versions,
	'extensionInfo' => (object) $info,
	'curlVersion' => null,
	'inetPton' => @inet_pton('::') !== false,
	'resourceBundleVersion' => null,
	'intlUnicodeVersion' => null,
	'imagickVersion' => null,
	'hhvmVersion' => defined('HHVM_VERSION') ? HHVM_VERSION : null,
	'ini' => (object) array(
		'allow_url_fopen' => (string) ini_get('allow_url_fopen'),
		'disable_functions' => (string) ini_get('disable_functions'),
		'memory_limit' => (string) ini_get('memory_limit'),
	),
);
if (function_exists('curl_version')) {
	$curl = curl_version();
	$facts['curlVersion'] = $curl['version'];
}
if (class_exists('ResourceBundle', false)) {
	try {
		$bundle = ResourceBundle::create('root', 'ICUDATA', false);
		if ($bundle !== null) {
			$facts['resourceBundleVersion'] = $bundle->get('Version');
		}
	} catch (Exception $e) {
	}
}
if (class_exists('IntlChar', false)) {
	$facts['intlUnicodeVersion'] = implode('.', array_slice(IntlChar::getUnicodeVersion(), 0, 3));
}
if (in_array('imagick', $extensions, true)) {
	$imagick = new Imagick();
	$version = $imagick->getVersion();
	$facts['imagickVersion'] = $version['versionString'];
}
// The files whose change could change these facts, so Pico can cache them: the binary, its ini files and
// folders and, on Linux, every file the process mapped, which covers extensions and shared libraries.
$files = array(PHP_BINARY, dirname(PHP_BINARY), PHP_CONFIG_FILE_PATH, (string) ini_get('extension_dir'));
$ini = php_ini_loaded_file();
if ($ini !== false) {
	$files[] = $ini;
}
$scanned = php_ini_scanned_files();
if ($scanned !== false) {
	foreach (explode(',', $scanned) as $file) {
		if (trim($file) !== '') {
			$files[] = trim($file);
		}
	}
}
$scanDirs = getenv('PHP_INI_SCAN_DIR');
foreach (explode(PATH_SEPARATOR, $scanDirs === false ? PHP_CONFIG_FILE_SCAN_DIR : $scanDirs) as $dir) {
	if ($dir !== '') {
		$files[] = $dir;
	}
}
$facts['filesComplete'] = PHP_OS_FAMILY === 'Linux' && is_readable('/proc/self/maps');
if ($facts['filesComplete']) {
	foreach (file('/proc/self/maps', FILE_IGNORE_NEW_LINES) as $line) {
		$parts = preg_split('/\s+/', $line, 6);
		if (isset($parts[5]) && substr($parts[5], 0, 1) === '/') {
			$files[] = $parts[5];
		}
	}
}
$facts['files'] = array_values(array_unique($files));
echo json_encode($facts, JSON_INVALID_UTF8_SUBSTITUTE);
`

// Probe runs php once to read the facts of its runtime. environ nil is the process environment.
func Probe(ctx context.Context, php string, environ []string) (*Facts, error) {
	output, err := runProbe(ctx, php, environ)
	if err != nil {
		return nil, err
	}
	return readProbe(ctx, output, environ)
}

func runProbe(ctx context.Context, php string, environ []string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, php, "-d", "display_errors=stderr", "-r", probeScript) // #nosec G204 -- PHP comes from Pico's configuration.
	cmd.Env = environ
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return nil, errors.New("could not probe the PHP platform with " + php + ": " + strings.TrimSpace(err.Error()+"\n"+stderr.String()))
	}
	return stdout.Bytes(), nil
}

func readProbe(ctx context.Context, output []byte, environ []string) (*Facts, error) {
	facts, err := ParseFacts(output)
	if err != nil {
		return nil, errors.New("could not read the PHP platform probe: " + err.Error())
	}
	if facts.HHVMVersion == nil {
		facts.HHVMVersion = hhvmVersion(ctx, environ)
	}
	return facts, nil
}

// hhvmVersion is HhvmDetector's fallback: ask an hhvm on the PATH.
func hhvmVersion(ctx context.Context, environ []string) *string {
	path, err := exec.LookPath("hhvm")
	if err != nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, path, "--php", "-d", "hhvm.jit=0", "-r", "echo HHVM_VERSION;") // #nosec G204 -- fixed arguments.
	if environ != nil {
		cmd.Env = environ
	} else {
		cmd.Env = os.Environ()
	}
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil
	}
	version := string(out)
	return &version
}

// FindPHP is the PHP Composer's PhpExecutableFinder would pick for Pico: PHP_BINARY when it names an
// executable, as a path or on PATH, otherwise php on PATH that is not a link to Pico. It returns "" when
// there is none.
func FindPHP(getenv func(string) (string, bool)) string {
	if php, ok := getenv("PHP_BINARY"); ok && php != "" {
		if info, err := os.Stat(php); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return php
		}
		if found, err := exec.LookPath(php); err == nil {
			return found
		}
		return ""
	}
	// php on PATH, past the php shim and any other link to Pico, so scripts and diagnose see a real PHP.
	// exec.LookPath read the process's PATH, which an environment without PATH still falls back to.
	path, ok := getenv("PATH")
	if !ok {
		path = os.Getenv("PATH")
	}
	for _, dir := range filepath.SplitList(path) {
		if dir == "" {
			dir = "."
		}
		file := filepath.Join(dir, "php")
		// #nosec G703 -- a PATH entry, as exec.LookPath reads it.
		if info, err := os.Stat(file); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 && !fsutil.IsSelf(file) {
			return file
		}
	}
	return ""
}
