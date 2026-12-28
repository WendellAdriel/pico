<?php

namespace Acme\First;

use Composer\Composer;
use Composer\IO\IOInterface;
use Composer\Plugin\PluginInterface;

class Plugin implements PluginInterface
{
    public function activate(Composer $composer, IOInterface $io)
    {
        $io->write('acme/first 1.0.0 activated');
    }

    public function deactivate(Composer $composer, IOInterface $io)
    {
        $io->write('acme/first 1.0.0 deactivated');
    }

    public function uninstall(Composer $composer, IOInterface $io)
    {
        $io->write('acme/first 1.0.0 uninstalled');
    }
}
