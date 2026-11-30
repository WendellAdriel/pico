<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Autoload\AutoloadGenerator;
use Composer\Composer;
use Composer\Config;
use Composer\Config\JsonConfigSource;
use Composer\EventDispatcher\EventDispatcher;
use Composer\Factory;
use Composer\Installer\BinaryInstaller;
use Composer\Installer\InstallationManager;
use Composer\Installer\LibraryInstaller;
use Composer\Installer\MetapackageInstaller;
use Composer\Installer\PluginInstaller;
use Composer\IO\IOInterface;
use Composer\Json\JsonFile;
use Composer\Package\Archiver\ArchiveManager;
use Composer\Package\Archiver\PharArchiver;
use Composer\Package\Archiver\ZipArchiver;
use Composer\Package\Loader\RootPackageLoader;
use Composer\Package\Locker;
use Composer\Package\RootPackage;
use Composer\Package\Version\VersionParser;
use Composer\PartialComposer;
use Composer\Repository\InstalledFilesystemRepository;
use Composer\Repository\RepositoryFactory;
use Composer\Repository\RepositoryManager;
use Composer\Util\Filesystem;
use Composer\Util\Loop;
use Composer\Util\Platform;
use Composer\Util\ProcessExecutor;
use Phar;
use ZipArchive;

/**
 * Builds the Composer object Factory::createComposer would, from a project Go loaded: Go's config, root
 * package, installed packages and lock, never the project's files. Plugins and init are the caller's.
 */
final class ComposerBuilder
{
    /** @var Channel */
    private $channel;

    /** @var IOInterface */
    private $io;

    public function __construct(Channel $channel, IOInterface $io)
    {
        $this->channel = $channel;
        $this->io = $io;
    }

    /**
     * The Config Go loaded: its merges replayed in order, with the files they came from.
     *
     * @param array{layers: list<array{source: string, data: array}>, sources: array{config: ?string, auth: ?string, localAuth: ?string}} $data
     */
    public function config(array $data, string $cwd): Config
    {
        $config = new Config(true, $cwd);
        foreach ($data['layers'] as $layer) {
            $config->merge($layer['data'], $layer['source']);
        }
        $sources = $data['sources'];
        if ($sources['config'] !== null) {
            $config->setConfigSource(new JsonConfigSource(new JsonFile($sources['config'], null, $this->io)));
        }
        if ($sources['auth'] !== null) {
            $config->setAuthConfigSource(new JsonConfigSource(new JsonFile($sources['auth'], null, $this->io), true));
        }
        if ($sources['localAuth'] !== null) {
            $config->setLocalAuthConfigSource(new JsonConfigSource(new JsonFile($sources['localAuth'], null, $this->io), true));
        }

        return $config;
    }

