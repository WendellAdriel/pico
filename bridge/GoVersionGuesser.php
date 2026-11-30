<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\Package\Version\VersionGuesser;

/** The root version Go guessed, so the host never runs git, hg, fossil or svn to guess it again. */
final class GoVersionGuesser extends VersionGuesser
{
    /** @var array{version: string, commit: ?string, pretty_version: string, feature_version?: ?string, feature_pretty_version?: ?string}|null */
    private $guessed;

    /** @param array<string, ?string>|null $guessed */
    public function setGuessed(?array $guessed): void
    {
        $this->guessed = $guessed;
    }

    public function guessVersion(array $packageConfig, string $path): ?array
    {
        return $this->guessed;
    }
}
