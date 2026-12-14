package project

import (
	"io"
	"path/filepath"

	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/platform"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/store"
)

// ScriptOptions are what the command gives the root package's scripts.
type ScriptOptions struct {
	// Pico is the running executable, which @composer and "composer ..." commands run.
	Pico   string
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// Interactive and Terminal let a script's process use the terminal.
	Interactive, Terminal bool
	// NoScripts is --no-scripts.
	NoScripts bool
	// Retry is the command line that runs the command again without scripts.
	Retry string
}

// Scripts is the project's event dispatcher, created with the first call. Close stops its PHP host.
func (p *Project) Scripts() (*script.Dispatcher, error) {
	if p.scripts != nil {
		return p.scripts, nil
	}
	binDir, err := p.setting("bin-dir")
	if err != nil {
		return nil, err
	}
	timeout, err := p.Config.Get("process-timeout", 0)
	if err != nil {
		return nil, err
	}
	env := script.NewEnvironment(p.Environ)
	php := platform.FindPHP(env.Lookup)
	if p.ScriptRun.Pico != "" {
		env.Set("COMPOSER_BINARY", p.ScriptRun.Pico)
	}
	storeDir, _ := store.DefaultDir(p.Getenv)
	host := p.Host
	if host == nil {
		host = &script.Host{}
	}
	if host.RuntimeDir == "" {
		// What PHP prints itself goes through the IO, which the command's own output shares.
		host.RuntimeDir, host.Stdin = script.RuntimeDir(storeDir, store.FormatVersion), p.ScriptRun.Stdin
		host.Stdout, host.Stderr = ioWriter(p.IO.WriteRaw), ioWriter(p.IO.WriteErrorRaw)
	}
	d := &script.Dispatcher{
		Ctx: p.Ctx, IO: p.IO, Scripts: p.Root.Data().Scripts, Binaries: phpStrings(p.Root.Data().Binaries),
		Dir: p.Dir, BinDir: absolute(p.Dir, binDir), HostDir: p.HostDir, Env: env, Pico: p.ScriptRun.Pico, PHP: php,
		PHPIni:  p.phpIni,
		Timeout: int(phpjson.ToInt(timeout)), Interactive: p.ScriptRun.Interactive, Terminal: p.ScriptRun.Terminal,
		Stdin: p.ScriptRun.Stdin, Stdout: p.ScriptRun.Stdout, Stderr: p.ScriptRun.Stderr,
		RunScripts: !p.ScriptRun.NoScripts, PHPCode: host, Retry: p.ScriptRun.Retry, Composers: composerLoader{p},
		Autoload: p.Root.Data().Autoload,
	}
	d.SkipFromEnvironment()
	p.scripts, p.scriptHost = d, host
	p.shareHeldLock()
	return d, nil
}

// lockProject takes the project lock and tells the scripts that run meanwhile that this Pico holds it.
func (p *Project) lockProject() (store.Unlock, error) {
	unlock, err := install.LockProject(p.Ctx, p.VendorDir)
	if err != nil {
		return nil, err
	}
	p.heldLock = install.ProjectLockPath(p.VendorDir)
	p.shareHeldLock()
	return func() error {
		p.heldLock = ""
		p.shareHeldLock()
		return unlock()
	}, nil
}

// shareHeldLock puts the held project lock in the scripts' environment, or the one a parent Pico holds.
func (p *Project) shareHeldLock() {
	if p.scripts == nil {
		return
	}
	held := p.heldLock
	if held == "" && p.Getenv != nil {
		held, _ = p.Getenv(install.HeldLockEnv)
	}
	if held == "" {
		p.scripts.Env.Unset(install.HeldLockEnv)
		return
	}
	p.scripts.Env.Set(install.HeldLockEnv, held)
}

// Close stops what the command started for scripts.
func (p *Project) Close() error {
	if p.scriptHost == nil {
		return nil
	}
	return p.scriptHost.Close()
}

// phpIni is the probed PHP's ini values @php passes on.
func (p *Project) phpIni() (map[string]string, error) {
	facts, err := p.platformFacts()
	if err != nil || facts == nil {
		return nil, err
	}
	return facts.Ini, nil
}

func phpStrings(list *phpjson.Array) []string {
	if list == nil {
		return nil
	}
	values := make([]string, 0, list.Len())
	for _, key := range list.Keys() {
		value, _ := list.Get(key)
		values = append(values, phpjson.ToString(value))
	}
	return values
}

func absolute(dir, path string) string {
	if filepath.IsAbs(path) {
		return path
	}
	return filepath.Join(dir, path)
}

// ioWriter writes through one of the IO's raw writers.
type ioWriter func(string)

func (w ioWriter) Write(data []byte) (int, error) {
	w(string(data))
	return len(data), nil
}
