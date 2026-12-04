package script

import (
	"os"
	"path/filepath"
)

// findExecutable is Symfony's ExecutableFinder::find on the scripts' PATH.
func findExecutable(name string, env *Environment, extraDir string) (string, bool) {
	path := env.Get("PATH")
	if path == "" {
		path = env.Get("Path")
	}
	dirs := filepath.SplitList(path)
	if extraDir != "" {
		dirs = append(dirs, extraDir)
	}
	for _, dir := range dirs {
		file := filepath.Join(dir, name)
		if info, err := os.Stat(file); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
			return file, true
		}
	}
	return "", false
}
