<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Closure;
use Composer\Composer;
use Composer\Config;
use Composer\Installer\InstallationManager;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\PackageInterface;
use Composer\Package\RootPackageInterface;
use Composer\Repository\ArrayRepository;
use Composer\Repository\ConfigurableRepositoryInterface;
use Composer\Repository\PackageRepository;
use Composer\Repository\RepositoryInterface;

/**
 * The parts of Composer's state that Go also holds. Plugins change them in place, so the host compares a
 * capture from before a plugin runs with one from after and sends Go what changed.
 */
final class ComposerState
{
    /** Root package fields Go applies. A change to any other field stops the command. */
    private const ROOT_FIELDS = [
        'require', 'require-dev', 'conflict', 'provide', 'replace', 'extra', 'autoload', 'autoload-dev', 'suggest',
        'stability-flags', 'references', 'aliases', 'prefer-stable', 'repositories',
    ];

    /** @var array<string, mixed> */
    private $config;

    /** @var list<RepositoryInterface> */
    private $repositories;

    /** @var list<object> */
    private $installers;

    /** @var array<string, mixed> */
    private $root;

    /** @var array<string, string> */
    private $objects;

    /** @var array<string, array<mixed>> the extra of each installed package, by name */
    private $installedExtra;

    private function __construct()
    {
    }

    public static function capture(Composer $composer): self
    {
        $state = new self();
        $state->config = self::rawConfig($composer->getConfig());
        $state->repositories = $composer->getRepositoryManager()->getRepositories();
        $state->installers = self::installers($composer->getInstallationManager());
        $state->root = self::root($composer->getPackage());
        $state->objects = self::objects($composer);
        $state->installedExtra = [];
        foreach ($composer->getRepositoryManager()->getLocalRepository()->getCanonicalPackages() as $package) {
            $state->installedExtra[$package->getName()] = $package->getExtra();
        }

        return $state;
    }

    /**
     * The root package as ArrayDumper writes it, plus the fields it leaves out that the root's setters change.
     *
     * @return array<string, mixed>
     */
    private static function root(RootPackageInterface $root): array
    {
        $data = (new ArrayDumper())->dump($root);
        // composer-merge-plugin puts repository objects next to the configurations composer.json gives.
        foreach ($data['repositories'] ?? [] as $key => $repository) {
            if ($repository instanceof RepositoryInterface) {
                $data['repositories'][$key] = self::repositoryConfig($repository);
            }
        }

        return $data + [
            'stability-flags' => $root->getStabilityFlags(),
            'references' => $root->getReferences(),
            'aliases' => $root->getAliases(),
            'prefer-stable' => $root->getPreferStable(),
        ];
    }

    /**
     * What changed since this capture, each change naming the plugin that made it.
     *
     * @return list<array<string, mixed>>
     */
    public function changes(Composer $composer, string $plugin): array
    {
        $after = self::capture($composer);
        $changes = [];
        foreach ($this->objects as $name => $id) {
            if ($after->objects[$name] !== $id) {
                $changes[] = ['kind' => 'unsupported', 'plugin' => $plugin, 'change' => "replaced the {$name}"];
            }
        }

        $config = [];
        foreach ($after->config['config'] as $key => $value) {
            if (!array_key_exists($key, $this->config['config']) || $this->config['config'][$key] !== $value) {
                $config[$key] = $value;
            }
        }
        foreach (array_keys($this->config['config']) as $key) {
            if (!array_key_exists($key, $after->config['config'])) {
                $changes[] = ['kind' => 'unsupported', 'plugin' => $plugin, 'change' => "removed the {$key} setting"];
            }
        }
        if ($config !== []) {
            $changes[] = ['kind' => 'config', 'plugin' => $plugin, 'config' => $config];
        }
        if ($after->config['repositories'] !== $this->config['repositories']) {
            $changes[] = ['kind' => 'unsupported', 'plugin' => $plugin, 'change' => 'changed the repositories setting'];
        }

        $changes = array_merge($changes, $this->repositoryChanges($after, $plugin));

        $added = [];
        foreach ($after->installers as $installer) {
            if (!in_array($installer, $this->installers, true)) {
                $added[] = get_class($installer);
            }
        }
        $removed = [];
        foreach ($this->installers as $installer) {
            if (in_array($installer, $after->installers, true)) {
                continue;
            }
            // Plugins remove their own installers on deactivate; Composer's built-in ones must stay.
            if (strpos(get_class($installer), 'Composer\\Installer\\') === 0) {
                $changes[] = ['kind' => 'unsupported', 'plugin' => $plugin, 'change' => 'removed the installer '.get_class($installer)];
                continue;
            }
            $removed[] = get_class($installer);
        }
        if ($added !== [] || $removed !== []) {
            $changes[] = ['kind' => 'installers', 'plugin' => $plugin, 'installers' => $added, 'removed' => $removed];
        }

        $root = [];
        foreach (array_unique(array_merge(array_keys($this->root), array_keys($after->root))) as $field) {
            $before = $this->root[$field] ?? null;
            $now = $after->root[$field] ?? null;
            if ($before === $now) {
                continue;
            }
            if (!in_array($field, self::ROOT_FIELDS, true)) {
                $changes[] = ['kind' => 'unsupported', 'plugin' => $plugin, 'change' => "changed the root package's {$field}"];
                continue;
            }
            $root[$field] = $now;
        }
        if ($root !== []) {
            $changes[] = ['kind' => 'root', 'plugin' => $plugin, 'root' => $root];
        }

        // composer-patches 1.x records the patches it applied in the installed package's extra.
        foreach ($after->installedExtra as $name => $extra) {
            if (array_key_exists($name, $this->installedExtra) && $this->installedExtra[$name] !== $extra) {
                $changes[] = ['kind' => 'installed-extra', 'plugin' => $plugin, 'package' => $name, 'extra' => $extra];
            }
        }

        return $changes;
    }

