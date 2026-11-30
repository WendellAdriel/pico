<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Composer;
use Composer\Config;
use Composer\EventDispatcher\Event;
use Composer\EventDispatcher\EventDispatcher;
use Composer\Factory;
use Composer\IO\IOInterface;
use Composer\IO\NullIO;
use Composer\PartialComposer;
use Composer\Plugin\PluginEvents;
use Composer\Repository\FilesystemRepository;
use Composer\Util\Platform;
use InvalidArgumentException;
use RuntimeException;

/**
 * Factory::createConfig and Factory::createComposer in the runtime Pico ships: plugins that call them
 * get objects built from what Go loads, fresh from the files, instead of Composer's own loading.
 */
final class PicoFactory
{
    /** @var Channel|null */
    private static $channel;

    public static function connect(Channel $channel): void
    {
        self::$channel = $channel;
    }

    public static function createConfig(?IOInterface $io = null, ?string $cwd = null): Config
    {
        $cwd = $cwd ?? Platform::getCwd(true);
        $data = self::channel()->call('composer.config', ['cwd' => $cwd]);

        return (new ComposerBuilder(self::channel(), $io ?? new NullIO()))->config($data, $cwd);
    }

    /**
     * @param string|array<string, mixed>|null $localConfig
     * @param bool|'local'|'global' $disablePlugins
     * @return Composer|PartialComposer
     */
    public static function createComposer(IOInterface $io, $localConfig = null, $disablePlugins = false, ?string $cwd = null, bool $fullLoad = true, bool $disableScripts = false)
    {
        if (is_string($localConfig) && is_file($localConfig) && null === $cwd) {
            $cwd = dirname($localConfig);
        }
        $cwd = $cwd ?? Platform::getCwd(true);
        if (null === $localConfig) {
            $localConfig = Factory::getComposerFile();
        }
        if (!is_string($localConfig)) {
            throw new RuntimeException('Pico builds Composer objects from a composer.json file, and a plugin passed its configuration as an array instead.');
        }
        if (!is_file($localConfig)) {
            $message = $localConfig === './composer.json' || $localConfig === 'composer.json'
                ? 'Pico could not find a composer.json file in '.$cwd
                : 'Pico could not find the config file: '.$localConfig;
            $instructions = $fullLoad ? 'To initialize a project, please create a composer.json file. See https://getcomposer.org/basic-usage' : '';
            throw new InvalidArgumentException($message.PHP_EOL.$instructions);
        }

        $project = self::channel()->call('composer.load', ['file' => $localConfig, 'cwd' => $cwd, 'full' => $fullLoad]);
        $slot = $project['slot'];
        $composer = (new ComposerBuilder(self::channel(), $io))->build($project, static function (PartialComposer $composer) use ($io, $disableScripts, $slot): EventDispatcher {
            // Go dispatches this object's events, to its own plugins and its project's scripts.
            $dispatcher = new ScriptRunner($composer, $io, self::channel(), $slot);
            $dispatcher->setRunScripts(!$disableScripts);

            return $dispatcher;
        });
        // Composer loads InstalledVersions here, before plugins that may need it.
        $installedVersions = $composer->getConfig()->get('vendor-dir').'/composer/installed.php';
        if ($fullLoad && false === $disablePlugins && false === $disableScripts && !class_exists('Composer\InstalledVersions', false) && file_exists($installedVersions) && class_exists('Composer\InstalledVersions')) {
            FilesystemRepository::safelyLoadInstalledVersions($installedVersions);
        }

        if ($composer instanceof Composer) {
            $globalComposer = $composer->isGlobal() ? null : self::globalComposer($io, $composer->getConfig(), $disablePlugins, $disableScripts);
            $plugins = new PicoPluginManager($io, $composer, self::channel(), $globalComposer, $disablePlugins, $slot);
            $composer->setPluginManager($plugins);
            if ($composer->isGlobal()) {
                $plugins->setRunningInGlobalDir(true);
            }
            $plugins->loadInstalledPlugins();
        }

        if ($fullLoad) {
            $init = new Event(PluginEvents::INIT);
            $composer->getEventDispatcher()->dispatch($init->getName(), $init);
            ComposerBuilder::purgeUninstalled($composer);
        }

        return $composer;
    }

    /**
     * Factory::createGlobalComposer: the COMPOSER_HOME project, or null when it does not load.
     *
     * @param bool|'local'|'global' $disablePlugins
     */
    public static function globalComposer(IOInterface $io, Config $config, $disablePlugins, bool $disableScripts): ?PartialComposer
    {
        $disablePlugins = $disablePlugins === 'global' || $disablePlugins === true;
        try {
            return self::createComposer($io, $config->get('home').'/composer.json', $disablePlugins, $config->get('home'), false, $disableScripts);
        } catch (\Exception $e) {
            $io->writeError('Failed to initialize global composer: '.$e->getMessage(), true, IOInterface::DEBUG);
        }

        return null;
    }

    private static function channel(): Channel
    {
        if (self::$channel === null) {
            throw new RuntimeException('Composer\Factory works only inside Pico\'s bridge host.');
        }

        return self::$channel;
    }
}
