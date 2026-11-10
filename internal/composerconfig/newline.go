package composerconfig

import "runtime"

// newline is PHP_EOL.
var newline = map[bool]string{true: "\r\n", false: "\n"}[runtime.GOOS == "windows"]
