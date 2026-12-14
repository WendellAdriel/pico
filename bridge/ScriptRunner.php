<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Closure;
use Composer\Autoload\ClassLoader;
use Composer\Composer;
use Composer\PartialComposer;
use Composer\EventDispatcher\Event;
use Composer\EventDispatcher\EventDispatcher;
use Composer\Installer\InstallerEvent;
use Composer\Installer\PackageEvent;
use Composer\IO\IOInterface;
use Composer\Plugin\PluginEvents;
use Composer\Script\Event as ScriptEvent;
use Composer\Util\Platform;
use RuntimeException;

/**
 * Composer's event dispatcher for a dispatch that Go runs. Go merges the plugin listeners this class
 * reports with the root package's scripts and calls each one back, so listener order and
 * stopPropagation follow Composer while Go runs the scripts. Events dispatched in PHP go to Go too.
 */
final class ScriptRunner extends EventDispatcher
{
    /** @var Channel */
    private $channel;

    /** @var (callable(): void)|null */
    private $afterPreCommandRun;

    /** @var IOInterface */
    private $messages;

    /** @var string|null */
    private $listener;

    /** @var string|null */
    private $commandClass;

    /** @var int */
    private $nextEvent = 0;

    /** @var array<int, array{event: Event, listeners: list<callable>, autoloaders: array<mixed>}> */
    private $events = [];

    /** @var int the Composer object Go dispatches for: 0 for the host's own, else one a plugin's Factory call built */
    private $slot;

    /** @var array<int, self> */
    private static $slots = [];

    public function __construct(PartialComposer $composer, IOInterface $io, Channel $channel, int $slot = 0)
    {
        parent::__construct($composer, $io);
        $this->channel = $channel;
        $this->messages = new ForwardingIO($channel);
        $this->slot = $slot;
        if ($slot > 0) {
            self::$slots[$slot] = $this;
        }
    }

    /** The dispatcher of a Composer object a plugin's Factory call built. */
    public static function inSlot(int $slot): self
    {
        if (!isset(self::$slots[$slot])) {
            throw new RuntimeException("Unknown Composer object {$slot}");
        }

        return self::$slots[$slot];
    }

    public function composer(): PartialComposer
    {
        return $this->composer;
    }

    /** Keeps an event object for the dispatch Go runs, so every listener sees the same object. */
    public function registerEvent(Event $event): int
    {
        $id = ++$this->nextEvent;
        $this->events[$id] = ['event' => $event, 'listeners' => [], 'autoloaders' => []];

        return $id;
    }

    public function event(int $id): Event
    {
        if (!isset($this->events[$id])) {
            throw new RuntimeException("Unknown event {$id}");
        }

        return $this->events[$id]['event'];
    }

    /**
     * The plugin listeners of a registered event in Composer's order: higher priority first, and
     * within a priority in the order they were added.
     *
     * @return list<array{priority: int, label: string|null}>
     */
    public function beginEvent(int $id): array
    {
        $event = $this->event($id);
        $byPriority = $this->listeners[$event->getName()] ?? [];
        krsort($byPriority);
        $listeners = [];
        $described = [];
        foreach ($byPriority as $priority => $list) {
            foreach ($list as $listener) {
                $listeners[] = $listener;
                $label = null;
                if (is_array($listener) && (is_string($listener[0]) || is_object($listener[0])) && is_string($listener[1])) {
                    $label = (is_object($listener[0]) ? get_class($listener[0]) : $listener[0]).'->'.$listener[1];
                }
                $described[] = ['priority' => (int) $priority, 'label' => $label];
            }
        }
        $this->events[$id]['listeners'] = $listeners;
        $this->events[$id]['autoloaders'] = spl_autoload_functions();

        return $described;
    }

    /**
     * Calls one plugin listener as doDispatch does and returns its exit code and whether it stopped
     * the event.
     *
     * @return array{code: int, stopped: bool}
     */
    public function callListener(int $id, int $index): array
    {
        $event = $this->event($id);
        $callable = $this->events[$id]['listeners'][$index] ?? null;
        if ($callable === null) {
            throw new RuntimeException("Event {$id} has no listener {$index}");
        }
        $makeAutoloader = Closure::bind(function (Event $event, $callable): void {
            $this->makeAutoloader($event, $callable);
        }, $this, EventDispatcher::class);
        $makeAutoloader($event, $callable);
        if (!is_callable($callable)) {
            $className = is_object($callable[0]) ? get_class($callable[0]) : $callable[0];

            throw new RuntimeException('Subscriber '.$className.'::'.$callable[1].' for event '.$event->getName().' is not callable, make sure the function is defined and public');
        }
        $code = 0;
        $run = static function () use ($callable, $event, &$code): void {
            $code = false === $callable($event) ? 1 : 0;
        };
        $manager = $this->composer instanceof Composer ? $this->composer->getPluginManager() : null;
        if ($manager instanceof PicoPluginManager) {
            $plugin = is_array($callable) && is_object($callable[0]) ? $manager->sourceOf($callable[0]) : 'a listener of '.$event->getName();
            $manager->recording($plugin, $run);
        } else {
            $run();
        }

        return ['code' => $code, 'stopped' => $event->isPropagationStopped()];
    }

