<?php

namespace Acme\Plugin;

use Composer\Command\BaseCommand;
use Composer\Config;
use Composer\Factory;
use Composer\IO\NullIO;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Input\InputOption;
use Symfony\Component\Console\Output\OutputInterface;

// Prints what a plugin reads from the Composer object, so Pico's object can be compared with Composer's.
class ReadsCommand extends BaseCommand
{
    protected function configure()
    {
        $this->setName('acme-reads')
            ->setDescription('Prints what the acme plugin reads from Composer')
            ->addOption('factory', null, InputOption::VALUE_NONE, 'Reads a Composer object from Factory::create')
            ->addOption('dispatch', null, InputOption::VALUE_NONE, 'Dispatches post-install-cmd on a Composer object from Factory::create');
    }

    protected function execute(InputInterface $input, OutputInterface $output)
    {
        if ($input->getOption('dispatch')) {
            // The new object's own plugins and the root scripts hear it, as with flex's reinstall.
            return Factory::create($this->getIO())->getEventDispatcher()->dispatchScript('post-install-cmd');
        }
        $composer = $input->getOption('factory') ? Factory::create(new NullIO()) : $this->requireComposer();
        $config = $composer->getConfig();
        $root = $composer->getPackage();
        $local = $composer->getRepositoryManager()->getLocalRepository();
        $locker = $composer->getLocker();
        $lib = $local->findPackage('acme/lib', '*');
        $report = [
            'config' => [
                'vendor-dir' => $config->get('vendor-dir', Config::RELATIVE_PATHS),
                'bin-dir' => $config->get('bin-dir', Config::RELATIVE_PATHS),
                'cache-dir' => $config->get('cache-dir'),
                'process-timeout' => $config->get('process-timeout'),
                'sort-packages' => $config->get('sort-packages'),
                'allow-plugins' => $config->get('allow-plugins'),
                'lock' => $config->get('lock'),
                'http-basic' => $config->get('http-basic'),
            ],
            'sources' => [
                'config' => $config->getConfigSource()->getName(),
                'auth' => $config->getAuthConfigSource()->getName(),
                'localAuth' => $config->getLocalAuthConfigSource() ? $config->getLocalAuthConfigSource()->getName() : null,
            ],
            'repositories' => $config->getRepositories(),
            'root' => [
                'class' => get_class($root),
                'name' => $root->getName(),
                'version' => $root->getVersion(),
                'prettyVersion' => $root->getPrettyVersion(),
                'aliases' => $root->getAliases(),
                'extra' => $root->getExtra(),
                'minimumStability' => $root->getMinimumStability(),
                'stabilityFlags' => $root->getStabilityFlags(),
                'requires' => self::links($root->getRequires()),
            ],
            'repositoryClasses' => array_map('get_class', $composer->getRepositoryManager()->getRepositories()),
            'local' => self::packages($local->getPackages()),
            'devPackageNames' => $local->getDevPackageNames(),
            'devMode' => $local->getDevMode(),
            'installPath' => $lib ? $composer->getInstallationManager()->getInstallPath($lib) : null,
            'locker' => [
                'locked' => $locker->isLocked(),
                'fresh' => $locker->isLocked() ? $locker->isFresh() : null,
                'keys' => $locker->isLocked() ? array_keys($locker->getLockData()) : null,
                'packages' => $locker->isLocked() ? self::packages($locker->getLockedRepository(true)->getPackages()) : null,
            ],
        ];
        $json = json_encode($report, JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES);
        $output->writeln(str_replace([getenv('COMPOSER_HOME'), getenv('HOME'), getcwd()], ['<composer-home>', '<home>', '<project>'], $json), OutputInterface::OUTPUT_RAW);

        return 0;
    }

    private static function links(array $links)
    {
        $names = [];
        foreach ($links as $link) {
            $names[$link->getTarget()] = $link->getPrettyConstraint();
        }
        ksort($names);

        return $names;
    }

    private static function packages(array $packages)
    {
        $names = [];
        foreach ($packages as $package) {
            $names[] = get_class($package).' '.$package->getPrettyName().' '.$package->getPrettyVersion();
        }
        sort($names);

        return $names;
    }
}