    /** @return list<array<string, mixed>> */
    private function repositoryChanges(self $after, string $plugin): array
    {
        $kept = array_values(array_filter($after->repositories, function (RepositoryInterface $repository): bool {
            return in_array($repository, $this->repositories, true);
        }));
        if ($kept !== $this->repositories) {
            return [['kind' => 'unsupported', 'plugin' => $plugin, 'change' => 'removed or reordered repositories']];
        }
        if (count($after->repositories) === count($this->repositories)) {
            return [];
        }

        $first = $this->repositories === [] ? null : $this->repositories[0];
        $prepended = [];
        $appended = [];
        $seenFirst = $first === null;
        foreach ($after->repositories as $repository) {
            if ($repository === $first) {
                $seenFirst = true;
                continue;
            }
            if (in_array($repository, $this->repositories, true)) {
                continue;
            }
            $config = self::repositoryConfig($repository);
            if ($config === null) {
                return [['kind' => 'unsupported', 'plugin' => $plugin, 'change' => 'added the repository '.get_class($repository).', which has no configuration Pico can load']];
            }
            if ($seenFirst) {
                $appended[] = $config;
            } else {
                $prepended[] = $config;
            }
        }

        return [['kind' => 'repositories', 'plugin' => $plugin, 'prepend' => $prepended, 'append' => $appended]];
    }

    /**
     * The configuration Go builds a repository from. A package repository keeps its packages privately,
     * and a plain array repository is described by its packages.
     *
     * @return array<string, mixed>|null
     */
    private static function repositoryConfig(RepositoryInterface $repository): ?array
    {
        if ($repository instanceof ConfigurableRepositoryInterface) {
            return $repository->getRepoConfig();
        }
        if (get_class($repository) === PackageRepository::class) {
            $read = Closure::bind(static function (PackageRepository $repository): array {
                return array_filter([
                    'type' => 'package',
                    'package' => $repository->config,
                    'security-advisories' => $repository->securityAdvisories,
                    'filter' => $repository->filter,
                ], static function ($value): bool {
                    return $value !== [];
                });
            }, null, PackageRepository::class);

            return $read($repository);
        }
        if (get_class($repository) === ArrayRepository::class) {
            $dumper = new ArrayDumper();

            return ['type' => 'package', 'package' => array_map(static function (PackageInterface $package) use ($dumper): array {
                return $dumper->dump($package);
            }, $repository->getPackages())];
        }

        return null;
    }

    /** @return array{config: array<string, mixed>, repositories: array<mixed>} */
    private static function rawConfig(Config $config): array
    {
        $read = Closure::bind(static function (Config $config): array {
            return ['config' => $config->config, 'repositories' => $config->repositories];
        }, null, Config::class);

        return $read($config);
    }

    /** @return list<object> */
    public static function installers(InstallationManager $manager): array
    {
        $read = Closure::bind(static function (InstallationManager $manager): array {
            return $manager->installers;
        }, null, InstallationManager::class);

        return array_values($read($manager));
    }

    /** @return array<string, string> the services Go replaces, by what a plugin would call them */
    private static function objects(Composer $composer): array
    {
        $id = static function ($object): string {
            return $object === null ? '' : spl_object_hash($object);
        };

        return [
            'config' => spl_object_hash($composer->getConfig()),
            'root package' => spl_object_hash($composer->getPackage()),
            'repository manager' => spl_object_hash($composer->getRepositoryManager()),
            'installation manager' => spl_object_hash($composer->getInstallationManager()),
            'download manager' => spl_object_hash($composer->getDownloadManager()),
            'event dispatcher' => spl_object_hash($composer->getEventDispatcher()),
            'locker' => $id($composer->getLocker()),
            'autoload generator' => $id($composer->getAutoloadGenerator()),
            'archive manager' => $id($composer->getArchiveManager()),
            'loop' => $id($composer->getLoop()),
        ];
    }
}
