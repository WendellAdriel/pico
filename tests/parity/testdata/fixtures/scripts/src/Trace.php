<?php

namespace App;

use Composer\Installer\InstallerEvent;
use Composer\Installer\PackageEvent;
use Composer\Script\Event;

class Trace
{
    public static function record($event): void
    {
        $line = get_class($event).' '.$event->getName().' dev='.var_export($event->isDevMode(), true);
        if ($event instanceof PackageEvent) {
            $names = array_map(static function ($package) { return $package->getName().':'.$package->getPrettyVersion(); }, $event->getLocalRepo()->getPackages());
            sort($names);
            $line .= ' op='.$event->getOperation().' ops='.count($event->getOperations());
            // Composer finishes some operations of a batch later, so only the post events see a settled repository.
            if (strpos($event->getName(), 'post-') === 0) {
                $line .= ' local='.implode(',', $names);
            }
        } elseif ($event instanceof InstallerEvent) {
            $line .= ' run='.var_export($event->isExecutingOperations(), true).' ops='.implode(';', array_map('strval', $event->getTransaction()->getOperations()));
        } elseif ($event instanceof Event) {
            $line .= ' args='.json_encode($event->getArguments()).' flags='.json_encode($event->getFlags());
            if ($event->getOriginatingEvent() !== null) {
                $line .= ' from='.$event->getOriginatingEvent()->getName();
            }
        }
        file_put_contents('trace.log', $line.PHP_EOL, FILE_APPEND);
    }

    public static function nested(Event $event): void
    {
        $dispatcher = $event->getComposer()->getEventDispatcher();
        $dispatcher->dispatchScript('traced', false, ['nested-arg']);
        $dispatcher->dispatchScript('broken');
    }

    public static function fail(): void
    {
        file_put_contents('trace.log', 'about to throw'.PHP_EOL, FILE_APPEND);
        throw new \RuntimeException('The trace failed', 5);
    }

    public static function warn(): void
    {
        trigger_error('The trace warns', E_USER_WARNING);
        file_put_contents('trace.log', 'went on'.PHP_EOL, FILE_APPEND);
    }
}
