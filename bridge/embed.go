// Package bridge holds the PHP host of Pico's plugin and script bridge (decision 0004).
package bridge

import "embed"

// Files are the host's PHP files.
//
//go:embed *.php
var Files embed.FS
