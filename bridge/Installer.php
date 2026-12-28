<?php

declare(strict_types=1);

namespace Composer;

use Composer\Autoload\AutoloadGenerator;
use Composer\Downloader\DownloadManager;
use Composer\EventDispatcher\EventDispatcher;
use Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterFactory;
use Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterInterface;
use Composer\Installer\InstallationManager;
use Composer\Installer\SuggestedPackagesReporter;
use Composer\IO\IOInterface;
use Composer\IO\NullIO;
use Composer\Package\Locker;
use Composer\Package\RootPackageInterface;
use Composer\Repository\RepositoryInterface;
use Composer\Repository\RepositoryManager;
use Pico\Bridge\NestedInstalls;

/**
 * Composer 2.11.4's Installer with its settings and setters, for plugins that create, clone or find one on
 * the call stack. Go runs the install: run() hands these settings to Pico, which installs the project again.
 */
class Installer
{
    public const ERROR_NONE = 0;
    public const ERROR_GENERIC_FAILURE = 1;
    public const ERROR_NO_LOCK_FILE_FOR_PARTIAL_UPDATE = 3;
    public const ERROR_LOCK_FILE_INVALID = 4;
    public const ERROR_DEPENDENCY_RESOLUTION_FAILED = 2;
    public const ERROR_AUDIT_FAILED = 5;
    public const ERROR_PSR_AUTOLOAD_VIOLATION = 6;
    public const ERROR_TRANSPORT_EXCEPTION = 100;

    protected $io;
    protected $config;
    protected $package;
    protected $fixedRootPackage;
    protected $downloadManager;
    protected $repositoryManager;
    protected $locker;
    protected $installationManager;
    protected $eventDispatcher;
    protected $autoloadGenerator;

    protected $preferSource = false;
    protected $preferDist = false;
    protected $optimizeAutoloader = false;
    protected $classMapAuthoritative = false;
    protected $strictPsrAutoloader = false;
    protected $apcuAutoloader = false;
    protected $apcuAutoloaderPrefix = null;
    protected $devMode = false;
    protected $dryRun = false;
    protected $downloadOnly = false;
    protected $verbose = false;
    protected $update = false;
    protected $install = true;
    protected $dumpAutoloader = true;
    protected $runScripts = true;
    protected $preferStable = false;
    protected $preferLowest = false;
    protected $minimalUpdate = false;
    protected $writeLock;
    protected $executeOperations = true;
    protected $audit = true;
    protected $errorOnAudit = false;
    protected $auditFormat = 'summary';
    private $auditConfig = null;
    private $policyConfig = null;
    private $ignoredTypes = ['php-ext', 'php-ext-zend'];
    private $allowedTypes = null;

    protected $updateMirrors = false;
    protected $updateAllowList = null;
    protected $updateAllowTransitiveDependencies = 0;
    protected $suggestedPackagesReporter;
    protected $platformRequirementFilter;
    protected $additionalFixedRepository;
    protected $temporaryConstraints = [];
    protected $lockTransaction = null;

    /** @var bool whether a plugin called disablePlugins(), so plugins this install adds stay off */
    private $picoPluginsDisabled = false;

    public function __construct(IOInterface $io, Config $config, RootPackageInterface $package, DownloadManager $downloadManager, RepositoryManager $repositoryManager, Locker $locker, InstallationManager $installationManager, EventDispatcher $eventDispatcher, AutoloadGenerator $autoloadGenerator)
    {
        $this->io = $io;
        $this->config = $config;
        $this->package = $package;
        $this->downloadManager = $downloadManager;
        $this->repositoryManager = $repositoryManager;
        $this->locker = $locker;
        $this->installationManager = $installationManager;
        $this->eventDispatcher = $eventDispatcher;
        $this->autoloadGenerator = $autoloadGenerator;
        $this->suggestedPackagesReporter = new SuggestedPackagesReporter($this->io);
        $this->platformRequirementFilter = PlatformRequirementFilterFactory::ignoreNothing();

        $this->writeLock = $config->get('lock');
    }

