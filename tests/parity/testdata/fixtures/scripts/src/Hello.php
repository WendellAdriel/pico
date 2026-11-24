<?php

namespace App;

use Symfony\Component\Console\Command\Command;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Output\OutputInterface;

class Hello extends Command
{
    protected function configure(): void
    {
        $this->setDescription('Says hello from a command class')
            ->addArgument('who', InputArgument::OPTIONAL, 'Who to greet', 'world');
    }

    protected function execute(InputInterface $input, OutputInterface $output): int
    {
        file_put_contents('trace.log', 'hello '.$input->getArgument('who').PHP_EOL, FILE_APPEND);

        return 0;
    }
}
