<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Command\BaseCommand;
use Composer\Composer;
use Composer\Console\Application;
use Symfony\Component\Console\Command\Command;
use Symfony\Component\Console\Input\ArgvInput;

/** The Composer Application that plugin commands run in, always holding Pico's Composer instance. */
final class BridgeApplication extends Application
{
    /** @var Composer */
    private $picoComposer;

    /** @var list<string> */
    private $defaultCommands;

    public function __construct(Composer $picoComposer)
    {
        $this->picoComposer = $picoComposer;
        parent::__construct();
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
        return array_values(array_diff(array_keys($this->all()), $this->defaultCommands));
    }

    public function getComposer(bool $required = true, ?bool $disablePlugins = null, ?bool $disableScripts = null): Composer
    {
        return $this->picoComposer;
    }
}