    public function run(): int
    {
        $constraints = [];
        foreach ($this->temporaryConstraints as $name => $constraint) {
            $constraints[$name] = $constraint->getPrettyString();
        }
        $settings = $this->picoSettings() + [
            'temporaryConstraints' => $constraints,
            'ignoredTypes' => array_values($this->ignoredTypes),
            'allowedTypes' => $this->allowedTypes !== null ? array_values($this->allowedTypes) : null,
            'additionalFixedRepository' => $this->additionalFixedRepository !== null ? NestedInstalls::repository($this->additionalFixedRepository) : null,
            'policy' => NestedInstalls::policyMode($this->policyConfig, $this->config),
            'config' => NestedInstalls::config($this->config),
            'pluginsDisabled' => $this->picoPluginsDisabled,
        ];

        $code = NestedInstalls::run($settings, $this->platformRequirementFilter);
        // Composer's run updates the repository the plugin passed in, which it reads afterwards.
        $this->repositoryManager->getLocalRepository()->reload();

        return $code;
    }

    /**
     * The settings Go applies, by property name.
     *
     * @return array<string, mixed>
     */
    public function picoSettings(): array
    {
        $settings = [];
        foreach (['preferSource', 'preferDist', 'optimizeAutoloader', 'classMapAuthoritative', 'strictPsrAutoloader',
            'apcuAutoloader', 'apcuAutoloaderPrefix', 'devMode', 'dryRun', 'downloadOnly', 'verbose', 'update', 'install',
            'dumpAutoloader', 'runScripts', 'preferStable', 'preferLowest', 'minimalUpdate', 'writeLock', 'executeOperations',
            'audit', 'errorOnAudit', 'auditFormat', 'updateMirrors', 'updateAllowList', 'updateAllowTransitiveDependencies'] as $name) {
            $settings[$name] = $this->{$name};
        }
        if ($this->auditConfig !== null) {
            $settings['audit'] = $this->auditConfig->audit;
            $settings['auditFormat'] = $this->auditConfig->auditFormat;
        }

        return $settings;
    }

    /** Reports whether the suggestions reporter prints, which it does not when a plugin gave it a NullIO. */
    public function picoSuggests(): bool
    {
        $io = \Closure::bind(static function (SuggestedPackagesReporter $reporter) {
            return $reporter->io;
        }, null, SuggestedPackagesReporter::class)($this->suggestedPackagesReporter);

        return !$io instanceof NullIO;
    }

    public static function create(IOInterface $io, Composer $composer): self
    {
        return new static(
            $io,
            $composer->getConfig(),
            $composer->getPackage(),
            $composer->getDownloadManager(),
            $composer->getRepositoryManager(),
            $composer->getLocker(),
            $composer->getInstallationManager(),
            $composer->getEventDispatcher(),
            $composer->getAutoloadGenerator()
        );
    }

    public function setIgnoredTypes(array $types): self
    {
        $this->ignoredTypes = $types;

        return $this;
    }

    public function setAllowedTypes(?array $types): self
    {
        $this->allowedTypes = $types;

        return $this;
    }

    public function setAdditionalFixedRepository(RepositoryInterface $additionalFixedRepository): self
    {
        $this->additionalFixedRepository = $additionalFixedRepository;

        return $this;
    }

    public function setTemporaryConstraints(array $constraints): self
    {
        $this->temporaryConstraints = $constraints;

        return $this;
    }

    public function setDryRun(bool $dryRun = true): self
    {
        $this->dryRun = $dryRun;

        return $this;
    }

    public function isDryRun(): bool
    {
        return $this->dryRun;
    }

    public function setDownloadOnly(bool $downloadOnly = true): self
    {
        $this->downloadOnly = $downloadOnly;

        return $this;
    }

    public function setPreferSource(bool $preferSource = true): self
    {
        $this->preferSource = $preferSource;

        return $this;
    }

    public function setPreferDist(bool $preferDist = true): self
    {
        $this->preferDist = $preferDist;

        return $this;
    }

    public function setOptimizeAutoloader(bool $optimizeAutoloader): self
    {
        $this->optimizeAutoloader = $optimizeAutoloader;
        if (!$this->optimizeAutoloader) {
            $this->setClassMapAuthoritative(false);
        }

        return $this;
    }

    public function setClassMapAuthoritative(bool $classMapAuthoritative): self
    {
        $this->classMapAuthoritative = $classMapAuthoritative;
        if ($this->classMapAuthoritative) {
            $this->setOptimizeAutoloader(true);
        }

        return $this;
    }

    public function setApcuAutoloader(bool $apcuAutoloader, ?string $apcuAutoloaderPrefix = null): self
    {
        $this->apcuAutoloader = $apcuAutoloader;
        $this->apcuAutoloaderPrefix = $apcuAutoloaderPrefix;

        return $this;
    }

