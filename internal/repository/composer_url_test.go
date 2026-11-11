package repository

import (
	"os"
	"runtime"
	"testing"

	"github.com/WendellAdriel/pico/internal/composerconfig"
	"github.com/WendellAdriel/pico/internal/phpjson"
	"github.com/WendellAdriel/pico/internal/testphp"
)

const composerURLScript = `
use Composer\Config;
use Composer\IO\NullIO;
use Composer\Repository\ComposerRepository;
use Composer\Util\HttpDownloader;
$config = new Config(false);
$config->merge(['config' => ['cache-repo-dir' => '/cache']]);
$io = new NullIO();
$out = [];
foreach ($input as $url) {
	try {
		$repo = new ComposerRepository(['url' => $url], $io, $config, new HttpDownloader($io, $config));
		$read = function ($name) use ($repo) { $p = new ReflectionProperty(ComposerRepository::class, $name); $p->setAccessible(true); return $p->getValue($repo); };
		$jsonUrl = new ReflectionMethod(ComposerRepository::class, 'getPackagesJsonUrl');
		$jsonUrl->setAccessible(true);
		$out[] = ['name' => $repo->getRepoName(), 'base' => $repo->getBaseUrl(), 'json' => $jsonUrl->invoke($repo), 'cache' => $read('cache')->getRoot(), 'config' => $repo->getRepoConfig()['url']];
	} catch (\Exception $e) {
		$out[] = ['error' => $e->getMessage()];
	}
}
echo json_encode($out, JSON_UNESCAPED_SLASHES);
`

func TestComposerRepositoryURLsMatchComposer(t *testing.T) {
	dir := t.TempDir()
	inputs := []string{
		"packagist.org", "https://packagist.org/", "HTTPS://Packagist.Org", "http://packagist.org//", "https?://example.org/repo/packages.json?x=1#f",
		"example.org/repo", dir, dir + "/", "http://u:p@h.example/x/", "https://h.example/a.json", "https://h.example/dir/p.json/x",
		"file:///tmp/x/", "", "/", "//h", "https://h.example/x?y=/a.json", "https://h.example\\a\\b.json", "https://h.example/é/ok", "a.b://c",
		"https://h.example/p.json\n", "1://x", "ht tp://x",
	}
	var want []map[string]string
	testphp.ComposerEnv(t, composerURLScript, []string{"PATH=" + os.Getenv("PATH"), "HOME=" + t.TempDir()}, inputs, &want)
	config := composerconfig.New(func(string) (string, bool) { return "", false }, false, t.TempDir())
	values, _ := phpjson.DecodeString(`{"config":{"cache-repo-dir":"/cache"}}`, true)
	if err := config.Merge(values, "test"); err != nil {
		t.Fatal(err)
	}
	for i, input := range inputs {
		if runtime.GOOS == "windows" && input == "//h" {
			// PHP's realpath gives `\\H` for a bare UNC server on Windows and Pico keeps `\\h`; no repository lives there.
			continue
		}
		got := map[string]string{}
		repo, err := NewComposer(t.Context(), phpjson.Pair("url", input), &quietIO{}, config, nil)
		if err != nil {
			got["error"] = err.Error()
		} else {
			got = map[string]string{"name": repo.Name(), "base": repo.BaseURL(), "json": repo.packagesJSONURL(), "cache": repo.cache.Root(), "config": phpjson.ToString(get(repo.Config(), "url"))}
		}
		if !sameJSON(mustJSON(t, got), mustJSON(t, want[i])) {
			t.Errorf("%q:\n pico     %v\n composer %v", input, got, want[i])
		}
	}
}
