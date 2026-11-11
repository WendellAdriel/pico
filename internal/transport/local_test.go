package transport

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

type localResult struct {
	Body   string `json:"body"`
	Status int    `json:"status"`
	Error  string `json:"error"`
	Code   int    `json:"code"`
}

// HttpDownloader reads URLs that are not http(s) with file_get_contents, so local paths and
// file:// URLs work as repository URLs.
func TestLocalURLsMatchComposer(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "packages.json")
	if err := os.WriteFile(file, []byte(`{"packages":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	urls := []string{file, "file://" + file, filepath.Join(dir, "missing.json"), "?pagelen=100&fields=x%2Cy", "file://" + filepath.Join(dir, "missing.json")}
	var want []localResult
	testphp.Composer(t, `
		$http = Composer\Factory::createHttpDownloader(new Composer\IO\NullIO(), new Composer\Config(false));
		$out = [];
		foreach ($input as $url) {
			try {
				$r = $http->get($url);
				$out[] = ['body' => $r->getBody(), 'status' => $r->getStatusCode(), 'error' => '', 'code' => 0];
			} catch (\Exception $e) {
				$out[] = ['body' => '', 'status' => 0, 'error' => $e->getMessage(), 'code' => $e->getCode()];
			}
		}
		echo json_encode($out);`, urls, &want)
	f := newFixture(t, Settings{}, nil, nil)
	for i, url := range urls {
		got := localResult{}
		resp, err := f.downloader.Get(t.Context(), url, Options{})
		if err != nil {
			got.Error, got.Code = err.Error(), StatusCode(err)
		} else {
			got.Body, got.Status = string(resp.Body), resp.StatusCode
		}
		if got != want[i] {
			t.Errorf("Get(%q) = %+v, Composer %+v", url, got, want[i])
		}
	}
}