    /** Ends a dispatch: autoloaders that listeners prepended move behind Composer's, as doDispatch does. */
    public function endEvent(int $id): Event
    {
        $event = $this->event($id);
        $before = $this->events[$id]['autoloaders'];
        unset($this->events[$id]);
        if ($before === []) {
            return $event;
        }
        $identify = Closure::bind(function ($callback): string {
            return $this->getCallbackIdentifier($callback);
        }, $this, EventDispatcher::class);
        $known = [];
        foreach ($before as $key => $callback) {
            $known[$identify($callback)] = $key;
        }
        foreach (spl_autoload_functions() as $callback) {
            if (($known[$identify($callback)] ?? null) === 0) {
                break;
            }
            if ($callback instanceof ClassLoader) {
                $callback->unregister();
                $callback->register(false);
            } else {
                spl_autoload_unregister($callback);
                spl_autoload_register($callback);
            }
        }

        return $event;
    }

    /** @return list<string> the events that have plugin listeners */
    public function listenedEvents(): array
    {
        $names = [];
        foreach ($this->listeners as $name => $byPriority) {
            foreach ($byPriority as $list) {
                if ($list !== []) {
                    $names[] = (string) $name;
                    break;
                }
            }
        }

        return $names;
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
        if ($commandClass !== null) {
            // Composer runs a script's command class in its own Application. The single-command Application
            // this dispatch builds first binds the input to an application definition without arguments,
            // which makes PHP 8.5 report a null array offset inside Symfony's ArgvInput. Composer never
            // reaches that line, so only that report is dropped.
            $previous = set_error_handler(static function (int $level, string $message, string $file, int $line) use (&$previous): bool {
                if ($level === E_DEPRECATED && str_starts_with($message, 'Using null as an array offset') && str_ends_with(strtr($file, '\\', '/'), '/symfony/console/Input/ArgvInput.php')) {
                    return true;
                }

                return $previous !== null ? (bool) $previous($level, $message, $file, $line) : false;
            });
        }
        try {
            return $this->doDispatch($event);
        } finally {
            if ($commandClass !== null) {
                restore_error_handler();
            }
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
            if ($eventName === null) {
                throw new \InvalidArgumentException('If no $event is passed in to '.__METHOD__.' you have to pass in an $eventName, got null.');
            }
            $event = new Event($eventName);
        }
        $code = $this->dispatchToPico($event);
        if ($event->getName() === PluginEvents::PRE_COMMAND_RUN && $this->afterPreCommandRun !== null) {
            $then = $this->afterPreCommandRun;
            $this->afterPreCommandRun = null;
            $then();
        }

        return $code;
    }

    /** Calls $then once the next pre-command-run dispatch ends, or forgets the callback when null. */
    public function afterPreCommandRun(?callable $then): void
    {
        $this->afterPreCommandRun = $then;
    }

    public function dispatchScript(string $eventName, bool $devMode = false, array $additionalArgs = [], array $flags = []): int
    {
        return $this->dispatchToPico(new ScriptEvent($eventName, $this->composer, $this->io, $devMode, $additionalArgs, $flags));
    }

    private function dispatchToPico(Event $event): int
    {
        $devMode = $event instanceof ScriptEvent || $event instanceof PackageEvent || $event instanceof InstallerEvent ? $event->isDevMode() : true;
        $flags = $event->getFlags();
        $id = $this->registerEvent($event);
        try {
            return (int) $this->channel->call('scripts.dispatch', [
                'name' => $event->getName(),
                'dev' => $devMode,
                'args' => array_values(array_map('strval', $event->getArguments())),
                'aliasInput' => $flags['script-alias-input'] ?? null,
                'eventId' => $id,
                'composer' => $this->slot,
            ]);
        } finally {
            unset($this->events[$id]);
        }
    }
}
