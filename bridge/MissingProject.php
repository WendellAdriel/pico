<?php

declare(strict_types=1);

namespace Pico\Bridge;

/**
 * Thrown when a plugin command run outside any project requires the project's Composer. Composer exits
 * there, so this is an Error that a plugin's exception handlers do not catch.
 */
final class MissingProject extends \Error
{
}
