package fsutil

import "os"

// Umask is 0 on Windows, where PHP's umask() also returns 0.
func Umask() os.FileMode { return 0 }
