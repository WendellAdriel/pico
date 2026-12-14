<?php

use Symfony\Component\Console\Command\Command;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Output\OutputInterface;

class FallbackCommand extends Command
{
    protected function configure(): void
    {
        $this->setDescription('Greets from a PSR-4 fallback folder');
        $this->addArgument('who', InputArgument::OPTIONAL, 'Who to greet', 'world');
    }

    protected function execute(InputInterface $input, OutputInterface $output): int
    {
        file_put_contents('trace.log', 'FallbackCommand '.$input->getArgument('who').PHP_EOL, FILE_APPEND);

        return 0;
    }
}
