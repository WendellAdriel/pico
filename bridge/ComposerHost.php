<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Composer;
use Composer\DependencyResolver\Operation\InstallOperation;
use Composer\DependencyResolver\Operation\OperationInterface;
use Composer\DependencyResolver\Operation\UninstallOperation;
use Composer\DependencyResolver\Operation\UpdateOperation;
use Composer\DependencyResolver\Request;
use Composer\DependencyResolver\Transaction;
use Composer\Factory;
use Composer\IO\ConsoleIO;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\PackageInterface;
use Composer\Plugin\Capability\CommandProvider;
use Composer\Plugin\PluginEvents;
use Composer\Plugin\PluginManager;
use Composer\Plugin\PreFileDownloadEvent;
use Composer\Plugin\PrePoolCreateEvent;
use Composer\EventDispatcher\Event;
use Phar;
use RuntimeException;
use Symfony\Component\Console\Helper\HelperSet;
use Symfony\Component\Console\Input\ArgvInput;
use Symfony\Component\Console\Input\ArrayInput;

/**
 * Hosts Composer plugins on Composer's own classes, loaded from the pinned PHAR, with Pico's state.
 * Composer never runs a package operation here: downloads and file changes go back to Pico.
 */
final class ComposerHost
{
    private ?Composer $composer = null;
    private ?BridgeApplication $application = null;
    private ConsoleIO $io;
    private ArrayLoader $loader;

    public function __construct(private Channel $channel)
    {
    }

    public static function register(Channel $channel): void
    {
        $host = new self($channel);
        $channel->register('composer.boot', fn (array $p): array => $host->boot($p));
        $channel->register('plugins.load', fn (array $p): array => $host->loadPlugins($p));
        $channel->register('events.script', fn (array $p): int => $host->composer()->getEventDispatcher()->dispatchScript($p['name'], $p['dev'] ?? true, [], $p['flags'] ?? []));
        $channel->register('events.package', fn (array $p): int => $host->dispatchPackageEvent($p));
        $channel->register('events.installer', fn (array $p): int => $host->dispatchInstallerEvent($p));
        $channel->register('events.prePoolCreate', fn (array $p): array => $host->prePoolCreate($p));
        $channel->register('events.preFileDownload', fn (array $p): string => $host->preFileDownload($p));
        $channel->register('installers.installPath', fn (array $p): ?string => $host->composer()->getInstallationManager()->getInstallPath($host->package($p['package'])));
        $channel->register('installers.run', fn (array $p): array => $host->runInstaller($p));
        $channel->register('commands.run', fn (array $p): int => $host->runCommand($p));
        $channel->register('state.localPackages', fn (): array => $host->localPackages());
        $channel->register('repo.reset', fn (): array => $host->resetLocalRepository());
        $channel->register('repo.add', fn (array $p): array => $host->addToLocalRepository($p['package']));
        $channel->register('plugins.register', fn (array $p): array => $host->registerPlugin($p['package']));
        $channel->register('transaction.operations', fn (array $p): array => $host->transactionOperations($p));
    }

    /**
     * Loads Composer's plugin API from a runtime folder Pico ships, or from a Composer PHAR.
     *
     * @param array{runtime?: string, phar?: string, project: string, argv?: list<string>, disableScripts?: bool} $params
     */
    private function boot(array $params): array
    {
        if (isset($params['runtime'])) {
            require_once $params['runtime'].'/vendor/autoload.php';
        } else {
            Phar::loadPhar($params['phar'], 'composer.phar');
            require_once 'phar://composer.phar/vendor/autoload.php';
        }

        $input = new ArgvInput($params['argv'] ?? ['composer']);
        $input->setInteractive(false);
        $this->io = new ConsoleIO($input, Factory::createOutput(), new HelperSet());
        $this->loader = new ArrayLoader();

        chdir($params['project']);
        $composer = (new Factory())->createComposer($this->io, $params['project'].'/composer.json', true, $params['project'], true, $params['disableScripts'] ?? false);
        // Set before plugins activate: installers read the download manager when they are constructed.
        $composer->setDownloadManager(new PicoDownloadManager($this->io, $this->channel));
        $this->composer = $composer;

        return ['composer' => Composer::getVersion(), 'pluginApi' => \Composer\Plugin\PluginInterface::PLUGIN_API_VERSION];
    }