    public function setStrictPsrAutoloader(bool $strictPsr): self
    {
        $this->strictPsrAutoloader = $strictPsr;

        return $this;
    }

    public function setUpdate(bool $update): self
    {
        $this->update = $update;

        return $this;
    }

    public function setInstall(bool $install): self
    {
        $this->install = $install;

        return $this;
    }

    public function setDevMode(bool $devMode = true): self
    {
        $this->devMode = $devMode;

        return $this;
    }

    public function setDumpAutoloader(bool $dumpAutoloader = true): self
    {
        $this->dumpAutoloader = $dumpAutoloader;

        return $this;
    }

    public function setRunScripts(bool $runScripts = true): self
    {
        $this->runScripts = $runScripts;

        return $this;
    }

    public function setConfig(Config $config): self
    {
        $this->config = $config;

        return $this;
    }

    public function setVerbose(bool $verbose = true): self
    {
        $this->verbose = $verbose;

        return $this;
    }

    public function isVerbose(): bool
    {
        return $this->verbose;
    }

    public function setIgnorePlatformRequirements($ignorePlatformReqs): self
    {
        trigger_error('Installer::setIgnorePlatformRequirements is deprecated since Composer 2.2, use setPlatformRequirementFilter instead.', E_USER_DEPRECATED);

        return $this->setPlatformRequirementFilter(NestedInstalls::platformFilter($ignorePlatformReqs));
    }

    public function setPlatformRequirementFilter(PlatformRequirementFilterInterface $platformRequirementFilter): self
    {
        $this->platformRequirementFilter = $platformRequirementFilter;

        return $this;
    }

    public function setUpdateMirrors(bool $updateMirrors): self
    {
        $this->updateMirrors = $updateMirrors;

        return $this;
    }

    public function setUpdateAllowList(array $packages): self
    {
        if (count($packages) === 0) {
            $this->updateAllowList = null;
        } else {
            $this->updateAllowList = array_values(array_unique(array_map('strtolower', $packages)));
        }

        return $this;
    }

    public function setUpdateAllowTransitiveDependencies(int $updateAllowTransitiveDependencies): self
    {
        if (!in_array($updateAllowTransitiveDependencies, [0, 1, 2], true)) {
            throw new \RuntimeException('Invalid value for updateAllowTransitiveDependencies supplied');
        }
        $this->updateAllowTransitiveDependencies = $updateAllowTransitiveDependencies;

        return $this;
    }

    public function setPreferStable(bool $preferStable = true): self
    {
        $this->preferStable = $preferStable;

        return $this;
    }

    public function setPreferLowest(bool $preferLowest = true): self
    {
        $this->preferLowest = $preferLowest;

        return $this;
    }

    public function setMinimalUpdate(bool $minimalUpdate = true): self
    {
        $this->minimalUpdate = $minimalUpdate;

        return $this;
    }

    public function setWriteLock(bool $writeLock = true): self
    {
        $this->writeLock = $writeLock;

        return $this;
    }

    public function setExecuteOperations(bool $executeOperations = true): self
    {
        $this->executeOperations = $executeOperations;

        return $this;
    }

    public function setAudit(bool $audit): self
    {
        $this->audit = $audit;
        $this->auditConfig = null;

        return $this;
    }

    public function setErrorOnAudit(bool $errorOnAudit): self
    {
        $this->errorOnAudit = $errorOnAudit;

        return $this;
    }

    public function setAuditFormat(string $auditFormat): self
    {
        $this->auditFormat = $auditFormat;
        $this->auditConfig = null;

        return $this;
    }

    public function setAuditConfig($auditConfig): self
    {
        $this->auditConfig = $auditConfig;

        return $this;
    }

    public function setPolicyConfig($policyConfig): self
    {
        $this->policyConfig = $policyConfig;

        return $this;
    }

    public function disablePlugins(): self
    {
        $this->installationManager->disablePlugins();
        $this->picoPluginsDisabled = true;

        return $this;
    }

    public function setSuggestedPackagesReporter(SuggestedPackagesReporter $suggestedPackagesReporter): self
    {
        $this->suggestedPackagesReporter = $suggestedPackagesReporter;

        return $this;
    }

    public function getLockTransaction()
    {
        return $this->lockTransaction;
    }

    /**
     * Calls $callback with this installer on the call stack, where plugins such as symfony/flex and
     * php-http/discovery look for the install in progress.
     *
     * @template T
     * @param callable(): T $callback
     * @return T
     */
    public function picoWithin(callable $callback)
    {
        return $callback();
    }
}
