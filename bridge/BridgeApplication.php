<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Command\BaseCommand;
use Composer\Composer;
use Composer\Console\Application;
use Composer\IO\IOInterface;
use Symfony\Component\Console\Command\Command;
use Symfony\Component\Console\Input\ArgvInput;

/** The Composer Application that plugin commands run in, always holding Pico's Composer instance. */
final class BridgeApplication extends Application
{
    /** @var Composer */
    private $picoComposer;

    /** @var list<string> */
    private $defaultCommands;

    /** @var bool */
    private $withoutProject = false;

    /** @var Channel */
    private $channel;

    public function __construct(Composer $picoComposer, IOInterface $io, Channel $channel)
    {
        $this->picoComposer = $picoComposer;
        $this->channel = $channel;
        parent::__construct();
        // Plugin commands write through the Application's IO, which Composer's run would set.
        $this->io = $io;
        $this->setAutoExit(false);
        $this->defaultCommands = array_keys($this->all());
    }

    /**
     * Runs $load with this Application and $input on the call stack, as Composer's own run does.
     *
     * @param callable(): void $load
     */
    public function activatePlugins(ArgvInput $input, callable $load): void
    {
        $load();
    }

    public function addPluginCommand(Command $command): void
    {
        if ($command instanceof BaseCommand) {
            $command->setComposer($this->picoComposer);
        }
        $this->add($command);
    }

    /** @return list<string> commands that plugins registered on this Application directly */
    public function commandsAddedByPlugins(): array
    {
        $names = [];
        foreach ($this->all() as $name => $command) {
            // all() also lists each command under its aliases.
            if ($name === $command->getName() && !in_array($name, $this->defaultCommands, true)) {
                $names[] = $name;
            }
        }

        return $names;
    }

    /**
     * Runs $command as Composer does outside any project: its initialize dispatches pre-command-run on the
     * global Composer, and requiring the project's Composer after that fails.
     */
    public function runWithoutProject(Command $command, callable $run): int
    {
        $dispatcher = $this->picoComposer->getEventDispatcher();
        if (!$dispatcher instanceof ScriptRunner) {
            return $run();
        }
        $dispatcher->afterPreCommandRun(function () use ($command): void {
            if ($command instanceof BaseCommand) {
                $command->resetComposer();
            }
            $this->withoutProject = true;
        });
        try {
            return $run();
        } finally {
            $dispatcher->afterPreCommandRun(null);
            $this->withoutProject = false;
        }
    }

    public function getComposer(bool $required = true, ?bool $disablePlugins = null, ?bool $disableScripts = null): ?Composer
    {
        if (!$this->withoutProject) {
            return $this->picoComposer;
        }
        if ($required) {
            // Composer exits here, so no finally block or catch runs; Go prints the composer.json error.
            $this->channel->call('project.missing');
            exit(1);
        }

        return null;
    }
}
