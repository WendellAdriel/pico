<?php

namespace Acme\Installer;

use Composer\Installer\LibraryInstaller;
use Composer\Package\PackageInterface;
use Composer\Repository\InstalledRepositoryInterface;

// Places acme-module packages under modules/, as composer/installers does for framework types.
class ModuleInstaller extends LibraryInstaller
{
    public function supports($packageType)
    {
        return $packageType === 'acme-module';
    }

    public function getInstallPath(PackageInterface $package)
    {
        return 'modules/'.explode('/', $package->getName())[1];
    }

    public function install(InstalledRepositoryInterface $repo, PackageInterface $package)
    {
        $this->io->write('ModuleInstaller installs '.$package->getName());

        return parent::install($repo, $package);
    }
}
