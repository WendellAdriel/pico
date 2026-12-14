// Package phpruntime holds the PHP files Composer copies into every project's vendor/composer directory,
// taken unchanged from the pinned Composer 2.11.4 PHAR (MIT, see files/LICENSE). Packages call these
// classes directly, so their bytes must match what Composer installs.
package phpruntime

import _ "embed"

var (
	//go:embed files/ClassLoader.php
	ClassLoader []byte
	//go:embed files/InstalledVersions.php
	InstalledVersions []byte
	//go:embed files/LICENSE
	License []byte
)