    /** Empties the in-memory local repository, as at the start of a fresh install. Nothing is written. */
    private function resetLocalRepository(): array
    {
        $repository = $this->composer()->getRepositoryManager()->getLocalRepository();
        foreach ($repository->getCanonicalPackages() as $package) {
            $repository->removePackage($package);
        }

        return $this->localPackages();
    }

    /** Records a package Pico has put on disk, as an installer does before post-package-install. */
    private function addToLocalRepository(array $package): array
    {
        $this->composer()->getRepositoryManager()->getLocalRepository()->addPackage($this->package($package));

        return $this->localPackages();
    }

    /** Activates one plugin package right after Pico installs it, as Composer's PluginInstaller does. */
    private function registerPlugin(array $data): array
    {
        $package = $this->composer()->getRepositoryManager()->getLocalRepository()->findPackage($data['name'], '*') ?? $this->package($data);
        $this->application()->activatePlugins(new ArgvInput(['composer', 'install']), fn () => $this->composer()->getPluginManager()->registerPackage($package, true));

        return array_map(fn ($plugin): string => $plugin::class, $this->composer()->getPluginManager()->getPlugins());
    }

    /**
     * Composer's own operation order for moving from present to result packages.
     *
     * @param array{present: list<array>, result: list<array>} $params
     * @return list<array{kind: string, name: string}>
     */
    private function transactionOperations(array $params): array
    {
        $transaction = new Transaction($this->packages($params['present']), $this->packages($params['result']));

        return array_map(static fn (OperationInterface $operation): array => [
            'kind' => $operation->getOperationType(),
            'name' => ($operation instanceof UpdateOperation ? $operation->getTargetPackage() : $operation->getPackage())->getName(),
        ], $transaction->getOperations());
    }

    /**
     * Activates plugins from inside an Application method that takes an ArgvInput, because plugins
     * such as symfony/flex look for that frame on the call stack to register their commands.
     *
     * @param array{argv?: list<string>, installed?: bool} $params
     */
    private function loadPlugins(array $params): array
    {
        $this->application = new BridgeApplication($this->composer());
        $input = new ArgvInput($params['argv'] ?? ['composer', 'install']);
        $this->application->activatePlugins($input, function () use ($params): void {
            $manager = new PluginManager($this->io, $this->composer(), null, false);
            $this->composer()->setPluginManager($manager);
            if ($params['installed'] ?? true) {
                $manager->loadInstalledPlugins();
            }
            $init = new Event(PluginEvents::INIT);
            $this->composer()->getEventDispatcher()->dispatch($init->getName(), $init);
        });

        $commands = [];
        foreach ($this->composer()->getPluginManager()->getPluginCapabilities(CommandProvider::class, ['composer' => $this->composer(), 'io' => $this->io]) as $provider) {
            foreach ($provider->getCommands() as $command) {
                $this->application->addPluginCommand($command);
                $commands[] = $command->getName();
            }
        }
        $commands = array_merge($commands, $this->application->commandsAddedByPlugins());

        return [
            'plugins' => array_map(fn ($plugin): string => $plugin::class, $this->composer()->getPluginManager()->getPlugins()),
            'commands' => array_values(array_unique($commands)),
        ];
    }

    /** @param array{name: string, dev?: bool, operation: array, operations?: list<array>} $params */
    private function dispatchPackageEvent(array $params): int
    {
        $operation = $this->operation($params['operation']);
        $operations = array_map(fn (array $other): OperationInterface => $this->operation($other), $params['operations'] ?? [$params['operation']]);
        $localRepository = $this->composer()->getRepositoryManager()->getLocalRepository();

        return $this->composer()->getEventDispatcher()->dispatchPackageEvent($params['name'], $params['dev'] ?? true, $localRepository, $operations, $operation);
    }

