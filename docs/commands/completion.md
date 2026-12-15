# completion

```shell
pico completion bash > /etc/bash_completion.d/pico
```

`pico completion` prints the bash completion script. Without an argument it uses the shell in `$SHELL`. Bash is the only shell supported, as in Composer. The script needs the bash-completion package, which most Linux distributions load in interactive shells. On macOS, install Homebrew's `bash` and `bash-completion@2`, because the system bash is too old.

A script printed on the terminal does nothing, so in a terminal Pico shows a card with the commands below instead. Redirected to a file or read by `eval`, the output is the script.

To try it in the current shell:

```shell
eval "$(pico completion bash)"
```

Completion suggests command names, options, installed and available packages, script names, settings and repository names, as Composer does, and also Pico's own commands such as `patch`. `pico global COMMAND` completes as that command would in `COMPOSER_HOME`. Commands that plugins add are suggested by name, but get no suggestions for their arguments and options.

`pico completion --debug` follows the completion log, which completion writes when `SYMFONY_COMPLETION_DEBUG` is set.
