package authfile

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WendellAdriel/pico/internal/fsutil"
	"github.com/WendellAdriel/pico/internal/phpjson"
)

// Source edits pico.auth.yaml for pico config, as Composer's JsonConfigSource edits the project's auth.json.
// Names are Composer's: a credential setting and a host, such as http-basic.example.org. Creating the
// file adds it to .gitignore.
type Source struct{ Path string }

// AddConfigSetting sets one host's credential.
func (s Source) AddConfigSetting(name string, value any) error {
	return s.edit(name, func(hosts *phpjson.Array, host string) { hosts.SetString(host, value) })
}

// RemoveConfigSetting removes one host's credential.
func (s Source) RemoveConfigSetting(name string) error {
	return s.edit(name, func(hosts *phpjson.Array, host string) { hosts.DeleteString(host) })
}

func (s Source) edit(name string, change func(hosts *phpjson.Array, host string)) error {
	setting, host, _ := strings.Cut(name, ".")
	if !slices.Contains(CredentialKeys, setting) || host == "" {
		return fmt.Errorf("%s is not a credential setting %s can hold", name, FileName)
	}
	auth := phpjson.NewArray()
	data, err := os.ReadFile(s.Path) // #nosec G304 -- the project's credentials file.
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, err := Ignore(filepath.Dir(s.Path)); err != nil {
			return err
		}
	case err != nil:
		return err
	default:
		if auth, err = Read(data); err != nil {
			return err
		}
	}
	hosts, ok := auth.GetString(setting)
	if !ok {
		hosts = phpjson.NewArray()
		auth.SetString(setting, hosts)
	}
	change(hosts.(*phpjson.Array), host)
	out, err := Write(auth)
	if err != nil {
		return err
	}
	return fsutil.SafeFilePutContents(s.Path, out, 0o600)
}
