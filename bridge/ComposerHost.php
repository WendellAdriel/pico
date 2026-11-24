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
use Composer\Installer\InstallerEvent;
use Composer\Installer\PackageEvent;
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
use Composer\Script\Event as ScriptEvent;
use Composer\Util\Platform;
use Composer\Util\ProcessExecutor;
use Phar;
use RuntimeException;
use Symfony\Component\Console\Command\Command as SymfonyCommand;
use Symfony\Component\Console\Helper\HelperSet;
use Symfony\Component\Console\Helper\QuestionHelper;
use Symfony\Component\Console\Input\ArgvInput;
use Symfony\Component\Console\Input\ArrayInput;
use Symfony\Component\Console\Output\OutputInterface;

/**
 * Hosts Composer plugins on Composer's own classes, loaded from the pinned PHAR, with Pico's state.
 * Composer never runs a package operation here: downloads and file changes go back to Pico.
 */
final class ComposerHost
{
    /** @var Channel */
    private $channel;

    /** @var Composer|null */
    private $composer;

    /** @var BridgeApplication|null */
    private $application;

    /** @var ConsoleIO */
    private $io;

    /** @var ArrayLoader */
    private $loader;

    /** @var ScriptRunner|null */
    private $scripts;

    /** @var bool */
    private $projectLoader = false;

    public function __construct(Channel $channel)
    {
        $this->channel = $channel;
    }

    public static function register(Channel $channel): void
    {
        $host = new self($channel);
        // Methods that take the call's parameters. Closures, not arrow functions, keep PHP 7.2 support.
        $methods = [
            'composer.boot' => 'boot',
            'plugins.load' => 'loadPlugins',
            'events.script' => 'dispatchScript',
            'scripts.run' => 'runScript',
            'scripts.commandClass' => 'commandClass',
            'events.package' => 'dispatchPackageEvent',
            'events.installer' => 'dispatchInstallerEvent',
            'events.prePoolCreate' => 'prePoolCreate',
            'events.preFileDownload' => 'preFileDownload',
            'installers.installPath' => 'installPath',
            'installers.run' => 'runInstaller',
            'commands.run' => 'runCommand',
            'state.localPackages' => 'localPackages',
            'repo.reset' => 'resetLocalRepository',
            'repo.add' => 'addToLocalRepository',
            'plugins.register' => 'registerPlugin',
            'transaction.operations' => 'transactionOperations',
        ];
        foreach ($methods as $name => $method) {
            $channel->register($name, static function ($params) use ($host, $method) {
                return $host->{$method}(is_array($params) ? $params : []);
            });
        }
    }

    /**
     * Runs one PHP listener of an event Pico dispatches, with Pico's environment and process timeout, and
     * returns its exit code with the environment and timeout it leaves.
     *
     * @param array{event: array, callable: string, env: array<string, string>, timeout: int} $params
     */
    private function runScript(array $params): array
    {
        if ($this->scripts === null) {
            throw new RuntimeException('composer.boot ran without scripts');
        }
        $this->applyEnvironment($params['env']);
        ProcessExecutor::setTimeout($params['timeout']);
        $event = $this->scriptEvent($params['event']);
        if (!$event instanceof PackageEvent) {
            $this->composer()->getRepositoryManager()->getLocalRepository()->reload();
        }
        $code = $this->scripts->runListener($event, $params['callable'], $params['event']['commandClass'] ?? null);

        return ['code' => $code, 'env' => getenv(), 'timeout' => ProcessExecutor::getTimeout()];
    }

    /**
     * Reports whether a script names a Symfony command, which Composer's Application runs as the script's
     * command, with the description the command sets.
     *
     * @param array{name: string, class: string} $params
     */
    private function commandClass(array $params): array
    {
        if (!$this->projectLoader) {
            $this->projectLoader = true;
            $composer = $this->composer();
            $generator = $composer->getAutoloadGenerator();
            $packageMap = $generator->buildPackageMap($composer->getInstallationManager(), $composer->getPackage(), []);
            $map = $generator->parseAutoloads($packageMap, $composer->getPackage());
            $generator->createLoader($map, $composer->getConfig()->get('vendor-dir'))->register(false);
        }
        $class = $params['class'];
        if (!class_exists($class) || !is_subclass_of($class, SymfonyCommand::class)) {
            return ['command' => false, 'description' => ''];
        }

        return ['command' => true, 'description' => (new $class($params['name']))->getDescription()];
    }

