<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Downloader\DownloadManager;
use Composer\IO\IOInterface;
use Composer\Package\Dumper\ArrayDumper;
use Composer\Package\PackageInterface;
use React\Promise\PromiseInterface;

use function React\Promise\resolve;

/**
 * Composer's installers call this download manager for every file change. Each step goes to Pico,
 * which owns downloads, the store, and materialization, so Composer never touches package files.
 */
final class PicoDownloadManager extends DownloadManager
{
    /** @var Channel */
    private $channel;

    public function __construct(IOInterface $io, Channel $channel)
    {
        parent::__construct($io);
        $this->channel = $channel;
    }

    public function download(PackageInterface $package, string $targetDir, ?PackageInterface $prevPackage = null): PromiseInterface
    {
        return $this->step('download', $package, $targetDir, $prevPackage);
    }

    public function prepare(string $type, PackageInterface $package, string $targetDir, ?PackageInterface $prevPackage = null): PromiseInterface
    {
        return $this->step('prepare', $package, $targetDir, $prevPackage, $type);
    }

    public function install(PackageInterface $package, string $targetDir): PromiseInterface
    {
        return $this->step('install', $package, $targetDir);
    }

    public function update(PackageInterface $initial, PackageInterface $target, string $targetDir): PromiseInterface
    {
        return $this->step('update', $target, $targetDir, $initial);
    }

    public function remove(PackageInterface $package, string $targetDir): PromiseInterface
    {
        return $this->step('remove', $package, $targetDir);
    }

    public function cleanup(string $type, PackageInterface $package, string $targetDir, ?PackageInterface $prevPackage = null): PromiseInterface
    {
        return $this->step('cleanup', $package, $targetDir, $prevPackage, $type);
    }

    private function step(string $step, PackageInterface $package, string $targetDir, ?PackageInterface $previous = null, ?string $type = null): PromiseInterface
    {
        $dumper = new ArrayDumper();
        $this->channel->call('download.'.$step, [
            'package' => $dumper->dump($package),
            'previous' => $previous === null ? null : $dumper->dump($previous),
            'targetDir' => $targetDir,
            'type' => $type,
        ]);

        return resolve(null);
    }
}