    /**
     * @param array<string, mixed> $project what Go sent for the project (internal/project/composerdata.go)
     * @param callable(PartialComposer, ProcessExecutor): EventDispatcher $createDispatcher
     */
    public function build(array $project, callable $createDispatcher): PartialComposer
    {
        $io = $this->io;
        $config = $this->config($project, $project['dir']);
        $composer = $project['full'] ? new Composer() : new PartialComposer();
        $composer->setConfig($config);
        if ($project['global']) {
            $composer->setGlobal();
        }
        if ($project['full']) {
            $io->loadConfiguration($config);
        }

        $httpDownloader = Factory::createHttpDownloader($io, $config);
        $process = new ProcessExecutor($io);
        $loop = new Loop($httpDownloader, $process);
        $composer->setLoop($loop);
        $dispatcher = $createDispatcher($composer, $process);
        $composer->setEventDispatcher($dispatcher);
        $repositories = RepositoryFactory::manager($io, $config, $httpDownloader, $dispatcher, $process);
        $composer->setRepositoryManager($repositories);

        $manifest = $project['manifest'];
        if (!$project['full'] && !isset($manifest['version'])) {
            $manifest['version'] = '1.0.0';
        }
        $parser = new VersionParser();
        $guesser = new GoVersionGuesser($config, $process, $parser, $io);
        $guesser->setGuessed($project['rootVersion'] ?? null);
        $package = (new RootPackageLoader($repositories, $config, $parser, $guesser, $io))->load($manifest, RootPackage::class, $project['dir']);
        $composer->setPackage($package);

        $vendorDir = $config->get('vendor-dir');
        $filesystem = new Filesystem($process);
        $installed = $project['installed'];
        $installedFile = new GoJsonFile($vendorDir.'/composer/installed.json', $io, static function () use ($installed): ?array {
            if (!$installed['exists']) {
                return null;
            }
            unset($installed['exists']);

            return $installed;
        }, true);
        $local = new InstalledFilesystemRepository($installedFile, true, $package, $filesystem);
        $local->setRepositoryManager($repositories);
        $repositories->setLocalRepository($local);

        $installers = new InstallationManager($loop, $io, $dispatcher);
        $composer->setInstallationManager($installers);
        if ($composer instanceof Composer) {
            $downloads = new PicoDownloadManager($io, $this->channel);
            $composer->setDownloadManager($downloads);
            $composer->setAutoloadGenerator(new AutoloadGenerator($dispatcher, $io));
            $composer->setArchiveManager($this->archiveManager($downloads, $loop));
        }
        $binaries = new BinaryInstaller($io, rtrim($config->get('bin-dir'), '/'), $config->get('bin-compat'), $filesystem, rtrim($vendorDir, '/'));
        $installers->addInstaller(new LibraryInstaller($io, $composer, null, $filesystem, $binaries));
        $installers->addInstaller(new PluginInstaller($io, $composer, $filesystem, $binaries));
        $installers->addInstaller(new MetapackageInstaller($io));

        if ($composer instanceof Composer) {
            $composer->setLocker($this->locker($project, $config, $installers, $repositories, $process));
        }

        return $composer;
    }

    /** Drops the local packages missing from disk, as Factory::createComposer's purgePackages does. */
    public static function purgeUninstalled(PartialComposer $composer): void
    {
        $local = $composer->getRepositoryManager()->getLocalRepository();
        foreach ($local->getPackages() as $package) {
            if (!$composer->getInstallationManager()->isPackageInstalled($local, $package)) {
                $local->removePackage($package);
            }
        }
    }

    private function archiveManager(PicoDownloadManager $downloads, Loop $loop): ArchiveManager
    {
        $archives = new ArchiveManager($downloads, $loop);
        if (class_exists(ZipArchive::class)) {
            $archives->addArchiver(new ZipArchiver());
        }
        if (class_exists(Phar::class)) {
            $archives->addArchiver(new PharArchiver());
        }

        return $archives;
    }

    /** A Locker that asks Go for the lock the first time a plugin reads it. */
    private function locker(array $project, Config $config, InstallationManager $installers, RepositoryManager $repositories, ProcessExecutor $process): Locker
    {
        $io = $this->io;
        $lockFile = Factory::getLockFile($project['file']);
        if (!$config->get('lock') && file_exists($lockFile)) {
            $io->writeError('<warning>'.$lockFile.' is present but ignored as the "lock" config option is disabled.</warning>');
        }
        $file = new JsonFile(Platform::getDevNull(), null, $io);
        if ($config->get('lock') && isset($project['lock'])) {
            $channel = $this->channel;
            $id = $project['lock'];
            $file = new GoJsonFile($lockFile, $io, static function () use ($channel, $id): ?array {
                $lock = $channel->call('lock.read', ['id' => $id]);

                return $lock['exists'] ? $lock['data'] : null;
            }, false);
        }
        $locker = new Locker($io, $file, $installers, $project['manifestJson'], $process);
        $locker->setRepositoryManager($repositories);

        return $locker;
    }
}
