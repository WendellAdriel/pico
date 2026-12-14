<?php

use Symfony\Component\Console\Command\Command;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Output\OutputInterface;

class GreetCommand extends Command
{
    protected function configure(): void
    {
        $this->setDescription('Greets from a class without a namespace');
        $this->addArgument('who', InputArgument::OPTIONAL, 'Who to greet', 'world');
    }

    protected function execute(InputInterface $input, OutputInterface $output): int
    {
        file_put_contents('trace.log', 'GreetCommand '.$input->getArgument('who').PHP_EOL, FILE_APPEND);

        return 0;
    }
}
