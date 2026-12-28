<?php

namespace Acme\Plugin;

use Composer\Composer;
use Composer\EventDispatcher\EventSubscriberInterface;
use Composer\Installer\PackageEvent;
use Composer\Installer\PackageEvents;
use Composer\IO\IOInterface;
use Composer\Plugin\CommandEvent;
use Composer\Plugin\PluginEvents;
use Composer\Plugin\Capable;
use Composer\Plugin\PluginInterface;
use Composer\Plugin\PostFileDownloadEvent;
use Composer\Plugin\PreFileDownloadEvent;
use Composer\Plugin\PreCommandRunEvent;
use Composer\Plugin\PrePoolCreateEvent;
use Composer\Script\ScriptEvents;

// A plugin that reports each event it sees, so Pico's dispatch order can be compared with Composer's.
class Plugin implements PluginInterface, EventSubscriberInterface, Capable
{
    private $io;

    private $composer;

    private $finishing = false;

    public function activate(Composer $composer, IOInterface $io)
    {
        $this->io = $io;
        $this->composer = $composer;
        $io->write('acme/plugin activated');
        // An Error while the plugin loads, which Composer reports as the plugin failing to load.
        if (getenv('ACME_ACTIVATE_ERROR')) {
            acme_plugin_undefined_function();
        }
        $this->traceLock('activate');
        if (getenv('ACME_INSTALLED_VERSIONS')) {
            $io->write('acme installed: '.implode(',', \Composer\InstalledVersions::getInstalledPackages()));
        }
        foreach (debug_backtrace() as $trace) {
            if (isset($trace['object'], $trace['args'][0]) && $trace['object'] instanceof \Composer\Console\Application
                && $trace['args'][0] instanceof \Symfony\Component\Console\Input\ArgvInput) {
                $trace['object']->add(new WaveCommand());
                break;
            }
        }
    }

    public function deactivate(Composer $composer, IOInterface $io)
    {
        $io->write('acme/plugin deactivated');
    }

    public function uninstall(Composer $composer, IOInterface $io)
    {
        $io->write('acme/plugin uninstalled');
    }

    public function getCapabilities()
    {
        return ['Composer\Plugin\Capability\CommandProvider' => Commands::class];
    }

    public static function getSubscribedEvents()
    {
        return [
            PluginEvents::INIT => 'onInit',
            PluginEvents::PRE_COMMAND_RUN => 'onPreCommandRun',
            PluginEvents::COMMAND => 'onCommand',
            PluginEvents::PRE_POOL_CREATE => 'onPrePoolCreate',
            PluginEvents::PRE_FILE_DOWNLOAD => 'onPreFileDownload',
            PluginEvents::POST_FILE_DOWNLOAD => 'onPostFileDownload',
            ScriptEvents::POST_INSTALL_CMD => [['early', 10], ['atZero', 0], ['late', -10]],
            ScriptEvents::POST_UPDATE_CMD => [['early', 10], ['atZero', 0], ['late', -10]],
            PackageEvents::POST_PACKAGE_INSTALL => 'onPackage',
            ScriptEvents::POST_AUTOLOAD_DUMP => 'onAutoloadDump',
        ];
    }

    public function onInit()
    {
        $this->io->write('plugin init');
    }

    public function onPreCommandRun(PreCommandRunEvent $event)
    {
        $this->io->write('plugin pre-command-run '.$event->getCommand());
    }

    public function onCommand(CommandEvent $event)
    {
        $this->io->write('plugin command '.$event->getCommandName());

        // A listener that returns false makes validate exit with 1.
        return getenv('ACME_FAIL_COMMAND') ? false : null;
    }

