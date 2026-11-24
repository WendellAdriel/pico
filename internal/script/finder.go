package script

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// findExecutable is Symfony's ExecutableFinder::find on the scripts' PATH, with Windows' PATHEXT suffixes.
func findExecutable(name string, env *Environment, extraDir string) (string, bool) {
	path := env.Get("PATH")
	if path == "" {
		path = env.Get("Path")
	}
	dirs := filepath.SplitList(path)
	if extraDir != "" {
		dirs = append(dirs, extraDir)
	}
	suffixes := []string{""}
	if runtime.GOOS == "windows" {
		extensions := []string{".exe", ".bat", ".cmd", ".com"}
		if pathExt := env.Get("PATHEXT"); pathExt != "" {
			extensions = strings.Split(pathExt, string(os.PathListSeparator))
		}
		suffixes = append(extensions, suffixes...)
	}
	for _, suffix := range suffixes {
		for _, dir := range dirs {
			file := filepath.Join(dir, name+suffix)
			info, err := os.Stat(file)
			if err != nil || info.IsDir() {
				continue
			}
			if runtime.GOOS == "windows" || info.Mode()&0o111 != 0 {
				return file, true
			}
		}
	}
	return "", false
}
