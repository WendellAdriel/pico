<?php

// Prints the global input definition and every command of a Composer PHAR as JSON.
// Usage: php commands.php <composer.phar>

use Composer\Console\Application;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputDefinition;
use Symfony\Component\Console\Input\InputOption;

if ($argc !== 2) {
    fwrite(STDERR, "usage: php commands.php <composer.phar>\n");
    exit(1);
}

Phar::loadPhar($argv[1], 'composer.phar');
require 'phar://composer.phar/vendor/autoload.php';

function argumentData(InputArgument $argument): array
{
    return [
        'name' => $argument->getName(),
        'required' => $argument->isRequired(),
        'array' => $argument->isArray(),
        'description' => $argument->getDescription(),
        'default' => $argument->getDefault(),
    ];
}

function optionData(InputOption $option): array
{
    return [
        'name' => $option->getName(),
        'shortcut' => $option->getShortcut() ?? '',
        'accept_value' => $option->acceptValue(),
        'value_required' => $option->isValueRequired(),
        'array' => $option->isArray(),
        'negatable' => $option->isNegatable(),
        'description' => $option->getDescription(),
        'default' => $option->getDefault(),
    ];
}

function definitionData(InputDefinition $definition): array
{
    return [
        'arguments' => array_values(array_map('argumentData', $definition->getArguments())),
        'options' => array_values(array_map('optionData', $definition->getOptions())),
    ];
}

$self = realpath($_SERVER['PHP_SELF']) ?: $_SERVER['PHP_SELF'];
$application = new Application();
$application->setAutoExit(false);

$commands = [];
foreach ($application->all() as $name => $command) {
    if ($command->getName() !== $name) {
        continue;
    }
    $commands[] = [
        'name' => $command->getName(),
        'aliases' => $command->getAliases(),
        'description' => $command->getDescription(),
        // The completion help names the running script. Placeholders let Pico put its own path there.
        'help' => str_replace([$self, basename($self)], ['%pico.path%', '%pico.name%'], $command->getHelp()),
        'usages' => $command->getUsages(),
        'hidden' => $command->isHidden(),
        'definition' => definitionData($command->getNativeDefinition()),
    ];
}

echo json_encode([
    'version' => $application->getVersion(),
    'global' => definitionData($application->getDefinition()),
    'commands' => $commands,
], JSON_THROW_ON_ERROR | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE | JSON_PRESERVE_ZERO_FRACTION);