    /** @param array<string, string> $env */
    private function applyEnvironment(array $env): void
    {
        foreach (getenv() as $name => $value) {
            if (!array_key_exists($name, $env)) {
                Platform::clearEnv($name);
            }
        }
        foreach ($env as $name => $value) {
            if (getenv($name) !== $value) {
                Platform::putEnv($name, $value);
            }
        }
    }

    /** Builds the ScriptEvent, PackageEvent or InstallerEvent Pico describes, with its originating event. */
    private function scriptEvent(array $data): Event
    {
        $kind = $data['data']['kind'] ?? 'script';
        $dev = $data['dev'] ?? true;
        if ($kind === 'package') {
            $repository = $this->composer()->getRepositoryManager()->getLocalRepository();
            foreach ($repository->getCanonicalPackages() as $package) {
                $repository->removePackage($package);
            }
            foreach ($this->packages($data['data']['local'] ?? []) as $package) {
                $repository->addPackage($package);
            }
            $operations = array_map(function (array $operation): OperationInterface {
                return $this->operation($operation);
            }, $data['data']['operations'] ?? []);

            return new PackageEvent($data['name'], $this->composer(), $this->io, $dev, $repository, $operations, $this->operation($data['data']['operation']));
        }
        if ($kind === 'installer') {
            $transaction = new Transaction($this->packages($data['data']['present'] ?? []), $this->packages($data['data']['result'] ?? []));

            return new InstallerEvent($data['name'], $this->composer(), $this->io, $dev, $data['data']['executeOperations'] ?? true, $transaction);
        }
        $flags = [];
        if (isset($data['optimize'])) {
            $flags['optimize'] = $data['optimize'];
        }
        if (isset($data['aliasInput'])) {
            $flags['script-alias-input'] = $data['aliasInput'];
        }
        $event = new ScriptEvent($data['name'], $this->composer(), $this->io, $dev, $data['args'] ?? [], $flags);
        if (isset($data['originating'])) {
            $event->setOriginatingEvent($this->scriptEvent($data['originating']));
        }

        return $event;
    }

    /** @param array{name: string, dev?: bool, flags?: array<string, mixed>} $params */
    private function dispatchScript(array $params): int
    {
        return $this->composer()->getEventDispatcher()->dispatchScript($params['name'], $params['dev'] ?? true, [], $params['flags'] ?? []);
    }

    /** @param array{package: array} $params */
    private function installPath(array $params): ?string
    {
        return $this->composer()->getInstallationManager()->getInstallPath($this->package($params['package']));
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
        $input->setInteractive($params['interactive'] ?? false);
        $output = Factory::createOutput();
        if (isset($params['verbosity'])) {
            $output->setVerbosity($params['verbosity']);
        }
        if (isset($params['decorated'])) {
            $output->setDecorated($params['decorated']);
        }
        $this->io = new ConsoleIO($input, $output, new HelperSet([new QuestionHelper()]));
        $this->loader = new ArrayLoader();

        chdir($params['project']);
        // Pico loaded the project already and showed its warnings, so a host for scripts loads it quietly.
        $verbosity = $output->getVerbosity();
        if ($params['scripts'] ?? false) {
            $output->setVerbosity(OutputInterface::VERBOSITY_QUIET);
        }
        try {
            $composer = (new Factory())->createComposer($this->io, $params['project'].'/composer.json', true, $params['project'], true, $params['disableScripts'] ?? false);
        } finally {
            $output->setVerbosity($verbosity);
        }
        // Set before plugins activate: installers read the download manager when they are constructed.
        $composer->setDownloadManager(new PicoDownloadManager($this->io, $this->channel));
        if ($params['scripts'] ?? false) {
            $this->scripts = new ScriptRunner($composer, $this->io, $this->channel);
            $composer->setEventDispatcher($this->scripts);
        }
        $this->composer = $composer;

        return ['composer' => Composer::getVersion(), 'pluginApi' => \Composer\Plugin\PluginInterface::PLUGIN_API_VERSION];
    }

