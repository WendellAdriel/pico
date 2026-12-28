<?php

namespace Acme\Nester;

use Composer\Advisory\AuditConfig;
use Composer\Composer;
use Composer\Config;
use Composer\EventDispatcher\EventSubscriberInterface;
use Composer\Factory;
use Composer\Installer;
use Composer\Installer\SuggestedPackagesReporter;
use Composer\IO\IOInterface;
use Composer\IO\NullIO;
use Composer\Json\JsonManipulator;
use Composer\Package\CompletePackage;
use Composer\Package\Link;
use Composer\Package\Version\VersionParser;
use Composer\Plugin\PluginInterface;
use Composer\Policy\PolicyConfig;
use Composer\Repository\InstalledArrayRepository;
use Composer\Script\Event;
use Composer\Script\ScriptEvents;

// Adds acme/extra after an update and installs it with a nested Installer, as php-http/discovery clones the
// Installer it finds on the call stack and wikimedia/composer-merge-plugin creates one (ACME_NESTED=create).
// With ACME_QUIET_SUGGEST it silences the package suggestions before an update, as symfony/flex does.
// ACME_NESTED_PACKAGE names the package to add, and ACME_NESTED_SETTINGS lists the settings to change.
// The type and platform requirement lists start at key 1, a gap array_filter can leave.
class Plugin implements PluginInterface, EventSubscriberInterface
{
    public function activate(Composer $composer, IOInterface $io)
    {
    }

    public function deactivate(Composer $composer, IOInterface $io)
    {
    }

    public function uninstall(Composer $composer, IOInterface $io)
    {
    }

    public static function getSubscribedEvents()
    {
        return [ScriptEvents::PRE_UPDATE_CMD => 'onPreUpdate', ScriptEvents::POST_UPDATE_CMD => 'onPostUpdate'];
    }

    public function onPreUpdate(Event $event)
    {
        if (!getenv('ACME_QUIET_SUGGEST')) {
            return;
        }
        foreach (debug_backtrace() as $trace) {
            if (isset($trace['object']) && $trace['object'] instanceof Installer) {
                $trace['object']->setSuggestedPackagesReporter(new SuggestedPackagesReporter(new NullIO()));
            }
        }
    }

    public function onPostUpdate(Event $event)
    {
        $io = $event->getIO();
        $added = getenv('ACME_NESTED_PACKAGE') ?: 'acme/extra';
        if ($event->getComposer()->getRepositoryManager()->getLocalRepository()->findPackage($added, '*')) {
            $io->write('acme/nester: '.$added.' is installed');

            return;
        }
        $mode = getenv('ACME_NESTED') ?: 'clone';
        if ($mode === 'off') {
            return;
        }
        $file = Factory::getComposerFile();
        $manipulator = new JsonManipulator(file_get_contents($file));
        $manipulator->addLink('require', $added, '^1.0', true);
        file_put_contents($file, $manipulator->getContents());

        $nested = Factory::create($io, null, false);
        if ($mode === 'create') {
            $installer = Installer::create($io, $nested);
            $installer->setDevMode($event->isDevMode())->setUpdate(true)->setUpdateAllowList([$added]);
        } else {
            $outer = null;
            foreach (debug_backtrace() as $trace) {
                if (isset($trace['object']) && $trace['object'] instanceof Installer) {
                    $outer = $trace['object'];
                    break;
                }
            }
            if ($outer === null) {
                $io->write('acme/nester: no Installer on the call stack');

                return;
            }
            $outer->setAudit(false);
            $installer = clone $outer;
            $installer->__construct($io, $nested->getConfig(), $nested->getPackage(), $nested->getDownloadManager(),
                $nested->getRepositoryManager(), $nested->getLocker(), $nested->getInstallationManager(),
                $nested->getEventDispatcher(), $nested->getAutoloadGenerator());
            $installer->setUpdateAllowList([$added]);
        }
        foreach (array_filter(explode(',', (string) getenv('ACME_NESTED_SETTINGS'))) as $setting) {
            self::change($installer, $nested, $setting);
        }
        $event->stopPropagation();
        $code = $installer->run();
        $found = $nested->getRepositoryManager()->getLocalRepository()->findPackage($added, '*') ? 'installed' : 'missing';
        $io->write('acme/nester: nested '.$mode.' run exited '.$code.', '.$added.' '.$found);
    }

    private static function change(Installer $installer, Composer $nested, string $setting)
    {
        switch ($setting) {
            case 'constraint':
                $installer->setTemporaryConstraints(['acme/extra' => (new VersionParser())->parseConstraints('>=2.0')]);
                break;
            case 'ignored':
                $installer->setIgnoredTypes([1 => 'library']);
                break;
            case 'allowed':
                $installer->setAllowedTypes([1 => 'composer-plugin']);
                break;
            case 'platform':
                $installer->setIgnorePlatformRequirements([1 => 'ext-acme']);
                break;
            case 'fixed':
                $fixed = new CompletePackage('acme/fixed', '1.0.0.0', '1.0.0');
                $fixed->setConflicts(['acme/extra' => new Link('acme/fixed', 'acme/extra', (new VersionParser())->parseConstraints('*'), Link::TYPE_CONFLICT, '*')]);
                $installer->setAdditionalFixedRepository(new InstalledArrayRepository([$fixed]));
                break;
            case 'noexec':
                // Without scripts, so the nested run does not start another one.
                $installer->setExecuteOperations(false)->setRunScripts(false);
                break;
            case 'nolock':
                $installer->setWriteLock(false);
                break;
            case 'audit':
                $installer->setAuditConfig(new AuditConfig(true, 'json'));
                break;
            case 'policy':
                $installer->setPolicyConfig(PolicyConfig::fromConfig($nested->getConfig())->withBlockingDisabled());
                break;
            case 'cooldown':
                $installer->setPolicyConfig(PolicyConfig::fromConfig($nested->getConfig())->withCooldownBlockingDisabled());
                break;
            case 'config':
                $config = new Config(false, getcwd());
                $config->merge($nested->getConfig()->raw());
                $config->merge(['config' => ['lock' => false]]);
                $installer->setConfig($config);
                break;
            case 'plugins':
                $installer->disablePlugins();
                break;
        }
    }
}
