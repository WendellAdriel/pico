<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Composer;
use Composer\EventDispatcher\Event;
use Composer\EventDispatcher\EventDispatcher;
use Composer\IO\IOInterface;
use Composer\Script\Event as ScriptEvent;
use Composer\Util\Platform;

/**
 * Runs one PHP script listener with Composer's own dispatcher code, for the dispatch Pico runs in Go.
 * Its messages go back to Pico, and events the listener dispatches itself are dispatched by Pico.
 */
final class ScriptRunner extends EventDispatcher
{
    /** @var Channel */
    private $channel;

    /** @var IOInterface */
    private $messages;

    /** @var string|null */
    private $listener;

    /** @var string|null */
    private $commandClass;

    public function __construct(Composer $composer, IOInterface $io, Channel $channel)
    {
        parent::__construct($composer, $io);
        $this->channel = $channel;
        $this->messages = new ForwardingIO($channel);
    }

    /** A command class runs whatever its name ends with when a script command names it. */
    public function runListener(Event $event, string $callable, ?string $commandClass = null): int
    {
        // A listener may dispatch an event whose PHP listener runs while this one waits.
        [$listener, $class] = [$this->listener, $this->commandClass];
        $this->listener = $callable;
        $this->commandClass = $commandClass;
        $io = $this->io;
        $this->io = $this->messages;
        // Pico already reported the dispatch.
        $debugEvents = Platform::getEnv('COMPOSER_DEBUG_EVENTS');
        Platform::clearEnv('COMPOSER_DEBUG_EVENTS');
        try {
            return $this->doDispatch($event);
        } finally {
            [$this->listener, $this->commandClass] = [$listener, $class];
            $this->io = $io;
            if ($debugEvents !== false) {
                Platform::putEnv('COMPOSER_DEBUG_EVENTS', $debugEvents);
            }
        }
    }

    /** The listener Pico asked for, once; later lookups come from the listener's own dispatches. */
    protected function getListeners(Event $event): array
    {
        if ($this->listener === null) {
            return parent::getListeners($event);
        }
        $listener = $this->listener;
        $this->listener = null;

        return [$listener];
    }

    protected function isCommandClass(string $callable): bool
    {
        return $callable === $this->commandClass || parent::isCommandClass($callable);
    }

    protected function executeEventPhpScript(string $className, string $methodName, Event $event)
    {
        $this->channel->call('scripts.started', ['event' => $event->getName(), 'callable' => $className.'::'.$methodName]);

        return $className::$methodName($event);
    }

    public function dispatch(?string $eventName, ?Event $event = null): int
    {
        if ($event === null) {
            return parent::dispatch($eventName, null);
        }
        $devMode = $event instanceof ScriptEvent ? $event->isDevMode() : true;

        return $this->dispatchToPico($event->getName(), $devMode, $event->getArguments(), $event->getFlags());
    }

    public function dispatchScript(string $eventName, bool $devMode = false, array $additionalArgs = [], array $flags = []): int
    {
        return $this->dispatchToPico($eventName, $devMode, $additionalArgs, $flags);
    }

    /**
     * @param array<int, mixed> $args
     * @param array<string, mixed> $flags
     */
    private function dispatchToPico(string $eventName, bool $devMode, array $args, array $flags): int
    {
        return (int) $this->channel->call('scripts.dispatch', [
            'name' => $eventName,
            'dev' => $devMode,
            'args' => array_values(array_map('strval', $args)),
            'aliasInput' => $flags['script-alias-input'] ?? null,
        ]);
    }
}
