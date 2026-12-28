<?php

namespace Acme\Plugin;

use Composer\Command\BaseCommand;
use Symfony\Component\Console\Input\InputArgument;
use Symfony\Component\Console\Input\InputInterface;
use Symfony\Component\Console\Input\InputOption;
use Symfony\Component\Console\Output\OutputInterface;

class HelloCommand extends BaseCommand
{
    protected function configure()
    {
        $this->setName('acme-hello')
            // The gap in the keys is what array_filter leaves.
            ->setAliases([1 => 'acme-hi'])
            ->setDescription('Greets from the acme plugin')
            ->addArgument('who', InputArgument::OPTIONAL, 'Who to greet', 'world')
            ->addOption('shout', null, InputOption::VALUE_NONE, 'Greets loudly');
    }

    protected function execute(InputInterface $input, OutputInterface $output)
    {
        // Composer never changes into COMPOSER_HOME, so a global plugin's command runs where the user is.
        $output->writeln(is_file(getcwd().'/composer.json') ? 'cwd has composer.json' : 'cwd has no composer.json');
        // Outside a project, Composer exits inside requireComposer: neither block below runs.
        try {
            $name = $this->requireComposer()->getPackage()->getName();
        } catch (\Throwable $e) {
            $output->writeln('acme-hello caught '.get_class($e));
            throw $e;
        } finally {
            $output->writeln('acme-hello finally');
        }
        $greeting = 'hello '.$input->getArgument('who').' from '.$name;
        $output->writeln($input->getOption('shout') ? strtoupper($greeting) : $greeting);
        $this->getIO()->writeError('acme-hello done');

        return $input->getArgument('who') === 'nobody' ? 3 : 0;
    }
}
