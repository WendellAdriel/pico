<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\IO\IOInterface;
use Composer\Json\JsonFile;
use RuntimeException;

/**
 * A JSON file whose contents come from Go, which loaded it already. The local repository's file serves
 * Go's data once: later reloads read the file Go wrote. The lock file is Go's to write.
 */
final class GoJsonFile extends JsonFile
{
    /** @var (callable(): ?array)|null loads the contents, null once they come from the disk */
    private $load;

    /** @var bool */
    private $once;

    /** @var array|null */
    private $data;

    /** @var bool */
    private $loaded = false;

    /** @param callable(): ?array $load */
    public function __construct(string $path, IOInterface $io, callable $load, bool $once)
    {
        parent::__construct($path, null, $io);
        $this->load = $load;
        $this->once = $once;
    }

    public function exists(): bool
    {
        if ($this->load === null) {
            return parent::exists();
        }

        $exists = $this->contents() !== null;
        if ($this->once && !$exists) {
            $this->load = null;
        }

        return $exists;
    }

    public function read()
    {
        if ($this->load === null) {
            return parent::read();
        }
        $data = $this->contents();
        if ($data === null) {
            throw new RuntimeException('Could not read '.$this->getPath());
        }
        if ($this->once) {
            $this->load = null;
        }

        return $data;
    }

    public function write(array $hash, int $options = JSON_UNESCAPED_SLASHES | JSON_PRETTY_PRINT | JSON_UNESCAPED_UNICODE)
    {
        if (!$this->once) {
            throw new RuntimeException('Pico writes '.$this->getPath().' itself, so plugins cannot write it.');
        }
        $this->load = null;
        parent::write($hash, $options);
    }

    private function contents(): ?array
    {
        // The lock may appear once Go writes it, so only the once file keeps its first answer.
        if (!$this->once) {
            return ($this->load)();
        }
        if (!$this->loaded) {
            $this->data = ($this->load)();
            $this->loaded = true;
        }

        return $this->data;
    }
}
