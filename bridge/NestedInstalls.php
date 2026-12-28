<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Advisory\AuditConfig;
use Composer\Composer;
use Composer\Config;
use Composer\Filter\PlatformRequirementFilter\IgnoreAllPlatformRequirementFilter;
use Composer\Filter\PlatformRequirementFilter\IgnoreNothingPlatformRequirementFilter;
use Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterFactory;
use Composer\Filter\PlatformRequirementFilter\PlatformRequirementFilterInterface;
use Composer\Installer;
use Composer\IO\IOInterface;
use Composer\Package\AliasPackage;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Policy\PolicyConfig;
use Composer\Repository\CompositeRepository;
use Composer\Repository\InstalledRepository;
use Composer\Repository\InstalledRepositoryInterface;
use Composer\Repository\RepositoryInterface;
use RuntimeException;
use SplObjectStorage;

/**
 * The install Go runs, as a Composer\Installer plugins find on the call stack, and the installs plugins
 * start themselves, which Go runs in a fresh project.
 */
final class NestedInstalls
{
    /** @var Channel|null */
    private static $channel;

    /** @var callable(): Composer|null the project's Composer */
    private static $composer;

    /** @var Installer|null the install Go runs now */
    private static $current;

    /** @var SplObjectStorage<PlatformRequirementFilterInterface, list<string>>|null the lists filters came from */
    private static $lists;

    /** @param callable(): Composer $composer */
    public static function connect(Channel $channel, callable $composer): void
    {
        self::$channel = $channel;
        self::$composer = $composer;
    }

    /**
     * Mirrors the install Go starts, with the settings its command gave it.
     *
     * @param array<string, mixed> $settings
     */
    public static function begin(IOInterface $io, Composer $composer, array $settings): void
    {
        $installer = Installer::create($io, $composer);
        $installer
            ->setDevMode((bool) $settings['devMode'])
            ->setDryRun((bool) $settings['dryRun'])
            ->setDownloadOnly((bool) $settings['downloadOnly'])
            ->setVerbose((bool) $settings['verbose'])
            ->setPreferSource((bool) $settings['preferSource'])
            ->setPreferDist((bool) $settings['preferDist'])
            ->setDumpAutoloader((bool) $settings['dumpAutoloader'])
            ->setOptimizeAutoloader((bool) $settings['optimizeAutoloader'])
            ->setClassMapAuthoritative((bool) $settings['classMapAuthoritative'])
            ->setApcuAutoloader((bool) $settings['apcuAutoloader'], $settings['apcuAutoloaderPrefix'])
            ->setStrictPsrAutoloader((bool) $settings['strictPsrAutoloader'])
            ->setRunScripts((bool) $settings['runScripts'])
            ->setUpdate((bool) $settings['update'])
            ->setInstall((bool) $settings['install'])
            ->setUpdateMirrors((bool) $settings['updateMirrors'])
            ->setUpdateAllowList($settings['updateAllowList'] ?? [])
            ->setUpdateAllowTransitiveDependencies((int) $settings['updateAllowTransitiveDependencies'])
            ->setPreferStable((bool) $settings['preferStable'])
            ->setPreferLowest((bool) $settings['preferLowest'])
            ->setMinimalUpdate((bool) $settings['minimalUpdate'])
            ->setAudit((bool) $settings['audit'])
            ->setErrorOnAudit((bool) $settings['errorOnAudit'])
            ->setAuditFormat((string) $settings['auditFormat'])
            ->setAuditConfig(new AuditConfig((bool) $settings['audit'], (string) $settings['auditFormat']))
            ->setPolicyConfig(self::policyConfig($composer->getConfig(), (string) $settings['policy']))
            ->setPlatformRequirementFilter(self::platformFilter($settings['ignorePlatformReqs']));
        self::$current = $installer;
    }

    /**
     * Reports which outputs of the install Go runs plugins left on: php-http/discovery turns off the audit,
     * and symfony/flex gives it a suggestions reporter that prints nothing.
     *
     * @return array{audit: bool, suggest: bool}
     */
    public static function switches(): array
    {
        if (self::$current === null) {
            return ['audit' => true, 'suggest' => true];
        }

        return ['audit' => (bool) self::$current->picoSettings()['audit'], 'suggest' => self::$current->picoSuggests()];
    }

    public static function end(): void
    {
        self::$current = null;
    }

