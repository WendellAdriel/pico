<?php

declare(strict_types=1);

namespace Pico\Bridge;

use Composer\IO\NullIO;

/** Sends the dispatcher's own messages to Pico, which prints them in its design. */
final class ForwardingIO extends NullIO
{
    /** @var Channel */
    private $channel;

    public function __construct(Channel $channel)
    {
        $this->channel = $channel;
    }

    public function write($messages, bool $newline = true, int $verbosity = self::NORMAL): void
    {
        $this->writeError($messages, $newline, $verbosity);
    }

    public function writeError($messages, bool $newline = true, int $verbosity = self::NORMAL): void
    {
        foreach ((array) $messages as $message) {
            $this->channel->call('io.writeError', ['message' => (string) $message, 'verbosity' => $verbosity]);
        }
    }
}
