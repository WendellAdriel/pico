package authfile

import (
	"bytes"
	"os"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// JSONName is the project's auth.json, which pico auth-export writes from pico.auth.yaml for Composer.
const JSONName = "auth.json"

// Export is auth as Composer writes auth.json.
func Export(auth *phpjson.Array) []byte {
	if auth.Len() == 0 {
		return []byte("{}\n")
	}
	return []byte(phpjson.MustEncode(auth, phpjson.ComposerFlags) + "\n")
}

// WriteExport writes auth to dir's auth.json, readable by its owner only, and adds auth.json to dir's
// .gitignore. It reports whether .gitignore changed.
func WriteExport(dir string, auth *phpjson.Array) (bool, error) {
	path := filepath.Join(dir, JSONName)
	if err := fsutil.SafeFilePutContents(path, Export(auth), 0o600); err != nil {
		return false, err
	}
	// A replaced file keeps its mode, which may let others read it.
	if err := os.Chmod(path, 0o600); err != nil {
		return false, err
	}
	return Ignore(dir, JSONName)
}

// IsExport reports whether dir's auth.json holds what its pico.auth.yaml holds, as auth-export wrote it.
func IsExport(dir string) bool {
	yamlData, err := os.ReadFile(filepath.Join(dir, FileName)) // #nosec G304 -- the project's credentials file.
	if err != nil {
		return false
	}
	auth, err := Read(yamlData)
	if err != nil {
		return false
	}
	data, err := os.ReadFile(filepath.Join(dir, JSONName)) // #nosec G304 -- the project's auth.json.
	if err != nil {
		return false
	}
	current, err := phpjson.Decode(data, false)
	if err != nil {
		return false
	}
	exported, err := phpjson.Decode(Export(auth), false)
	return err == nil && bytes.Equal([]byte(phpjson.MustEncode(current, 0)), []byte(phpjson.MustEncode(exported, 0)))
}
