<?php

namespace App;

// Loading this class is running project code: the marker shows that it happened.
file_put_contents(dirname(__DIR__).'/loaded', 'x');

class HelloCommand extends \Symfony\Component\Console\Command\Command
{
    protected function configure(): void
    {
        $this->setDescription('Says hello');
    }
}
