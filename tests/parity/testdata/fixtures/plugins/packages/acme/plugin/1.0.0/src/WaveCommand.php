<?php

namespace Acme\Plugin;

use Composer\Command\BaseCommand;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Input\InputOption;
use Symfony\Component\Console\Output\OutputInterface;

// Added straight to the Application during activate, as symfony/flex adds its commands.
class WaveCommand extends BaseCommand
{
    protected function configure()
    {
        $this->setName('acme-wave')
            ->setAliases(['acme:wave'])
            ->setDescription('Waves from the acme plugin')
            // Numeric, list, associative and empty defaults, and help text with placeholders, for help to describe.
            ->addOption('times', 't', InputOption::VALUE_REQUIRED, 'How many waves', 2)
            ->addOption('speed', null, InputOption::VALUE_OPTIONAL, 'How fast', 1.5)
            ->addOption('pause', null, InputOption::VALUE_OPTIONAL, 'Pause between waves', 0)
            ->addOption('for', null, InputOption::VALUE_REQUIRED, 'Seconds to wave', 60.0)
            ->addOption('hand', null, InputOption::VALUE_REQUIRED | InputOption::VALUE_IS_ARRAY, 'Hands to wave', ['left', 'right'])
            ->addOption('counts', null, InputOption::VALUE_REQUIRED | InputOption::VALUE_IS_ARRAY, 'Waves per round', [1, 2.5, 3.0])
            ->addOption('weights', null, InputOption::VALUE_REQUIRED | InputOption::VALUE_IS_ARRAY, 'Weight per hand', ['left' => 1, 'right' => 'soft', 'both' => true])
            ->addArgument('to', InputArgument::IS_ARRAY, 'Who to wave to')
            ->addUsage('--times=3 everyone')
            ->setHelp('The <info>%command.name%</info> command waves. Run <info>%command.full_name% --times=3</info>.');
    }

    protected function execute(InputInterface $input, OutputInterface $output)
    {
        $output->writeln('wave from '.$this->requireComposer()->getPackage()->getName());

        return 0;
    }
}
