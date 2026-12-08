<?php

declare(strict_types=1);

// Pico bridge host: connects back to Pico and answers its calls until Pico closes the connection.

use Pico\Bridge\Channel;

require __DIR__.'/Channel.php';
require __DIR__.'/GoError.php';
require __DIR__.'/TestMethods.php';
require __DIR__.'/ComposerHost.php';

// Composer classes exist only after composer.boot loads the runtime, so these load on first use.
spl_autoload_register(static function (string $class): void {
    // Pico's runtime leaves Composer's install engine out; plugins get the Installer that hands installs to Go.
    if ($class === 'Composer\\Installer') {
        require __DIR__.'/Installer.php';

        return;
    }
    $file = __DIR__.'/'.substr($class, strlen('Pico\\Bridge\\')).'.php';
    if (strpos($class, 'Pico\\Bridge\\') === 0 && is_file($file)) {
        require $file;
    }
});

$address = getenv('PICO_BRIDGE_ADDR');
$token = getenv('PICO_BRIDGE_TOKEN');
if ($address === false || $token === false) {
    fwrite(STDERR, "host.php must be started by Pico\n");
    exit(2);
}

// Pico turned Xdebug off for the host alone, so the processes it starts get the user's XDEBUG_MODE back.
$xdebugMode = getenv('PICO_XDEBUG_MODE');
if ($xdebugMode !== false) {
    putenv('XDEBUG_MODE='.$xdebugMode);
    $_SERVER['XDEBUG_MODE'] = $_ENV['XDEBUG_MODE'] = $xdebugMode;
    putenv('PICO_XDEBUG_MODE');
    unset($_SERVER['PICO_XDEBUG_MODE'], $_ENV['PICO_XDEBUG_MODE']);
}

// bin/composer's memory limit: COMPOSER_MEMORY_LIMIT, or at least 1536M, when ini_set is available.
if (function_exists('ini_set')) {
    $memoryLimit = getenv('COMPOSER_MEMORY_LIMIT');
    if ($memoryLimit) {
        @ini_set('memory_limit', $memoryLimit);
    } else {
        $memoryLimit = trim((string) ini_get('memory_limit'));
        $memoryInBytes = (int) $memoryLimit;
        switch (strtolower((string) substr($memoryLimit, -1, 1))) {
            case 'g':
                $memoryInBytes *= 1024;
                // no break
            case 'm':
                $memoryInBytes *= 1024;
                // no break
            case 'k':
                $memoryInBytes *= 1024;
        }
        if ($memoryLimit != -1 && $memoryInBytes < 1024 * 1024 * 1536) {
            @ini_set('memory_limit', '1536M');
        }
        unset($memoryInBytes);
    }
    unset($memoryLimit);
}

$channel = Channel::connect($address, $token);
Pico\Bridge\TestMethods::register($channel);
Pico\Bridge\ComposerHost::register($channel);
$channel->serve();
