package phpruntime

import (
	"bytes"
	"encoding/base64"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// The embedded files must be the pinned PHAR's own copies, which Composer writes into vendor/composer.
func TestFilesMatchThePinnedPhar(t *testing.T) {
	files := map[string][]byte{"LICENSE": License, "src/Composer/Autoload/ClassLoader.php": ClassLoader, "src/Composer/InstalledVersions.php": InstalledVersions}
	for name, embedded := range files {
		var encoded string
		testphp.Composer(t, `echo json_encode(base64_encode(file_get_contents('phar://composer.phar/'.$input)));`, name, &encoded)
		want, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(want, embedded) {
			t.Errorf("%s differs from the pinned PHAR's copy", name)
		}
	}
}
