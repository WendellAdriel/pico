package composerconfig

import "testing"

// Composer's Windows lookups, from Factory::getHomeDir, getCacheDir and getDataDir and Platform::expandPath.
func TestWindowsHomeCacheAndDataDirectories(t *testing.T) {
	env := map[string]string{"APPDATA": `C:\Users\me\AppData\Roaming\`, "LOCALAPPDATA": `C:\Users\me\AppData\Local`, "USERPROFILE": `C:\Users\me`}
	f := &Factory{Env: func(name string) (string, bool) { v, ok := env[name]; return v, ok }, Environ: func() []string { return nil }}
	home, err := f.HomeDir()
	if err != nil || home != "C:/Users/me/AppData/Roaming/Composer" {
		t.Errorf("home %q, %v", home, err)
	}
	if cache, _ := f.cacheDir(home); cache != "C:/Users/me/AppData/Local/Composer" {
		t.Errorf("cache %q", cache)
	}
	if data, _ := f.dataDir(home); data != home {
		t.Errorf("data %q", data)
	}
	if expanded, _ := f.Env.ExpandPath("$HOME/x"); expanded != `C:\Users\me/x` {
		t.Errorf("expanded %q", expanded)
	}
	delete(env, "LOCALAPPDATA")
	if cache, _ := f.cacheDir(home); cache != home+"/cache" {
		t.Errorf("cache without LOCALAPPDATA %q", cache)
	}
	delete(env, "APPDATA")
	if _, err := f.HomeDir(); err == nil || err.Error() != "The APPDATA or COMPOSER_HOME environment variable must be set for Pico to run correctly" {
		t.Errorf("error %v", err)
	}
}
