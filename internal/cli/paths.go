package cli

import (
	"path/filepath"
	"strings"
)

// tildePath writes the user's home directory as ~ at the start of path.
func tildePath(env *Env, path string) string {
	home, _ := env.Getenv("HOME")
	home = strings.TrimRight(home, "/")
	if home == "" {
		return path
	}
	if rel, err := filepath.Rel(home, path); err == nil && filepath.IsLocal(rel) {
		return filepath.Join("~", rel)
	}
	if path == home {
		return "~"
	}
	return path
}

// shortPath is displayPath, with the home directory written as ~ for a path outside the project.
func shortPath(c *Context, path string) string {
	shown := displayPath(c, path)
	// The working directory itself reads better by its name than as ".".
	if shown == "." {
		shown = path
	}
	home, _ := c.Env.Getenv("HOME")
	if home != "" && filepath.IsAbs(shown) {
		if rel, err := filepath.Rel(home, shown); err == nil && filepath.IsLocal(rel) {
			return filepath.Join("~", rel)
		}
	}
	return shown
}

// displayPath is path relative to the working directory when it is inside it.
func displayPath(c *Context, path string) string {
	if rel, err := filepath.Rel(getwd(c.Env), path); err == nil && filepath.IsLocal(rel) {
		return rel
	}
	return path
}
