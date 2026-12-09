# Install Pico

This archive holds the `pico` executable for one OS and architecture, its MIT license, and `THIRD_PARTY_NOTICES.md` with the licenses of the software built into it. Neither Go nor PHP is needed to install it.

Before you run the executable, compare the archive's SHA-256 hash with its line in `checksums.txt` from the same release. The checksum detects a damaged or changed download. It does not prove who published the file.

## Linux and macOS

```shell
mkdir -p ~/.local/bin
mv pico ~/.local/bin/
```

If `~/.local/bin` is not on your `PATH`, add `export PATH="$HOME/.local/bin:$PATH"` to your shell configuration and open a new terminal.

The binary is not signed or notarized. If macOS blocks it after a browser download, run `xattr -d com.apple.quarantine ~/.local/bin/pico`, or allow it under System Settings > Privacy & Security.

## Next steps

Run `pico --version` to check the install and `pico list` to see the commands.

The full guide is at https://picophp.dev/getting-started/installation
