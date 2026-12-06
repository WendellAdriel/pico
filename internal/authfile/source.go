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

// Source edits pico.auth.yaml for pico config, as Composer's JsonConfigSource edits auth.json, under
// Composer's names (http-basic.example.org). Creating the file adds it to .gitignore. Global sets the
// global auth.yaml's name and header instead.
type Source struct {
	Path   string
	Global bool
}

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
		return fmt.Errorf("%s is not a credential setting %s can hold", name, filepath.Base(s.Path))
	}
	auth := phpjson.NewArray()
	data, err := os.ReadFile(s.Path) // #nosec G304 -- a credentials file.
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !s.Global {
			if _, err := Ignore(filepath.Dir(s.Path), FileName); err != nil {
				return err
			}
		}
	case err != nil:
		return err
	default:
		if auth, err = ReadAs(filepath.Base(s.Path), data); err != nil {
			return err
		}
	}
	hosts, ok := auth.GetString(setting)
	if !ok {
		hosts = phpjson.NewArray()
		auth.SetString(setting, hosts)
	}
	change(hosts.(*phpjson.Array), host)
	header := projectHeader
	if s.Global {
		header = GlobalHeader
	}
	out, err := WriteAs(auth, header)
	if err != nil {
		return err
	}
	return fsutil.SafeFilePutContents(s.Path, out, 0o600)
}
