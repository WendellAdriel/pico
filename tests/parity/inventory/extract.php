<?php

// Prints every inventory item found in a Composer PHAR as JSON, grouped by area.
// Usage: php extract.php <composer.phar>

use Composer\Config;
use Composer\Factory;
use Composer\IO\NullIO;
use Composer\Repository\RepositoryFactory;
use Composer\Util\HttpDownloader;
use Composer\Util\ProcessExecutor;

if ($argc !== 2) {
    fwrite(STDERR, "usage: php extract.php <composer.phar>\n");
    exit(1);
}

Phar::loadPhar($argv[1], 'composer.phar');
$root = 'phar://composer.phar';
require $root.'/vendor/autoload.php';

// Composer's setAccessible guard lets this run on PHP 8.0, where private properties need it.
function privateProperty(object $object, string $name): mixed
{
    $property = new ReflectionProperty($object, $name);
    (\PHP_VERSION_ID < 80100) and $property->setAccessible(true);

    return $property->getValue($object);
}

function constantsOf(string $class): array
{
    return array_values((new ReflectionClass($class))->getConstants());
}

function publicMethodsOf(string $class): array
{
    $methods = [];
    foreach ((new ReflectionClass($class))->getMethods(ReflectionMethod::IS_PUBLIC) as $method) {
        if (! str_starts_with($method->getName(), '__')) {
            $methods[] = $method->getName();
        }
    }

    return $methods;
}

function sourceFiles(string $root): Generator
{
    $files = new RecursiveIteratorIterator(new RecursiveDirectoryIterator($root.'/src'));
    foreach ($files as $file) {
        if ($file->getExtension() === 'php') {
            yield $file->getPathname() => file_get_contents($file->getPathname());
        }
    }
}

$io = new NullIO();
$config = new Config(false);
$config->merge(['config' => ['home' => sys_get_temp_dir().'/composer-inventory']]);

$schema = json_decode(file_get_contents($root.'/res/composer-schema.json'), true, flags: JSON_THROW_ON_ERROR);
$lockSchema = json_decode(file_get_contents($root.'/res/composer-lock-schema.json'), true, flags: JSON_THROW_ON_ERROR);

$environment = [];
foreach (sourceFiles($root) as $source) {
    preg_match_all('/(?:getenv|getComposerEnv|Platform::getEnv|Platform::putEnv|Platform::clearEnv)\(\s*\'([A-Z][A-Z0-9_]+)\'/', $source, $matches);
    preg_match_all('/\$_SERVER\[\'(COMPOSER[A-Z0-9_]*)\'\]/', $source, $serverMatches);
    array_push($environment, ...$matches[1], ...$serverMatches[1]);
}

// Config::get() builds COMPOSER_<KEY> at runtime for the config keys listed in its env-aware switch cases.
$configSource = file_get_contents($root.'/src/Composer/Config.php');
preg_match_all('/((?:\s*case \'[a-z-]+\':)+)\s*(?:\/\/[^\n]*\s*)*\$env = \'COMPOSER_\' \. strtoupper/', $configSource, $envCases);
foreach ($envCases[1] as $labels) {
    preg_match_all('/case \'([a-z-]+)\':/', $labels, $keys);
    foreach ($keys[1] as $key) {
        $environment[] = 'COMPOSER_'.strtoupper(strtr($key, '-', '_'));
    }
}

$factorySource = file_get_contents($root.'/src/Composer/Factory.php');
preg_match_all('/new (?:Installer\\\\)?([A-Za-z]+Installer)\(/', $factorySource, $installers);

$downloadManager = (new Factory())->createDownloadManager($io, $config, new HttpDownloader($io, $config), new ProcessExecutor($io));

$application = new Composer\Console\Application();
$commands = [];
$commandAliases = [];
$commandOptions = [];
$commandArguments = [];
foreach ($application->all() as $name => $command) {
    if ($name !== $command->getName()) {
        continue;
    }
    $commands[] = $name;
    foreach ($command->getAliases() as $alias) {
        $commandAliases[] = "{$name} {$alias}";
    }
    foreach ($command->getDefinition()->getOptions() as $option) {
        $commandOptions[] = "{$name} --{$option->getName()}";
    }
    foreach ($command->getDefinition()->getArguments() as $argument) {
        $commandArguments[] = "{$name} <{$argument->getName()}>";
    }
}
$globalOptions = array_map(fn ($option) => '--'.$option->getName(), $application->getDefinition()->getOptions());

$inventory = [
    'commands' => $commands,
    'command-aliases' => $commandAliases,
    'command-options' => $commandOptions,
    'command-arguments' => $commandArguments,
    'global-options' => $globalOptions,
    'config' => array_merge(array_keys(Config::$defaultConfig), array_keys($schema['properties']['config']['properties'])),
    'manifest' => array_keys($schema['properties']),
    'lock' => array_keys($lockSchema['properties']),
    'environment' => $environment,
    'repositories' => array_keys(privateProperty(RepositoryFactory::manager($io, $config), 'repositoryClasses')),
    'downloaders' => array_keys(privateProperty($downloadManager, 'downloaders')),
    'installers' => $installers[1],
    'events' => array_merge(
        constantsOf(Composer\Script\ScriptEvents::class),
        constantsOf(Composer\Plugin\PluginEvents::class),
        constantsOf(Composer\Installer\InstallerEvents::class),
        constantsOf(Composer\Installer\PackageEvents::class),
    ),
    'runtime' => array_merge(
        array_map(fn (string $method) => "InstalledVersions::{$method}", publicMethodsOf(Composer\InstalledVersions::class)),
        array_map(fn (string $method) => "ClassLoader::{$method}", publicMethodsOf(Composer\Autoload\ClassLoader::class)),
    ),
];

foreach ($inventory as $area => $names) {
    $names = array_values(array_unique($names));
    sort($names);
    $inventory[$area] = $names;
}

echo json_encode($inventory, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES), "\n";