    public function onPrePoolCreate(PrePoolCreateEvent $event)
    {
        $names = $dumps = [];
        $dumper = new \Composer\Package\Dumper\ArrayDumper();
        $pool = $event->getPackages();
        foreach ($pool as $package) {
            $names[] = $package->getName();
            // An alias must wrap the very package object the pool holds.
            $of = $package instanceof \Composer\Package\AliasPackage ? ' of '.(in_array($package->getAliasOf(), $pool, true) ? 'pool' : 'copy') : '';
            $dumps[] = get_class($package).' '.$package->getPrettyString().$of.' '.json_encode($dumper->dump($package));
        }
        sort($names);
        sort($dumps);
        $this->io->write('plugin pre-pool-create '.implode(',', array_unique($names)));
        // A hash of each package's class and fields, so a package that reaches the listener changed shows up.
        $this->io->write('plugin pre-pool-create packages '.count($dumps).' '.md5(implode("\n", $dumps)));
        $rejected = [];
        foreach ($event->getUnacceptableFixedPackages() as $package) {
            $rejected[] = get_class($package).' '.$package->getPrettyString().' '.json_encode($dumper->dump($package));
        }
        if ($rejected !== []) {
            sort($rejected);
            $this->io->write('plugin pre-pool-create rejected '.implode(' | ', array_map(function ($line) {
                return strtok($line, '{');
            }, $rejected)).md5(implode("\n", $rejected)));
        }
        // Edits a package in place, which changes what Composer locks.
        if (getenv('ACME_EDIT_POOL')) {
            foreach ($event->getPackages() as $package) {
                if ($package->getName() === 'acme/lib' && $package instanceof \Composer\Package\Package) {
                    $package->setExtra(['edited-by' => 'acme/plugin']);
                }
            }
        }
        // Edits an object a package holds, its release date, in place: Composer locks the new date.
        if (getenv('ACME_EDIT_POOL_IN_PLACE')) {
            foreach ($event->getPackages() as $package) {
                if ($package->getName() === 'acme/lib' && $package->getReleaseDate() instanceof \DateTime) {
                    $package->getReleaseDate()->modify('+1 day');
                }
            }
        }
    }

    public function onPreFileDownload(PreFileDownloadEvent $event)
    {
        if ($event->getType() !== 'package') {
            return;
        }
        $this->io->write('plugin pre-file-download '.$event->getContext()->getName().' '.basename($event->getProcessedUrl()));
        if (getenv('ACME_DOWNLOAD_OPTIONS')) {
            $event->getContext()->setTransportOptions(['http' => ['header' => ['X-Acme: '.$event->getContext()->getName()]]]);
        }
    }

    public function onPostFileDownload(PostFileDownloadEvent $event)
    {
        if ($event->getType() !== 'package') {
            return;
        }
        $this->io->write('plugin post-file-download '.$event->getContext()->getName().' '.(is_file((string) $event->getFileName()) ? 'on disk' : 'missing'));
    }

    public function early()
    {
        $this->io->write('plugin early');
        if (getenv('ACME_THROW_EVENT')) {
            throw new \RuntimeException('acme/plugin refuses to finish the command', 4);
        }
        if (getenv('ACME_FAIL_DOWNLOAD')) {
            throw new \Composer\Downloader\TransportException('acme/plugin cannot download its data', 404);
        }
        if (getenv('ACME_FAIL_SCRIPT')) {
            $this->composer->getEventDispatcher()->dispatchScript('acme-fails');
        }
        if (getenv('ACME_RAISE_DEPRECATIONS')) {
            trigger_error('acme/plugin uses something old', E_USER_DEPRECATED);
            trigger_error('acme/plugin uses something older', E_USER_DEPRECATED);
        }
        if (getenv('ACME_FAIL_SHUTDOWN')) {
            register_shutdown_function(static function () {
                trigger_error('acme/plugin fails to clean up', E_USER_WARNING);
            });
        }
        if (getenv('ACME_SHUTDOWN_CALLS') && !$this->finishing) {
            $this->finishing = true;
            register_shutdown_function(function () {
                $this->io->write('acme/plugin finishes, locked: '.json_encode($this->composer->getLocker()->isLocked()));
                $this->io->write('acme/plugin vendor: '.basename(\Composer\Factory::createConfig()->get('vendor-dir')));
                $this->composer->getEventDispatcher()->dispatchScript(ScriptEvents::POST_UPDATE_CMD);
            });
        }
        if (getenv('ACME_RAISE_WARNING')) {
            trigger_error('acme/plugin warns', E_USER_WARNING);
            $this->io->write('plugin went on');
        }
    }

    public function atZero()
    {
        $this->io->write('plugin at zero');
    }

    public function late()
    {
        $this->io->write('plugin late');
        $this->traceLock('late');
    }

    // Reads the lock before and after an update writes it, as a plugin holding the Locker would.
    private function traceLock($when)
    {
        if (getenv('ACME_LOCK_TRACE')) {
            $this->io->write('acme lock '.$when.' '.var_export($this->composer->getLocker()->isLocked(), true));
        }
    }

    // Lists what the local repository holds once the install is written, in its order, as pest-plugin reads it.
    public function onAutoloadDump(\Composer\Script\Event $event)
    {
        $names = array_map(function ($package) {
            return $package->getName();
        }, $event->getComposer()->getRepositoryManager()->getLocalRepository()->getCanonicalPackages());
        $this->io->write('plugin post-autoload-dump '.implode(',', $names));
    }

    public function onPackage(PackageEvent $event)
    {
        $this->io->write('plugin installed '.$event->getOperation()->getPackage()->getName());
    }
}
