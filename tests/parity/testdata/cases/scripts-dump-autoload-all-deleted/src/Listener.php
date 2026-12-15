<?php

namespace App;

use Composer\Script\Event;

class Listener
{
    // Writes what the installed repository holds when the autoload dump finishes.
    public static function local(Event $event): void
    {
        $names = array_map(static function ($package) {
            return $package->getName();
        }, $event->getComposer()->getRepositoryManager()->getLocalRepository()->getCanonicalPackages());
        file_put_contents('local.log', 'local='.implode(',', $names).PHP_EOL);
    }
}