    /**
     * Runs $callback inside the install Go runs, if any.
     *
     * @template T
     * @param callable(): T $callback
     * @return T
     */
    public static function within(callable $callback)
    {
        return self::$current !== null ? self::$current->picoWithin($callback) : $callback();
    }

    /**
     * PlatformRequirementFilterFactory::fromBoolOrList, remembering the list so Go gets it back.
     *
     * @param bool|list<string> $value
     */
    public static function platformFilter($value): PlatformRequirementFilterInterface
    {
        $filter = PlatformRequirementFilterFactory::fromBoolOrList($value);
        if (is_array($value)) {
            self::$lists = self::$lists ?? new SplObjectStorage();
            self::$lists[$filter] = array_values($value);
        }

        return $filter;
    }

    /**
     * Asks Go to run the install a plugin configured, and returns its exit code.
     *
     * @param array<string, mixed> $settings
     */
    public static function run(array $settings, PlatformRequirementFilterInterface $filter): int
    {
        if ($filter instanceof IgnoreAllPlatformRequirementFilter) {
            $settings['ignorePlatformReqs'] = true;
        } elseif ($filter instanceof IgnoreNothingPlatformRequirementFilter) {
            $settings['ignorePlatformReqs'] = false;
        } elseif (self::$lists !== null && self::$lists->contains($filter)) {
            $settings['ignorePlatformReqs'] = self::$lists[$filter];
        } else {
            throw new RuntimeException('Pico cannot run an install with the platform requirement filter '.get_class($filter).'.');
        }

        return (int) self::$channel->call('installer.run', $settings)['code'];
    }

    /**
     * The PolicyConfig the command builds from $config for $mode: as configured, or with blocking or
     * cooldown blocking turned off.
     */
    public static function policyConfig(Config $config, string $mode): PolicyConfig
    {
        $policy = PolicyConfig::fromConfig($config);
        if ($mode === 'noBlocking') {
            return $policy->withBlockingDisabled();
        }

        return $mode === 'noCooldown' ? $policy->withCooldownBlockingDisabled() : $policy;
    }

    /**
     * Names the variant of $config's policy that $policy equals, which Go builds again. Without one, the
     * install uses the config's policy, as Composer's Installer does.
     */
    public static function policyMode(?PolicyConfig $policy, Config $config): string
    {
        if ($policy === null) {
            return 'config';
        }
        foreach (['config', 'noBlocking', 'noCooldown'] as $mode) {
            if ($policy == self::policyConfig($config, $mode)) {
                return $mode;
            }
        }

        throw new RuntimeException('Pico cannot run an install with a policy configuration other than the config\'s, with blocking or cooldown blocking turned off.');
    }

    /**
     * The settings of $config when it is not the project's, which Go reads instead for this install.
     *
     * @return array<string, mixed>|null
     */
    public static function config(Config $config): ?array
    {
        return $config === (self::$composer)()->getConfig() ? null : $config->raw()['config'];
    }

    /**
     * Dumps a repository's packages in order. An alias names the place of the package it aliases, which a
     * hidden entry holds when the repository does not.
     *
     * @return array{installed: bool, packages: list<array<string, mixed>>}
     */
    public static function repository(RepositoryInterface $repository): array
    {
        $installed = false;
        foreach ($repository instanceof CompositeRepository ? $repository->getRepositories() : [$repository] as $repo) {
            $installed = $installed || $repo instanceof InstalledRepository || $repo instanceof InstalledRepositoryInterface;
        }
        $dumper = new ArrayDumper();
        $entries = [];
        $places = [];
        $aliases = [];
        foreach ($repository->getPackages() as $package) {
            if ($package instanceof AliasPackage) {
                $aliases[count($entries)] = $package;
                $entries[] = null;
                continue;
            }
            $places[spl_object_id($package)] = count($entries);
            $entries[] = ['dump' => $dumper->dump($package)];
        }
        foreach ($aliases as $at => $alias) {
            $of = $alias->getAliasOf();
            if (!isset($places[spl_object_id($of)])) {
                $places[spl_object_id($of)] = count($entries);
                $entries[] = ['dump' => $dumper->dump($of), 'hidden' => true];
            }
            $entries[$at] = ['aliasOf' => $places[spl_object_id($of)], 'version' => $alias->getVersion(), 'prettyVersion' => $alias->getPrettyVersion()];
        }

        return ['installed' => $installed, 'packages' => $entries];
    }
}
