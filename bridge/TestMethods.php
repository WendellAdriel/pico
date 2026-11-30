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
        $channel->register('test.echo', static function ($params) {
            return $params;
        });
        $channel->register('test.settings', static function (array $params): array {
            return ['ini' => ini_get($params['ini']), 'env' => getenv($params['env']), 'carried' => getenv('PICO_XDEBUG_MODE')];
        });
        $channel->register('test.vendorDir', static function (): string {
            return 'vendor';
        });
        $channel->register('test.askGo', static function (array $params, Channel $channel) {
            return $channel->call($params['method'], $params['params'] ?? null);
        });
        $channel->register('test.askGoCatching', static function (array $params, Channel $channel): string {
            try {
                $channel->call($params['method']);
            } catch (GoError $error) {
                return $error->getMessage();
            }

            return 'no error';
        });
        $channel->register('test.fail', static function (array $params): void {
            throw new RuntimeException($params['message']);
        });
        $channel->register('test.exit', static function (array $params): void {
            exit($params['code']);
        });
        $channel->register('test.sleep', static function (array $params) {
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
