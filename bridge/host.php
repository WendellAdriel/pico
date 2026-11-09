<?php

declare(strict_types=1);

// Pico bridge host: connects back to Pico and answers its calls until Pico closes the connection.

use Pico\Bridge\Channel;

require __DIR__.'/Channel.php';
require __DIR__.'/GoError.php';
require __DIR__.'/TestMethods.php';
require __DIR__.'/ComposerHost.php';

// Composer classes exist only after composer.boot loads the PHAR, so these load on first use.
spl_autoload_register(static function (string $class): void {
    $file = __DIR__.'/'.substr($class, strlen('Pico\\Bridge\\')).'.php';
    if (str_starts_with($class, 'Pico\\Bridge\\') && is_file($file)) {
        require $file;
    }
});

$address = getenv('PICO_BRIDGE_ADDR');
$token = getenv('PICO_BRIDGE_TOKEN');
if ($address === false || $token === false) {
    fwrite(STDERR, "host.php must be started by Pico\n");
    exit(2);
}

$channel = Channel::connect($address, $token);
Pico\Bridge\TestMethods::register($channel);
Pico\Bridge\ComposerHost::register($channel);
$channel->serve();
