<?php

namespace Acme\Watcher;

use Composer\Composer;
use Composer\EventDispatcher\EventSubscriberInterface;
use Composer\IO\IOInterface;
use Composer\Plugin\PluginEvents;
use Composer\Plugin\PluginInterface;
use Composer\Plugin\PostFileDownloadEvent;
use Composer\Plugin\PreFileDownloadEvent;
use Composer\Repository\ComposerRepository;

// Reports each metadata download, with what the event's context holds.
class Plugin implements PluginInterface, EventSubscriberInterface
{
    private $io;

    public function activate(Composer $composer, IOInterface $io)
    {
        $this->io = $io;
    }

    public function deactivate(Composer $composer, IOInterface $io)
    {
    }

    public function uninstall(Composer $composer, IOInterface $io)
    {
    }

    public static function getSubscribedEvents()
    {
        return [
            PluginEvents::PRE_FILE_DOWNLOAD => 'onPre',
            PluginEvents::POST_FILE_DOWNLOAD => 'onPost',
        ];
    }

    public function onPre(PreFileDownloadEvent $event)
    {
        if ($event->getType() !== 'metadata') {
            return;
        }
        if (getenv('ACME_MIRROR')) {
            $event->setProcessedUrl(str_replace('/metadata/', '/mirror/', $event->getProcessedUrl()));
        }
        $context = $event->getContext();
        $repository = $context['repository'] instanceof ComposerRepository ? 'composer repository' : 'no repository';
        $this->io->write('metadata pre '.basename($event->getProcessedUrl()).' from '.$repository.' with options '.json_encode($event->getTransportOptions()));
    }

    public function onPost(PostFileDownloadEvent $event)
    {
        if ($event->getType() !== 'metadata') {
            return;
        }
        $data = $event->getContext()['response']->decodeJson();
        $this->io->write('metadata post '.basename($event->getUrl()).' listing '.implode(',', array_keys($data['packages'] ?? [])));
    }
}
