<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Installer\BinaryInstaller;
use Composer\IO\IOInterface;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\PackageInterface;

/** The binary installer plugins' installers use: Pico links the binaries, as it does for every package. */
final class PicoBinaryInstaller extends BinaryInstaller
{
    /** @var Channel */
    private $channel;

    public function __construct(IOInterface $io, string $binDir, string $binCompat, Channel $channel)
    {
        parent::__construct($io, $binDir, $binCompat);
        $this->channel = $channel;
    }

    public function installBinaries(PackageInterface $package, string $installPath, bool $warnOnOverwrite = true): void
    {
        $this->channel->call('download.installBinaries', ['package' => (new ArrayDumper())->dump($package), 'targetDir' => $installPath]);
    }

    public function removeBinaries(PackageInterface $package): void
    {
        $this->channel->call('download.removeBinaries', ['package' => (new ArrayDumper())->dump($package), 'targetDir' => '']);
    }
}
