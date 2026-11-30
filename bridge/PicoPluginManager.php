<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Composer;
use Composer\IO\IOInterface;
use Composer\Package\PackageInterface;
use Composer\PartialComposer;
use Composer\Plugin\PluginBlockedException;
use Composer\Plugin\PluginManager;

/**
 * Composer's PluginManager with two changes: Pico decides whether a plugin may run, prompting and
 * writing the answer itself, and each plugin's changes to the state Go holds are recorded for Go.
 */
final class PicoPluginManager extends PluginManager
{
    /** @var Channel */
    private $channel;

    /** @var Composer */
    private $picoComposer;

    /** @var list<array<string, mixed>> */
    private $changes = [];

    /** @var int */
    private $depth = 0;

    /** @var int */
    private $slot;

    /** @param bool|'local'|'global' $disablePlugins */
    public function __construct(IOInterface $io, Composer $composer, Channel $channel, ?PartialComposer $globalComposer = null, $disablePlugins = false, int $slot = 0)
    {
        parent::__construct($io, $composer, $globalComposer, $disablePlugins);
        $this->channel = $channel;
        $this->picoComposer = $composer;
        $this->slot = $slot;
    }

    public function isPluginAllowed(string $package, bool $isGlobalPlugin, bool $optional = false, bool $prompt = true): bool
    {
        $verdict = $this->channel->call('plugins.allowed', [
            'package' => $package, 'global' => $isGlobalPlugin, 'optional' => $optional, 'prompt' => $prompt, 'composer' => $this->slot,
        ]);
        if (isset($verdict['blocked'])) {
            throw new PluginBlockedException($verdict['blocked']);
        }

        return $verdict['allowed'] === true;
    }

    public function registerPackage(PackageInterface $package, bool $failOnMissingClasses = false, bool $isGlobalPlugin = false): void
    {
        $this->recording($package->getName(), function () use ($package, $failOnMissingClasses, $isGlobalPlugin): void {
            parent::registerPackage($package, $failOnMissingClasses, $isGlobalPlugin);
        });
    }

    public function deactivatePackage(PackageInterface $package): void
    {
        $this->recording($package->getName(), function () use ($package): void {
            parent::deactivatePackage($package);
        });
    }

    public function uninstallPackage(PackageInterface $package): void
    {
        $this->recording($package->getName(), function () use ($package): void {
            parent::uninstallPackage($package);
        });
    }

    /**
     * Runs $run and records what it changed, once for the outermost call.
     *
     * @param callable(): void $run
     */
    public function recording(string $plugin, callable $run): void
    {
        if ($this->depth > 0) {
            $run();

            return;
        }
        $before = ComposerState::capture($this->picoComposer);
        $this->depth++;
        try {
            $run();
        } finally {
            $this->depth--;
            $this->changes = array_merge($this->changes, $before->changes($this->picoComposer, $plugin));
        }
    }

    /**
     * The changes recorded since the last call.
     *
     * @return list<array<string, mixed>>
     */
    public function takeChanges(): array
    {
        $changes = $this->changes;
        $this->changes = [];

        return $changes;
    }

    /** The package that registered a plugin or installer object, or its class when no package did. */
    public function sourceOf(object $plugin): string
    {
        foreach ($this->getRegisteredPluginObjects() as $package => $objects) {
            if (in_array($plugin, $objects, true)) {
                return $package;
            }
        }

        return get_class($plugin);
    }

    /** @return array<string, list<object>> */
    private function getRegisteredPluginObjects(): array
    {
        $read = \Closure::bind(static function (PluginManager $manager): array {
            return $manager->registeredPlugins;
        }, null, PluginManager::class);

        return $read($this);
    }
}
