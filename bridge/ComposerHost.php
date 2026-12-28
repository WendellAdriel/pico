<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Closure;
use Composer\Composer;
use Composer\DependencyResolver\Operation\InstallOperation;
use Composer\DependencyResolver\Operation\MarkAliasInstalledOperation;
use Composer\DependencyResolver\Operation\MarkAliasUninstalledOperation;
use Composer\DependencyResolver\Operation\OperationInterface;
use Composer\DependencyResolver\Operation\UninstallOperation;
use Composer\DependencyResolver\Operation\UpdateOperation;
use Composer\DependencyResolver\Request;
use Composer\DependencyResolver\Transaction;
use Composer\EventDispatcher\Event;
use Composer\EventDispatcher\EventDispatcher;
use Composer\Factory;
use Composer\Installer\InstallationManager;
use Composer\Installer\InstallerEvent;
use Composer\Installer\LibraryInstaller;
use Composer\Installer\PackageEvent;
use Composer\IO\ConsoleIO;
use Composer\IO\IOInterface;
use Composer\Package\AliasPackage;
use Composer\Package\CompleteAliasPackage;
use Composer\Package\CompletePackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\Link;
use Composer\Package\Loader\ArrayLoader;
use Composer\Package\PackageInterface;
use Composer\PartialComposer;
use Composer\Plugin\Capability\CommandProvider;
use Composer\Plugin\CommandEvent;
use Composer\Plugin\PluginEvents;
use Composer\Plugin\PostFileDownloadEvent;
use Composer\Plugin\PreCommandRunEvent;
use Composer\Plugin\PreFileDownloadEvent;
use Composer\Plugin\PrePoolCreateEvent;
use Composer\Repository\ConfigurableRepositoryInterface;
use Composer\Repository\FilesystemRepository;
use Composer\Repository\InstalledRepositoryInterface;
use Composer\Repository\RepositoryInterface;
use Composer\Script\Event as ScriptEvent;
use Composer\Semver\Constraint\Constraint;
use Composer\Semver\Constraint\ConstraintInterface;
use Composer\Semver\Constraint\MultiConstraint;
use Composer\Semver\VersionParser;
use Composer\Util\ErrorHandler;
use Composer\Util\Http\Response;
use Composer\Util\Platform;
use Composer\Util\ProcessExecutor;
use InvalidArgumentException;
use RuntimeException;
use Symfony\Component\Console\Command\Command as SymfonyCommand;
use Symfony\Component\Console\Helper\HelperSet;
use Symfony\Component\Console\Helper\QuestionHelper;
use Symfony\Component\Console\Input\ArgvInput;
use Symfony\Component\Console\Input\ArrayInput;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputDefinition;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Input\InputOption;
use Symfony\Component\Console\Output\OutputInterface;

