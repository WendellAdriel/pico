package packages

import (
	"encoding/base64"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// ValidSPDXLicense answers as SpdxLicenses::validate does for identifiers and expressions.
func TestValidSPDXLicenseMatchesComposer(t *testing.T) {
	licenses := []string{
		"MIT", "mit", "GPL-2.0+", "GPL-2.0-or-later", "Apache-2.0 ", " MIT", "MIT\n", "MIT\n\n", "",
		"NONE", "noassertion", "LicenseRef-My.Own-1", "DocumentRef-doc:LicenseRef-x", "DocumentRef-doc:", "LicenseRef-",
		"MIT OR Apache-2.0", "(MIT OR Apache-2.0)", "( MIT  and\tBSD-3-Clause )", "MIT OR", "MIT ORApache-2.0",
		"GPL-2.0-only WITH Classpath-exception-2.0", "GPL-2.0-only WITH MIT", "GPL-2.0+ WITH Classpath-exception-2.0",
		"(LGPL-2.1-only OR MIT) AND (BSD-3-Clause OR (Apache-2.0 WITH LLVM-exception))", "((MIT)", "(MIT))",
		"MIT AND (", "Apache-2.0+", "MIT+", "MIT +", "LicenseRef-é", "LicenseRef-\xc3\xa9", "LicenseRef-\xaa",
		"proprietary", "BSD-3-Clause-Clear", "BSD-3-Clause-Cleared", "AGPL-3.0", "foo", "MIT/X11",
		"LicenseRef-\xb2", "LicenseRef-\xd7", "LicenseRef-\xff",
	}
	// Base64 keeps bytes that are not UTF-8 intact on the way to PHP.
	encoded := make([]string, len(licenses))
	for i, license := range licenses {
		encoded[i] = base64.StdEncoding.EncodeToString([]byte(license))
	}
	var want []bool
	testphp.Composer(t, `
		$validator = new Composer\Spdx\SpdxLicenses();
		$out = [];
		foreach ($input as $license) {
			$out[] = $validator->validate(base64_decode($license));
		}
		echo json_encode($out);
	`, encoded, &want)
	for i, license := range licenses {
		if got := ValidSPDXLicense(license); got != want[i] {
			t.Errorf("ValidSPDXLicense(%q) = %v, Composer says %v", license, got, want[i])
		}
	}
}