    /** Empties the in-memory local repository, as at the start of a fresh install. Nothing is written. */
    private function resetLocalRepository(array $params = []): array
    {
        $repository = $this->composer()->getRepositoryManager()->getLocalRepository();
        foreach ($repository->getCanonicalPackages() as $package) {
            $repository->removePackage($package);
        }

        return $this->localPackages();
    }

    /** Records a package Pico has put on disk, as an installer does before post-package-install. */
    /** @param array{package: array} $params */
    private function addToLocalRepository(array $params): array
    {
        $this->composer()->getRepositoryManager()->getLocalRepository()->addPackage($this->package($params['package']));

        return $this->localPackages();
    }

    /** Activates one plugin package right after Pico installs it, as Composer's PluginInstaller does. */
    /** @param array{package: array} $params */
    private function registerPlugin(array $params): array
    {
        $data = $params['package'];
        $package = $this->composer()->getRepositoryManager()->getLocalRepository()->findPackage($data['name'], '*') ?? $this->package($data);
        $this->application()->activatePlugins(new ArgvInput(['composer', 'install']), function () use ($package): void {
            $this->composer()->getPluginManager()->registerPackage($package, true);
        });

        return $this->pluginClasses();
    }

    /** @return list<string> */
    private function pluginClasses(): array
    {
        return array_map('get_class', $this->composer()->getPluginManager()->getPlugins());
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

        return array_map(static function (OperationInterface $operation): array {
            $package = $operation instanceof UpdateOperation ? $operation->getTargetPackage() : $operation->getPackage();

            return ['kind' => $operation->getOperationType(), 'name' => $package->getName()];
        }, $transaction->getOperations());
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
            'plugins' => $this->pluginClasses(),
            'commands' => array_values(array_unique($commands)),
        ];
    }

    /** @param array{name: string, dev?: bool, operation: array, operations?: list<array>} $params */
    private function dispatchPackageEvent(array $params): int
    {
        $operation = $this->operation($params['operation']);
        $operations = array_map(function (array $other): OperationInterface {
            return $this->operation($other);
        }, $params['operations'] ?? [$params['operation']]);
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
            []
        );
        $this->composer()->getEventDispatcher()->dispatch($event->getName(), $event);

        $dumper = new ArrayDumper();

        return array_map(static function (PackageInterface $package) use ($dumper): array {
            return $dumper->dump($package);
        }, array_values($event->getPackages()));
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
        if ($operation instanceof InstallOperation) {
            $promise = $manager->install($repository, $operation);
        } elseif ($operation instanceof UpdateOperation) {
            $promise = $manager->update($repository, $operation);
        } else {
            $promise = $manager->uninstall($repository, $operation);
        }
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

    private function localPackages(array $params = []): array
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
        switch ($operation['kind']) {
            case 'install':
                return new InstallOperation($this->package($operation['package']));
            case 'update':
                return new UpdateOperation($this->package($operation['initial']), $this->package($operation['target']));
            case 'uninstall':
                return new UninstallOperation($this->package($operation['package']));
        }

        throw new RuntimeException("Unknown operation {$operation['kind']}");
    }

    /** @param list<array> $packages @return list<PackageInterface> */
    private function packages(array $packages): array
    {
        return array_map(function (array $package): PackageInterface {
            return $this->package($package);
        }, $packages);
    }

    private function package(array $data): PackageInterface
    {
        return $this->loader->load($data);
    }

    private function composer(): Composer
    {
        if ($this->composer === null) {
            throw new RuntimeException('composer.boot has not run');
        }

        return $this->composer;
    }

    private function application(): BridgeApplication
    {
        if ($this->application === null) {
            throw new RuntimeException('plugins.load has not run');
        }

        return $this->application;
    }
}