    /** @param array{name: string, dev?: bool, present: list<array>, result: list<array>} $params */
    private function dispatchInstallerEvent(array $params): int
    {
        $transaction = new Transaction($this->packages($params['present']), $this->packages($params['result']));

        return $this->composer()->getEventDispatcher()->dispatchInstallerEvent($params['name'], $params['dev'] ?? true, true, $transaction);
    }

    /** @param array{packages: list<array>} $params */
    private function prePoolCreate(array $params): array
    {
        $root = $this->composer()->getPackage();
        $event = new PrePoolCreateEvent(
            PluginEvents::PRE_POOL_CREATE,
            [],
            new Request(),
            ['stable' => 0],
            $root->getStabilityFlags(),
            [],
            $root->getReferences(),
            $this->packages($params['packages']),
            [],
        );
        $this->composer()->getEventDispatcher()->dispatch($event->getName(), $event);

        return array_map(fn (PackageInterface $package): array => (new ArrayDumper())->dump($package), array_values($event->getPackages()));
    }

    /** @param array{url: string, package: array} $params */
    private function preFileDownload(array $params): string
    {
        $event = new PreFileDownloadEvent(PluginEvents::PRE_FILE_DOWNLOAD, $this->composer()->getLoop()->getHttpDownloader(), $params['url'], 'package', $this->package($params['package']));
        $this->composer()->getEventDispatcher()->dispatch($event->getName(), $event);

        return $event->getProcessedUrl();
    }

    /** Runs a custom installer step. Its file work comes back to Pico through PicoDownloadManager. */
    private function runInstaller(array $params): array
    {
        $manager = $this->composer()->getInstallationManager();
        $repository = $this->composer()->getRepositoryManager()->getLocalRepository();
        $operation = $this->operation($params['operation']);
        $promise = match (true) {
            $operation instanceof InstallOperation => $manager->install($repository, $operation),
            $operation instanceof UpdateOperation => $manager->update($repository, $operation),
            $operation instanceof UninstallOperation => $manager->uninstall($repository, $operation),
        };
        if ($promise !== null) {
            $this->composer()->getLoop()->wait([$promise]);
        }

        return $this->localPackages();
    }

    /** @param array{name: string, args?: array<string, mixed>} $params */
    private function runCommand(array $params): int
    {
        $command = $this->application()->find($params['name']);

        return $command->run(new ArrayInput(['command' => $params['name']] + ($params['args'] ?? [])), Factory::createOutput());
    }

    private function localPackages(): array
    {
        $packages = [];
        foreach ($this->composer()->getRepositoryManager()->getLocalRepository()->getCanonicalPackages() as $package) {
            $packages[$package->getName()] = $package->getPrettyVersion();
        }
        ksort($packages);

        return $packages;
    }

    /** @param array{kind: string, package?: array, initial?: array, target?: array} $operation */
    private function operation(array $operation): OperationInterface
    {
        return match ($operation['kind']) {
            'install' => new InstallOperation($this->package($operation['package'])),
            'update' => new UpdateOperation($this->package($operation['initial']), $this->package($operation['target'])),
            'uninstall' => new UninstallOperation($this->package($operation['package'])),
            default => throw new RuntimeException("Unknown operation {$operation['kind']}"),
        };
    }

    /** @param list<array> $packages @return list<PackageInterface> */
    private function packages(array $packages): array
    {
        return array_map(fn (array $package): PackageInterface => $this->package($package), $packages);
    }

    private function package(array $data): PackageInterface
    {
        return $this->loader->load($data);
    }

    private function composer(): Composer
    {
        return $this->composer ?? throw new RuntimeException('composer.boot has not run');
    }

    private function application(): BridgeApplication
    {
        return $this->application ?? throw new RuntimeException('plugins.load has not run');
    }
}
