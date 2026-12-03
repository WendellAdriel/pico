<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\InstalledVersions;
use Composer\Pcre\Preg;

/**
 * Reads vendor/composer/installed.php without running code it should not hold, as Composer's
 * e9fcd9bf9 does (unreleased after 2.11.3). The runtime's FilesystemRepository and PluginManager call it.
 */
final class SafeInstalledVersions
{
    private const PATTERN = <<<'REGEX'
{(?(DEFINE)
   (?<number>  -? \s*+ \d++ (?:\.\d++)? )
   (?<boolean> true | false | null )
   (?<strings> (?&string) (?: \s*+ \. \s*+ (?&string))*+ )
   (?<string>  (?: " (?:[^"\\$]*+ | \\ ["\\0] )* " | ' (?:[^'\\]*+ | \\ ['\\] )* ' ) )
   (?<array>   array \s*+ \( \s*+ (?: (?:(?&number)|(?&strings)) \s*+ => \s*+ (?: (?:__DIR__ \s*+ \. \s*+)? (?&strings) | (?&value) ) \s*+, \s*+ )*+  \s*+ \) )
   (?<value>   (?: (?&number) | (?&boolean) | (?&strings) | (?&array) ) )
)
^<\?php\s++return\s++(?&array)\s*+;$}ix
REGEX;

    /** FilesystemRepository::safelyLoadInstalledVersions. */
    public static function load(string $path): bool
    {
        $data = self::read($path);
        if ($data === null) {
            return false;
        }
        InstalledVersions::reload($data);

        return true;
    }

    /**
     * FilesystemRepository::primeInstalledVersionsForVendorDir: a class loader registered for a vendor dir
     * makes InstalledVersions include its installed.php, so its cache gets the checked data first.
     */
    public static function prime(string $vendorDir): void
    {
        $vendorDir = strtr($vendorDir, '\\', '/');
        if (!is_file($vendorDir.'/composer/installed.php')) {
            return;
        }
        $property = new \ReflectionProperty(InstalledVersions::class, 'installedByVendor');
        if (\PHP_VERSION_ID < 80100) {
            $property->setAccessible(true);
        }
        $installedByVendor = $property->getValue();
        if (!is_array($installedByVendor) || isset($installedByVendor[$vendorDir])) {
            return;
        }
        $installedByVendor[$vendorDir] = self::read($vendorDir.'/composer/installed.php') ?? [
            'root' => [
                'name' => '__root__',
                'pretty_version' => '1.0.0+no-version-set',
                'version' => '1.0.0.0',
                'reference' => null,
                'type' => 'library',
                'install_path' => $vendorDir.'/../',
                'aliases' => [],
                'dev' => false,
            ],
            'versions' => [],
        ];
        $property->setValue(null, $installedByVendor);
    }

    /** @return array<mixed>|null */
    private static function read(string $path): ?array
    {
        $contents = @file_get_contents($path);
        if (!is_string($contents) || !Preg::isMatch(self::PATTERN, trim($contents))) {
            return null;
        }
        $dir = var_export(dirname($path), true);
        // A callback, so backslashes and $n in the path are not replacement references.
        $code = Preg::replaceCallback('{=>\s*+__DIR__\s*+\.\s*+([\'"])}', static function (array $m) use ($dir): string {
            return '=> '.$dir.' . '.$m[1];
        }, $contents);
        // The rewrite is not string-aware, so the code that runs is checked again.
        if (!Preg::isMatch(self::PATTERN, trim($code))) {
            return null;
        }
        $data = eval('?>'.$code);

        return is_array($data) ? $data : null;
    }
}
