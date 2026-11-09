<?php

declare(strict_types=1);

namespace Pico\Bridge;

use RuntimeException;
use Throwable;

/** Methods that exercise the transport itself: echo, nesting, failures, exits, and stray output. */
final class TestMethods
{
    public static function register(Channel $channel): void
    {
        $channel->register('test.echo', fn (mixed $params): mixed => $params);
        $channel->register('test.vendorDir', fn (): string => 'vendor');
        $channel->register('test.askGo', fn (array $params, Channel $channel): mixed => $channel->call($params['method'], $params['params'] ?? null));
        $channel->register('test.askGoCatching', static function (array $params, Channel $channel): string {
            try {
                $channel->call($params['method']);
            } catch (GoError $error) {
                return $error->getMessage();
            }

            return 'no error';
        });
        $channel->register('test.fail', static fn (array $params) => throw new RuntimeException($params['message']));
        $channel->register('test.exit', static fn (array $params) => exit($params['code']));
        $channel->register('test.sleep', static function (array $params): mixed {
            sleep($params['seconds']);

            return null;
        });
        // Peak resident memory of the host process, from Linux procfs, in kilobytes.
        $channel->register('test.peakRss', static function (): int {
            preg_match('/^VmHWM:\s+(\d+) kB/m', (string) file_get_contents('/proc/self/status'), $match);

            return (int) ($match[1] ?? 0);
        });
        $channel->register('test.noise', static function (): string {
            echo "echo from plugin\n";
            fwrite(STDERR, "warning from plugin\n");
            passthru('echo child process output');

            return 'quiet result';
        });
    }
}