/**
 * Hosts Composer plugins on Composer's own classes, from the runtime Pico ships, with Pico's state.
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

    /** @var OutputInterface */
    private $output;

    /** @var list<object> the installers Composer set up, which plugins' installers take precedence over */
    private $defaultInstallers = [];

    /** @var array<int, int> the place of each package Go sent with the last pre-pool-create event, by object id */
    private $poolIndexes = [];

    /** @var array<string, mixed>|null the dump of the package a pre-file-download event downloads */
    private $downloadPackageDump;

    /**
     * @var array<int, string|null> a hash of the state of those packages, links, constraints and dates included, to find
     * the ones a listener changed, even in place
     */
    private $poolStates = [];

    /** @var array<int, PackageInterface> the packages Go sent by number, loaded once and shared by later events */
    private $refs = [];

    /** @var array<string, AliasPackage> the aliases built for those packages, by number and version */
    private $aliases = [];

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
            'plugins.deactivate' => 'deactivatePlugin',
            'plugins.registered' => 'registeredPlugins',
            'plugins.uninstall' => 'uninstallPlugin',
            'plugins.deactivateInstalled' => 'deactivateInstalledPlugins',
            'events.begin' => 'beginEvent',
            'events.call' => 'callListener',
            'events.end' => 'endEvent',
            'events.script' => 'dispatchScript',
            'scripts.run' => 'runScript',
            'scripts.commandClass' => 'commandClass',
            'events.package' => 'dispatchPackageEvent',
            'events.installer' => 'dispatchInstallerEvent',
            'installers.installPath' => 'installPath',
            'installers.run' => 'runInstaller',
            'installers.handles' => 'installerHandles',
            'commands.run' => 'runCommand',
            'state.localPackages' => 'localPackages',
            'repo.reset' => 'resetLocalRepository',
            'repo.add' => 'addToLocalRepository',
            'plugins.register' => 'registerPlugin',
            'transaction.operations' => 'transactionOperations',
            'installer.begin' => 'beginInstall',
            'installer.end' => 'endInstall',
            'installer.switches' => 'installSwitches',
        ];
        NestedInstalls::connect($channel, \Closure::fromCallable([$host, 'composer']));
        PicoFactory::connect($channel);
        foreach ($methods as $name => $method) {
            // The parameters pass by reference, so beginEvent can drop a pool's dumps as it loads them.
            $channel->register($name, static function (&$params) use ($host, $method) {
                $params = is_array($params) ? $params : [];

                return NestedInstalls::within(static function () use ($host, $method, &$params) {
                    return $host->inSlot($params['composer'] ?? 0, static function () use ($host, $method, &$params) {
                        return $host->{$method}($params);
                    });
                });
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
        $this->applyEnvironment($params['env']);
        ProcessExecutor::setTimeout($params['timeout']);
        $event = isset($params['eventId']) ? $this->scripts()->event($params['eventId']) : $this->scriptEvent($params['event']);
        if (!$event instanceof PackageEvent) {
            $this->syncLocalRepository($params['event']['data']['localNames'] ?? null);
        }
        $code = $this->scripts()->runListener($event, $params['callable'], $params['event']['commandClass'] ?? null);

        return ['code' => $code, 'stopped' => $event->isPropagationStopped(), 'env' => getenv(), 'timeout' => ProcessExecutor::getTimeout()];
    }

    /**
     * Reports whether a script names a Symfony command, which Composer's Application runs as the script's
     * command, and describes it as doRun adds it: named after the script, with the script's description when
     * the class sets none.
     *
     * @param array{name: string, class: string, description: string} $params
     */
    private function commandClass(array $params): array
    {
        if (!$this->projectLoader) {
            $this->projectLoader = true;
            $composer = $this->composer();
            $generator = $composer->getAutoloadGenerator();
            $packageMap = $generator->buildPackageMap($composer->getInstallationManager(), $composer->getPackage(), []);
            $map = $generator->parseAutoloads($packageMap, $composer->getPackage());
            $vendorDir = $composer->getConfig()->get('vendor-dir');
            // The loader makes InstalledVersions include installed.php, so its checked data goes first.
            FilesystemRepository::primeInstalledVersionsForVendorDir($vendorDir);
            $generator->createLoader($map, $vendorDir)->register(false);
        }
        $class = $params['class'];
        if (!class_exists($class) || !is_subclass_of($class, SymfonyCommand::class)) {
            return ['command' => null];
        }
        $command = new $class($params['name']);
        if ($command->getDescription() === '') {
            $command->setDescription($params['description']);
        }

        return ['command' => $this->describeCommand($params['name'], $command)];
    }

    /** @return array<string, mixed> */
    private function describeCommand(string $name, SymfonyCommand $command): array
    {
        return [
            'name' => $name,
            'description' => $command->getDescription(),
            // PHP encodes a list with gaps in its keys as an object, which Go cannot decode.
            'aliases' => array_values($command->getAliases()),
            'hidden' => $command->isHidden(),
            'class' => get_class($command),
            'help' => $command->getHelp(),
            'usages' => array_values($command->getUsages()),
            'definition' => $this->describeDefinition($command->getNativeDefinition()),
        ];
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

    /** Builds the event Pico describes: a script, package, installer or plugin event. */
    private function scriptEvent(array &$data): Event
    {
        foreach ($data['refs'] ?? [] as $id => $package) {
            $this->refs[$id] = $this->loader->load($package);
        }
        $kind = $data['data']['kind'] ?? 'script';
        $dev = $data['dev'] ?? true;
        $data['data'] = $data['data'] ?? [];
        $plugin = $this->pluginEvent($data['name'], $kind, $data['data']);
        if ($plugin !== null) {
            return $plugin;
        }
        if ($kind === 'package') {
            $repository = $this->replaceLocalPackages($data['data']['local'] ?? []);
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

    /** Builds a plugin event, null for the script, package and installer events. */
    private function pluginEvent(string $name, string $kind, array &$data): ?Event
    {
        switch ($kind) {
            case 'plain':
                return new Event($name);
            case 'command':
                return new CommandEvent($name, $data['command'], $this->input($data['input']), $this->output);
            case 'preCommandRun':
                return new PreCommandRunEvent($name, $this->input($data['input']), $data['command']);
            case 'prePoolCreate':
                [$packages, $unacceptable] = $this->prePoolCreatePackages($data);
                $this->rememberPool(array_merge($packages, $unacceptable));
                $request = new Request();
                foreach ($data['requires'] ?? [] as $package => $constraint) {
                    $request->requireName($package, (new VersionParser())->parseConstraints($constraint));
                }

                return new PrePoolCreateEvent(
                    $name,
                    $this->composer()->getRepositoryManager()->getRepositories(),
                    $request,
                    $data['stabilities'] ?? [],
                    $data['stabilityFlags'] ?? [],
                    $data['rootAliases'] ?? [],
                    $data['rootReferences'] ?? [],
                    $packages,
                    $unacceptable
                );
            case 'preFileDownload':
                $context = $this->downloadContext($data);
                $this->downloadPackageDump = $context instanceof PackageInterface ? (new ArrayDumper())->dump($context) : null;
                $event = new PreFileDownloadEvent($name, $this->composer()->getLoop()->getHttpDownloader(), $data['url'], $data['type'], $context);
                if (isset($data['transportOptions'])) {
                    $event->setTransportOptions($data['transportOptions']);
                }

                return $event;
            case 'postFileDownload':
                $context = $this->downloadContext($data);
                if (is_array($context) && isset($data['response'])) {
                    $response = $data['response'];
                    $context = ['response' => new Response(['url' => $response['url']], $response['status'], $response['headers'], $response['body'])] + $context;
                }

                return new PostFileDownloadEvent($name, $data['fileName'] ?? null, $data['checksum'] ?? null, $data['url'], $data['type'], $context);
        }

        return null;
    }

    /** @return PackageInterface|array{repository: RepositoryInterface|null}|null */
    private function downloadContext(array $data)
    {
        if (isset($data['package'])) {
            return $this->package($data['package']);
        }
        if (!isset($data['repository'])) {
            return null;
        }
        foreach ($this->composer()->getRepositoryManager()->getRepositories() as $repository) {
            if ($repository instanceof ConfigurableRepositoryInterface && ($repository->getRepoConfig()['url'] ?? null) === $data['repository']) {
                return ['repository' => $repository];
            }
        }

        return ['repository' => null];
    }

    /**
     * The command's input, bound to its definition. Arguments are all optional here: Go validated them.
     *
     * @param array{arguments: list<array>, options: list<array>, interactive?: bool} $data
     */
    private function input(array $data): InputInterface
    {
        $definition = new InputDefinition();
        foreach ($data['arguments'] as $argument) {
            $mode = InputArgument::OPTIONAL | ($argument['array'] ? InputArgument::IS_ARRAY : 0);
            $definition->addArgument(new InputArgument($argument['name'], $mode, '', $argument['array'] && $argument['default'] === null ? [] : $argument['default']));
        }
        foreach ($data['options'] as $option) {
            if (!$option['acceptValue']) {
                $mode = InputOption::VALUE_NONE | ($option['negatable'] ? InputOption::VALUE_NEGATABLE : 0);
                $default = $option['negatable'] ? $option['default'] : null;
            } else {
                $mode = ($option['valueRequired'] ? InputOption::VALUE_REQUIRED : InputOption::VALUE_OPTIONAL) | ($option['array'] ? InputOption::VALUE_IS_ARRAY : 0);
                $default = $option['default'];
            }
            $definition->addOption(new InputOption($option['name'], $option['shortcut'] === '' ? null : $option['shortcut'], $mode, '', $default));
        }
        $input = new ArrayInput([], $definition);
        foreach ($data['arguments'] as $argument) {
            if (array_key_exists('value', $argument)) {
                $input->setArgument($argument['name'], $argument['value']);
            }
        }
        foreach ($data['options'] as $option) {
            if (array_key_exists('value', $option)) {
                $input->setOption($option['name'], $option['value']);
            }
        }
        $input->setInteractive($data['interactive'] ?? false);

        return $input;
    }

    /** @return array{arguments: array<string, mixed>, options: array<string, mixed>, interactive: bool} */
    private function inputValues(InputInterface $input): array
    {
        return ['arguments' => (object) $input->getArguments(), 'options' => (object) $input->getOptions(), 'interactive' => $input->isInteractive()];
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
     * Loads Composer's plugin API from the runtime Pico ships and builds the project's Composer object
     * from what Go loaded.
     *
     * @param array{runtime: string, project: array<string, mixed>, cwd: string, argv?: list<string>} $params
     */
    private function boot(array $params): array
    {
        require_once $params['runtime'].'/vendor/autoload.php';

        $input = new ArgvInput($params['argv'] ?? ['composer']);
        $input->setInteractive($params['interactive'] ?? false);
        $output = Factory::createOutput();
        $this->output = $output;
        if (isset($params['verbosity'])) {
            $output->setVerbosity($params['verbosity']);
        }
        if (isset($params['decorated'])) {
            $output->setDecorated($params['decorated']);
        }
        $this->io = new ConsoleIO($input, $output, new HelperSet([new QuestionHelper()]));
        // As in Composer, a PHP warning in a plugin or callback throws, and a deprecation prints as a notice.
        ErrorHandler::register($this->io);
        $this->loader = new ArrayLoader();

        chdir($params['cwd']);
        // Pico loaded the project already and showed its warnings, so the host builds it quietly.
        $verbosity = $output->getVerbosity();
        $output->setVerbosity(OutputInterface::VERBOSITY_QUIET);
        try {
            $composer = (new ComposerBuilder($this->channel, $this->io))->build($params['project'], function (PartialComposer $composer): EventDispatcher {
                return $this->scripts = new ScriptRunner($composer, $this->io, $this->channel);
            });
            // Plugins load later, through plugins.load, as Go decides.
            $composer->setPluginManager(new PicoPluginManager($this->io, $composer, $this->channel, null, true));
            ComposerBuilder::purgeUninstalled($composer);
        } finally {
            $output->setVerbosity($verbosity);
        }
        $this->defaultInstallers = ComposerState::installers($composer->getInstallationManager());
        $this->composer = $composer;

        return ['composer' => Composer::getVersion(), 'pluginApi' => \Composer\Plugin\PluginInterface::PLUGIN_API_VERSION];
    }

    /** Makes the in-memory local repository hold the packages Go has installed so far. */
    private function replaceLocalPackages(array $packages): InstalledRepositoryInterface
    {
        $repository = $this->composer()->getRepositoryManager()->getLocalRepository();
        foreach ($repository->getPackages() as $package) {
            $repository->removePackage($package);
        }
        foreach ($packages as $data) {
            // Like the installed.json loader, a branch alias joins its package, which addPackage would skip once shared.
            $package = isset($data['ref']) ? $this->loaded($data['ref']) : $this->package($data);
            if ($package instanceof AliasPackage) {
                $repository->addPackage($package->getAliasOf());
            }
            $repository->addPackage($package);
        }

        return $repository;
    }

    /**
     * Gives a script event the installed repository Go holds: installed.json reloaded, then only the named
     * packages, in Go's order, as Composer's in-memory repository is after an install appends packages or
     * forgets one whose folder is gone. Without names, installed.json as it is.
     */
    private function syncLocalRepository(?array $names): void
    {
        $repository = $this->composer()->getRepositoryManager()->getLocalRepository();
        $repository->reload();
        if ($names === null) {
            return;
        }
        $byName = [];
        foreach ($repository->getPackages() as $package) {
            $byName[$package->getName()][] = $package;
            $repository->removePackage($package);
        }
        foreach ($names as $name) {
            // A branch alias follows its package, as the installed.json loader adds them.
            foreach ($byName[$name] ?? [] as $package) {
                $repository->addPackage($package);
            }
        }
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

    /**
     * Records a package Pico has put on disk, as an installer does before post-package-install.
     *
     * @param array{package: array} $params
     */
    private function addToLocalRepository(array $params): array
    {
        $this->composer()->getRepositoryManager()->getLocalRepository()->addPackage($this->package($params['package']));

        return $this->localPackages();
    }

    /**
     * Activates one plugin package right after Pico installs it, as Composer's PluginInstaller does.
     *
     * @param array{package: array, argv?: list<string>} $params
     */
    private function registerPlugin(array $params): array
    {
        $data = $params['package'];
        if (isset($params['local'])) {
            $this->replaceLocalPackages($params['local']);
        }
        $package = $this->composer()->getRepositoryManager()->getLocalRepository()->findPackage($data['name'], '*') ?? $this->package($data);
        $this->application()->activatePlugins(new ArgvInput($params['argv'] ?? ['composer', 'install']), function () use ($package): void {
            $this->composer()->getPluginManager()->registerPackage($package, true);
        });

        return $this->pluginState();
    }

    /** @return list<string> */
    private function registeredPlugins(array $params): array
    {
        return $this->composer()->getPluginManager()->getRegisteredPlugins();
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
     * Loads the installed plugins as Factory::createComposer does, then dispatches init. Plugins
     * activate inside an Application method that takes an ArgvInput, because plugins such as
     * symfony/flex look for that frame on the call stack to register their commands.
     *
     * @param array{argv?: list<string>, disable?: bool|string, global?: bool, installed?: bool} $params
     */
    private function loadPlugins(array $params): array
    {
        $composer = $this->composer();
        $this->application = new BridgeApplication($composer, $this->io, $this->channel);
        $input = new ArgvInput($params['argv'] ?? ['composer', 'install']);
        $disable = $params['disable'] ?? false;
        $this->application->activatePlugins($input, function () use ($composer, $disable, $params): void {
            $globalComposer = null;
            if (!($params['global'] ?? false)) {
                $globalComposer = $this->globalComposer($disable);
            }
            $manager = new PicoPluginManager($this->io, $composer, $this->channel, $globalComposer, $disable);
            $composer->setPluginManager($manager);
            if ($params['global'] ?? false) {
                $manager->setRunningInGlobalDir(true);
            }
            if ($params['installed'] ?? true) {
                $manager->loadInstalledPlugins();
            }
        });
        if ($params['installed'] ?? true) {
            $init = new Event(PluginEvents::INIT);
            $composer->getEventDispatcher()->dispatch($init->getName(), $init);
        }

        $commands = [];
        foreach ($composer->getPluginManager()->getPluginCapabilities(CommandProvider::class, ['composer' => $composer, 'io' => $this->io]) as $provider) {
            foreach ($provider->getCommands() as $command) {
                $this->application->addPluginCommand($command);
                $commands[] = $command->getName();
            }
        }

        $described = [];
        foreach (array_unique(array_merge($commands, $this->application->commandsAddedByPlugins())) as $name) {
            $described[] = $this->describeCommand($name, $this->application->get($name));
        }

        return ['commands' => $described] + $this->pluginState();
    }

    /** Factory::createGlobalComposer, from the global project Go loads: the plugin manager loads global plugins. */
    private function globalComposer($disable): ?PartialComposer
    {
        if ($disable === true || $disable === 'global') {
            return null;
        }

        return PicoFactory::globalComposer($this->io, $this->composer()->getConfig(), true, true);
    }

    /**
     * The events the plugins listen to and the changes they made since the last report.
     *
     * @return array{listening: list<string>, changes: list<array<string, mixed>>}
     */
    private function pluginState(): array
    {
        $manager = $this->composer()->getPluginManager();

        return [
            'listening' => $this->scripts()->listenedEvents(),
            'changes' => $manager instanceof PicoPluginManager ? $manager->takeChanges() : [],
        ];
    }

    /** @param array{package: array} $params */
    private function deactivatePlugin(array $params): array
    {
        $this->composer()->getPluginManager()->deactivatePackage($this->package($params['package']));

        return $this->pluginState();
    }

    /**
     * Starts the Composer\Installer that stands for the install Go runs.
     *
     * @param array{settings: array<string, mixed>} $params
     */
    private function beginInstall(array $params): array
    {
        NestedInstalls::begin($this->io, $this->composer(), $params['settings']);

        return [];
    }

    /** @return array{audit: bool, suggest: bool} */
    private function installSwitches(): array
    {
        return NestedInstalls::switches();
    }

    private function endInstall(): array
    {
        NestedInstalls::end();

        return [];
    }

    /** Deactivates every loaded plugin before require or remove load the project again. */
    private function deactivateInstalledPlugins(): array
    {
        $this->composer()->getPluginManager()->deactivateInstalledPlugins();

        return $this->pluginState();
    }

    /** @param array{package: array} $params */
    private function uninstallPlugin(array $params): array
    {
        $this->composer()->getPluginManager()->uninstallPackage($this->package($params['package']));

        return $this->pluginState();
    }

    /**
     * Starts a dispatch Go runs: the event Go describes, or one PHP dispatched, and its plugin listeners.
     *
     * @param array{eventId?: int, event?: array} $params
     */
    private function beginEvent(array &$params): array
    {
        $id = $params['eventId'] ?? $this->scripts()->registerEvent($this->scriptEvent($params['event']));
        // Script events follow writes to installed.json, which listeners such as pest-plugin read back.
        if ($this->scripts()->event($id) instanceof ScriptEvent) {
            $this->syncLocalRepository($params['event']['data']['localNames'] ?? null);
        }

        return ['id' => $id, 'listeners' => $this->scripts()->beginEvent($id)];
    }

    /** @param array{id: int, index: int} $params */
    private function callListener(array $params): array
    {
        return $this->scripts()->callListener($params['id'], $params['index']) + $this->pluginState();
    }

    /**
     * Ends a dispatch and returns what the event's setters changed, for Go to apply.
     *
     * @param array{id: int} $params
     */
    private function endEvent(array $params): array
    {
        $event = $this->scripts()->endEvent($params['id']);
        $result = [];
        if ($event instanceof PrePoolCreateEvent) {
            $result['packages'] = $this->poolPackages($event->getPackages());
            $result['unacceptable'] = $this->poolPackages($event->getUnacceptableFixedPackages());
            // The pool is the largest thing the host builds, and nothing reads it once Go has the result.
            $this->poolIndexes = $this->poolStates = [];
            unset($event);
            gc_mem_caches();
        } elseif ($event instanceof PreFileDownloadEvent) {
            $result['url'] = $event->getProcessedUrl();
            $result['cacheKey'] = $event->getCustomCacheKey();
            $result['transportOptions'] = $event->getTransportOptions();
            $result += $this->downloadPackageChanges($event->getContext());
        } elseif ($event instanceof CommandEvent || $event instanceof PreCommandRunEvent) {
            $result['input'] = $this->inputValues($event->getInput());
        }

        return ['result' => (object) $result] + $this->pluginState();
    }

    /**
     * What pre-file-download listeners changed on the package being downloaded: its transport options, which
     * Composer downloads it with, or anything else, which Go cannot apply.
     *
     * @param mixed $context
     * @return array{packageTransportOptions?: array, packageChanged?: true}
     */
    private function downloadPackageChanges($context): array
    {
        $before = $this->downloadPackageDump;
        $this->downloadPackageDump = null;
        if ($before === null || !$context instanceof PackageInterface) {
            return [];
        }
        $after = (new ArrayDumper())->dump($context);
        $result = [];
        if (($after['transport-options'] ?? []) !== ($before['transport-options'] ?? [])) {
            $result['packageTransportOptions'] = (object) ($after['transport-options'] ?? []);
        }
        unset($before['transport-options'], $after['transport-options']);
        if ($after !== $before) {
            $result['packageChanged'] = true;
        }

        return $result;
    }

    /**
     * Records the packages Go sent with pre-pool-create, so poolPackages can tell Go which ones are its own:
     * Go finds them by their place in this list, and gets a dump back for one a listener edited.
     *
     * @param list<PackageInterface> $packages
     */
    private function rememberPool(array $packages): void
    {
        $this->poolIndexes = $this->poolStates = [];
        foreach ($packages as $index => $package) {
            $this->poolIndexes[spl_object_id($package)] = $index;
            // Composer parses the dates on first read, which listeners such as laravel/vet do.
            $package->getReleaseDate();
            if (method_exists($package, 'getPublishedDate')) {
                $package->getPublishedDate();
            }
            $this->poolStates[$index] = self::poolState($package);
        }
    }

    /**
     * Pool packages as Go knows them: the index of a package Go sent, the index and dump of one a listener edited,
     * or the dump of one a plugin made.
     *
     * @param array<PackageInterface> $packages
     * @return list<int|array>
     */
    private function poolPackages(array $packages): array
    {
        $dumper = new ArrayDumper();
        $result = [];
        foreach ($packages as $package) {
            $index = $this->poolIndexes[spl_object_id($package)] ?? null;
            $sent = $index !== null && $this->poolStates[$index] !== null && self::poolState($package) === $this->poolStates[$index];
            if ($sent) {
                $result[] = $index;
            } elseif ($index !== null) {
                // Go gives the edited package the repository of the one it sent, as Composer's object keeps its own.
                $result[] = ['of' => $index, 'dump' => $dumper->dump($package)];
            } else {
                $result[] = $dumper->dump($package);
            }
        }

        return $result;
    }

    /**
     * Hashes a package's properties and the objects in them, so an edit in place, such as a listener changing a
     * link's constraint or modifying the release date, changes the hash. A package or repository it points to
     * counts by identity: serializing it would copy it whole. Null when the package holds something serialize
     * refuses, such as a closure a listener put in its extra, which counts as a change.
     */
    private static function poolState(PackageInterface $package): ?string
    {
        static $algorithm = null;
        if ($algorithm === null) {
            $algorithm = in_array('xxh128', hash_algos(), true) ? 'xxh128' : 'md5';
        }
        $properties = (array) $package;
        foreach ($properties as $key => $value) {
            if ($value instanceof PackageInterface || $value instanceof RepositoryInterface) {
                $properties[$key] = spl_object_id($value);
            } elseif (is_array($value)) {
                foreach ($value as $link) {
                    if ($link instanceof Link) {
                        self::forgetConstraintCaches($link->getConstraint());
                    }
                }
            }
        }
        try {
            return hash($algorithm, serialize($properties), true);
        } catch (\Throwable $e) {
            return null;
        }
    }

    /**
     * Clears what constraints work out on first read, their bounds and string, so a listener that only reads a
     * constraint leaves the hash alone. The next read works them out again.
     */
    private static function forgetConstraintCaches(ConstraintInterface $constraint): void
    {
        static $single = null, $multi = null;
        if ($single === null) {
            $single = Closure::bind(static function (Constraint $constraint): void {
                $constraint->lowerBound = $constraint->upperBound = null;
            }, null, Constraint::class);
            $multi = Closure::bind(static function (MultiConstraint $constraint): array {
                $constraint->string = $constraint->lowerBound = $constraint->upperBound = null;

                return $constraint->constraints;
            }, null, MultiConstraint::class);
        }
        if ($constraint instanceof MultiConstraint) {
            foreach ($multi($constraint) as $inner) {
                self::forgetConstraintCaches($inner);
            }
        } elseif ($constraint instanceof Constraint) {
            $single($constraint);
        }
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

    /** Plugins' installers link binaries through Pico, so they come out as Pico's own installs do. */
    private function useBinaryInstaller(InstallationManager $manager): void
    {
        $config = $this->composer()->getConfig();
        $binaries = new PicoBinaryInstaller($this->io, rtrim($config->get('bin-dir'), '/'), $config->get('bin-compat'), $this->channel);
        $set = Closure::bind(static function (LibraryInstaller $installer) use ($binaries): void {
            $installer->binaryInstaller = $binaries;
        }, null, LibraryInstaller::class);
        foreach (ComposerState::installers($manager) as $installer) {
            if ($installer instanceof LibraryInstaller) {
                $set($installer);
            }
        }
    }

    /** @param array{type: string} $params whether an installer a plugin added handles the type */
    private function installerHandles(array $params): bool
    {
        try {
            $installer = $this->composer()->getInstallationManager()->getInstaller($params['type']);
        } catch (InvalidArgumentException $e) {
            return false;
        }

        return !in_array($installer, $this->defaultInstallers, true);
    }

    /**
     * Runs an operation through a plugin's installer, as InstallationManager does. Its file work comes
     * back to Pico through PicoDownloadManager.
     *
     * @param array{operation: array, local: list<array>} $params
     */
    private function runInstaller(array $params): array
    {
        $manager = $this->composer()->getInstallationManager();
        $this->useBinaryInstaller($manager);
        $repository = $this->replaceLocalPackages($params['local']);
        $operation = $this->operation($params['operation']);
        $package = $operation instanceof UpdateOperation ? $operation->getTargetPackage() : $operation->getPackage();
        $run = function () use ($manager, $repository, $operation): void {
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
        };
        $plugins = $this->composer()->getPluginManager();
        if ($plugins instanceof PicoPluginManager) {
            $plugins->recording($plugins->sourceOf($manager->getInstaller($package->getType())), $run);
        } else {
            $run();
        }

        return $this->pluginState();
    }

    /**
     * Runs a plugin command with the command line Pico got. --help shows the command's help, as
     * Symfony's Application does.
     *
     * @param array{name: string, args?: array<string, mixed>, argv?: list<string>} $params
     */
    private function runCommand(array $params): int
    {
        $application = $this->application();
        $command = $application->find($params['name']);
        if (!isset($params['argv'])) {
            return $command->run(new ArrayInput(['command' => $params['name']] + ($params['args'] ?? [])), Factory::createOutput());
        }
        $input = new ArgvInput($params['argv']);
        $input->setInteractive($this->io->isInteractive());
        if ($input->hasParameterOption(['--help', '-h'], true)) {
            $help = $application->find('help');
            $help->setCommand($command);

            return $help->run(new ArrayInput([]), $this->output);
        }
        if (!($params['project'] ?? true)) {
            return $application->runWithoutProject($command, function () use ($command, $input): int {
                return $command->run($input, $this->output);
            });
        }

        return $command->run($input, $this->output);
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
            case 'markAliasInstalled':
                return new MarkAliasInstalledOperation($this->package($operation['package']));
            case 'markAliasUninstalled':
                return new MarkAliasUninstalledOperation($this->package($operation['package']));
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

    /**
     * A command's own arguments and options, for Go to describe and parse the command as Composer does.
     *
     * @return array{arguments: list<array<string, mixed>>, options: list<array<string, mixed>>}
     */
    private function describeDefinition(InputDefinition $definition): array
    {
        $arguments = $options = [];
        foreach ($definition->getArguments() as $argument) {
            $arguments[] = [
                'name' => $argument->getName(),
                'required' => $argument->isRequired(),
                'array' => $argument->isArray(),
                'description' => $argument->getDescription(),
                'default' => $argument->getDefault(),
            ];
        }
        foreach ($definition->getOptions() as $option) {
            $options[] = [
                'name' => $option->getName(),
                'shortcut' => $option->getShortcut() ?? '',
                'acceptValue' => $option->acceptValue(),
                'valueRequired' => $option->isValueRequired(),
                'array' => $option->isArray(),
                'negatable' => method_exists($option, 'isNegatable') && $option->isNegatable(),
                'description' => $option->getDescription(),
                'default' => $option->getDefault(),
            ];
        }

        return ['arguments' => $arguments, 'options' => $options];
    }

    /**
     * The pool's packages and the rejected ones, as Composer's pool builder holds them: aliases over the
     * same objects the lists hold, and the root package Composer's installer adds.
     *
     * @param array{packages: list<array{list<int>, list<array>}>, unacceptable?: list<array>, aliases?: list<array{at: int, of: int, version: string, prettyVersion: string, rootAlias?: bool}>, rootAt?: int, rootAliasAt?: int} $data
     * @return array{list<PackageInterface>, list<PackageInterface>}
     */
    private function prePoolCreatePackages(array &$data): array
    {
        $packages = $this->poolPackageList($data['packages']);
        $count = count($packages);
        foreach ($data['unacceptable'] ?? [] as $i => $dump) {
            $packages[$count + $i] = $this->loader->load($dump);
        }
        $aliases = $data['aliases'] ?? [];
        $aliasPlaces = array_column($aliases, null, 'at');
        foreach ($packages as $place => $package) {
            // The loader aliases a dev version with a branch alias itself; Go sends the pool's aliases apart.
            if ($package instanceof AliasPackage && !isset($aliasPlaces[$place])) {
                $packages[$place] = $package->getAliasOf();
            }
        }
        foreach ($aliases as $alias) {
            $of = $packages[$alias['of']] ?? null;
            if ($of === null) {
                continue;
            }
            $package = $of instanceof CompletePackage
                ? new CompleteAliasPackage($of, $alias['version'], $alias['prettyVersion'])
                : new AliasPackage($of, $alias['version'], $alias['prettyVersion']);
            if ($alias['rootAlias'] ?? false) {
                $package->setRootPackageAlias(true);
            }
            $packages[$alias['at']] = $package;
        }
        $packages = $this->withRootPackage($packages, $data);

        return [array_slice($packages, 0, $count), array_slice($packages, $count)];
    }

    /**
     * The pool's packages from Go's groups, by place: each group lists its packages' places and their dumps,
     * the first in full and each later one as [keys it sets, keys it drops] from the one before.
     *
     * @param list<array{list<int>, list<array>}> $groups
     * @return array<int, PackageInterface>
     */
    private function poolPackageList(array &$groups): array
    {
        $packages = [];
        // Each group's dumps go once its packages exist, which keeps the host's peak a pool's size lower.
        foreach (array_keys($groups) as $group) {
            [$places, $versions] = $groups[$group];
            unset($groups[$group]);
            $data = [];
            foreach ($versions as $i => $version) {
                if ($i === 0) {
                    $data = $version;
                } else {
                    [$set, $dropped] = $version;
                    $data = array_merge($data, $set);
                    foreach ($dropped as $key) {
                        unset($data[$key]);
                    }
                }
                $packages[$places[$i]] = $this->loader->load($data);
            }
        }
        ksort($packages);

        return $packages;
    }

    /**
     * The pool with the root package Composer's installer adds: a clone of the root without its requires.
     *
     * @param list<PackageInterface> $packages
     * @param array{rootAt?: int, rootAliasAt?: int} $data
     * @return list<PackageInterface>
     */
    private function withRootPackage(array $packages, array $data): array
    {
        if (!isset($data['rootAt']) && !isset($data['rootAliasAt'])) {
            return $packages;
        }
        $root = clone $this->composer()->getPackage();
        $root->setRequires([]);
        $root->setDevRequires([]);
        if (isset($data['rootAt'])) {
            $packages[$data['rootAt']] = $root instanceof AliasPackage ? $root->getAliasOf() : $root;
        }
        if (isset($data['rootAliasAt']) && $root instanceof AliasPackage) {
            $packages[$data['rootAliasAt']] = $root;
        }

        return $packages;
    }

    /**
     * A package from its dump, or one Go sent by number: the package itself, as operations and
     * transactions hold it, or its alias.
     */
    private function package(array $data): PackageInterface
    {
        if (!isset($data['ref'])) {
            return $this->loader->load($data);
        }
        $loaded = $this->loaded($data['ref']);
        $package = $loaded instanceof AliasPackage ? $loaded->getAliasOf() : $loaded;
        if (!isset($data['alias'])) {
            return $package;
        }
        if ($loaded instanceof AliasPackage && $loaded->getVersion() === $data['alias']) {
            return $loaded;
        }
        $key = $data['ref'].' '.$data['alias'];
        if (!isset($this->aliases[$key])) {
            $alias = $package instanceof CompletePackage
                ? new CompleteAliasPackage($package, $data['alias'], $data['prettyAlias'])
                : new AliasPackage($package, $data['alias'], $data['prettyAlias']);
            $alias->setRootPackageAlias($data['rootAlias'] ?? false);
            $this->aliases[$key] = $alias;
        }

        return $this->aliases[$key];
    }

    /** The package Go sent by number, as the loader built it: an alias when it has a branch alias. */
    private function loaded(int $id): PackageInterface
    {
        if (!isset($this->refs[$id])) {
            throw new RuntimeException("Pico sent no package {$id}");
        }

        return $this->refs[$id];
    }

    /**
     * Runs $run with the Composer object of a slot in place of the host's own, so events and plugin calls
     * for an object a plugin's Factory call built reach that object.
     *
     * @return mixed
     */
    public function inSlot(int $slot, callable $run)
    {
        if ($slot === 0) {
            return $run();
        }
        $scripts = ScriptRunner::inSlot($slot);
        $slotComposer = $scripts->composer();
        [$composer, $previousScripts] = [$this->composer, $this->scripts];
        $this->scripts = $scripts;
        // A partial object has no plugins, and Composer's script events need a full one.
        if ($slotComposer instanceof Composer) {
            $this->composer = $slotComposer;
        }
        try {
            return $run();
        } finally {
            [$this->composer, $this->scripts] = [$composer, $previousScripts];
        }
    }

    private function composer(): Composer
    {
        if ($this->composer === null) {
            throw new RuntimeException('composer.boot has not run');
        }

        return $this->composer;
    }

    private function scripts(): ScriptRunner
    {
        if ($this->scripts === null) {
            throw new RuntimeException('composer.boot has not run');
        }

        return $this->scripts;
    }

    private function application(): BridgeApplication
    {
        if ($this->application === null) {
            throw new RuntimeException('plugins.load has not run');
        }

        return $this->application;
    }
}
