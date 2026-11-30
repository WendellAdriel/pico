<?php

namespace Acme\App;

use Composer\Script\Event;

class Hooks
{
    public static function stop(Event $event)
    {
        echo "stopping ".$event->getName()."\n";
        $event->stopPropagation();
    }
}
