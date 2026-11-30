<?php

namespace Acme\Plugin;

use Composer\Plugin\Capability\CommandProvider;

class Commands implements CommandProvider
{
    public function getCommands()
    {
        return [new HelloCommand(), new ReadsCommand()];
    }
}
