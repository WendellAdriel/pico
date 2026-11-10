<?php

// Dumps the data providers of Composer's PlatformRepositoryTest to cases.json, each case as the runtime
// facts it mocks and the packages it expects.
// Usage: php generate.php <composer/composer checkout> <ref>

$root = $argv[1];
$ref = $argv[2];
$commit = trim(shell_exec('git -C '.escapeshellarg($root).' rev-parse '.escapeshellarg($ref.'^{commit}')));
$source = shell_exec('git -C '.escapeshellarg($root).' show '.escapeshellarg($ref.':tests/Composer/Test/Repository/PlatformRepositoryTest.php'));

eval('namespace Composer\Test; abstract class TestCase {}');
eval('namespace PHPUnit\Framework; class Assert { public static function __callStatic($name, $args) {} }');
eval('?>'.$source);

use Composer\Test\Repository\PlatformRepositoryTest;

function facts(array $constants, array $extensions, $info, array $functions, array $classes)
{
    $facts = array(
        'constants' => (object) $constants,
        'extensions' => $extensions,
        'extensionVersions' => (object) array_fill_keys($extensions, '100.200.300'),
        'extensionInfo' => (object) array_fill_keys($extensions, $info),
        'curlVersion' => null,
        // A mocked invoke() returns null for calls it does not list, and null !== false.
        'inetPton' => true,
        'resourceBundleVersion' => null,
        'intlUnicodeVersion' => null,
        'imagickVersion' => null,
        'hhvmVersion' => null,
    );
    $hasClass = function ($name) use ($classes) {
        foreach ($classes as $class) {
            if ($class[0] === $name) {
                return true;
            }
        }
        return false;
    };
    foreach ($functions as $function) {
        list($callable, $arguments, $result) = $function;
        if ($callable === 'curl_version') {
            $facts['curlVersion'] = $result['version'];
        } elseif ($callable === 'inet_pton') {
            $facts['inetPton'] = $result !== false;
        } elseif ($callable === array('ResourceBundle', 'create') && $hasClass('ResourceBundle')) {
            $facts['resourceBundleVersion'] = $result->get('Version');
        } elseif ($callable === array('IntlChar', 'getUnicodeVersion') && $hasClass('IntlChar')) {
            $facts['intlUnicodeVersion'] = implode('.', array_slice($result, 0, 3));
        } else {
            throw new RuntimeException('Unknown mocked call '.json_encode($callable));
        }
    }
    foreach ($classes as $class) {
        if ($class[0] === 'Imagick') {
            $version = $class[2]->getVersion();
            $facts['imagickVersion'] = $version['versionString'];
        }
    }
    return $facts;
}

$cases = array();
foreach (PlatformRepositoryTest::providePhpFlavorTestCases() as $i => $case) {
    $functions = isset($case[2]) ? $case[2] : array();
    $cases[] = array('name' => 'php flavor '.$i, 'facts' => facts($case[0], array(), null, $functions, array()), 'expect' => $case[1]);
}
foreach (PlatformRepositoryTest::provideLibraryTestCases() as $name => $case) {
    $extensions = (array) $case[0];
    $constants = array('PHP_VERSION' => '7.1.0');
    foreach (isset($case[4]) ? $case[4] : array() as $constant) {
        $constants[ltrim($constant[1].'::'.$constant[0], ':')] = $constant[2];
    }
    $expect = $case[2];
    foreach ($extensions as $extension) {
        $expect['ext-'.$extension] = '100.200.300';
    }
    $cases[] = array(
        'name' => 'library '.$name,
        'facts' => facts($constants, $extensions, $case[1], isset($case[3]) ? $case[3] : array(), isset($case[5]) ? $case[5] : array()),
        'expect' => $expect,
    );
}

$out = array('source' => array('repository' => 'composer/composer', 'ref' => $ref, 'commit' => $commit), 'cases' => $cases);
file_put_contents(__DIR__.'/cases.json', json_encode($out, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE)."\n");
