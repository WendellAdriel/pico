package vcs

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// Stub VCS binaries: each succeeds only for the inputs the test marks with "ok", and svn prints the
// credential errors that count as a repository.
var deferredStubs = map[string]string{
	"hg":     "case \"$1\" in summary) [ -d .hg ];; identify) case \"$3\" in *hgok*) exit 0;; esac; exit 1;; *) exit 1;; esac\n",
	"fossil": "[ \"$1\" = info ] && [ -f .fslckout ]\n",
	"svn": "case \"$4\" in *svnok*) exit 0;; *svnauth*) echo 'svn: E170001: Authentication Failed' >&2;; " +
		"*svnold*) echo 'svn: AUTHORIZATION FAILED: x' >&2;; esac; exit 1\n",
	"p4": "case \"$2\" in *p4ok*) exit 0;; esac; exit 1\n",
}

func TestDeferredDriverSupportsMatchComposer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stub binaries are shell scripts")
	}
	base := t.TempDir()
	bin := filepath.Join(base, "bin")
	for _, dir := range []string{bin, filepath.Join(base, "hgrepo", ".hg"), filepath.Join(base, "fossilrepo"), filepath.Join(base, "plain")} {
		if err := os.MkdirAll(dir, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "fossilrepo", ".fslckout"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for name, script := range deferredStubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script), 0o700); err != nil { // #nosec G306 -- test executables.
			t.Fatal(err)
		}
	}
	environ := append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	urls := []string{
		"https://bitbucket.org/a/b", "ssh://u@bitbucket.org/x", "https://x.kilnhg.com/r", "https://x.\u212Ailnhg.com/r",
		"https://chiselapp.com/user/x", "ssh://a@fossil.example/r", "ssh://ab@fossil.example/r", "http://host/fossil/repo", "http://host/repo.fossil",
		"svn://host/r", "SVN+SSH://h/r", "https://svn.example/r", "https://\u017Fvn.example/r",
		"https://perforce.example:1666", "perforce:1666", "p4ok:1666", "p4:p4ok", "rsh:p4ok", "ssl64:[::1]:p4ok", "PERFORCE:\u212A",
		"https://example.com/hgok", "https://example.com/svnok", "https://example.com/svnauth", "https://example.com/svnold", "https://example.com/other",
		filepath.Join(base, "hgrepo"), "file://" + filepath.Join(base, "hgrepo"), filepath.Join(base, "fossilrepo"), filepath.Join(base, "plain"),
		filepath.Join(base, "missing"), filepath.Join(base, "svnok"), `C:\svnok`, "relative/svnok",
	}
	type input struct {
		URL  string `json:"url"`
		Deep bool   `json:"deep"`
	}
	var inputs []input
	for _, url := range urls {
		inputs = append(inputs, input{url, false}, input{url, true})
	}
	var want [][4]bool
	testphp.ComposerEnv(t, `
		$io = new Composer\IO\NullIO();
		$config = new Composer\Config(false);
		$out = [];
		foreach ($input as $in) {
			$out[] = array_map(fn ($driver) => $driver::supports($io, $config, $in['url'], $in['deep']), [
				Composer\Repository\Vcs\HgDriver::class, Composer\Repository\Vcs\PerforceDriver::class,
				Composer\Repository\Vcs\FossilDriver::class, Composer\Repository\Vcs\SvnDriver::class,
			]);
		}
		echo json_encode($out);`, environ, inputs, &want)

	env := &Env{Environ: environ}
	names := []string{"hg", "perforce", "fossil", "svn"}
	funcs := []func(string, bool) (bool, error){
		func(url string, deep bool) (bool, error) { return SupportsHg(t.Context(), env, url, deep) },
		func(url string, deep bool) (bool, error) { return SupportsPerforce(t.Context(), env, url, deep) },
		func(url string, deep bool) (bool, error) { return SupportsFossil(t.Context(), env, url, deep) },
		func(url string, deep bool) (bool, error) { return SupportsSvn(t.Context(), env, url, deep) },
	}
	for i, in := range inputs {
		for j, supports := range funcs {
			got, err := supports(in.URL, in.Deep)
			if err != nil || got != want[i][j] {
				t.Errorf("%s supports(%q, deep %v) = %v, %v; Composer %v", names[j], in.URL, in.Deep, got, err, want[i][j])
			}
		}
	}
}
