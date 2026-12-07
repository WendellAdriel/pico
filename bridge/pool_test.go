package bridge_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// After pre-pool-create, the host answers Go with the place of each package Go sent that no listener
// changed, so Go keeps its own, and with a dump of any other. Reading a package, dates included, as
// listeners such as laravel/vet do, changes nothing.
func TestThePoolComesBackAsPlacesUnlessEdited(t *testing.T) {
	host, err := filepath.Abs("ComposerHost.php")
	if err != nil {
		t.Fatal(err)
	}
	packages := []map[string]any{
		{"name": "acme/a", "version": "1.0.0", "time": "2024-01-02 03:04:05", "require": map[string]string{"acme/b": "^2.0"}},
		{"name": "acme/b", "version": "2.0.0", "time": "2024-02-03 04:05:06"},
		{"name": "acme/c", "version": "3.0.0"},
	}
	var got struct{ Untouched, Edited, Added []json.RawMessage }
	testphp.Composer(t, `
		require $input['host'];
		$host = (new ReflectionClass(Pico\Bridge\ComposerHost::class))->newInstanceWithoutConstructor();
		$call = function (string $name, ...$args) use ($host) {
			$method = new ReflectionMethod($host, $name);
			$method->setAccessible(true);
			return $method->invoke($host, ...$args);
		};
		$loader = new Composer\Package\Loader\ArrayLoader();
		$packages = array_map([$loader, 'load'], $input['packages']);
		$call('rememberPool', $packages);
		foreach ($packages as $package) {
			$package->getReleaseDate();
			$package->getRequires();
		}
		$untouched = $call('poolPackages', $packages);
		$packages[1]->setExtra(['edited' => true]);
		$edited = $call('poolPackages', $packages);
		$added = $call('poolPackages', array_merge([$loader->load(['name' => 'acme/new', 'version' => '1.0.0'])], $packages));
		echo json_encode(['untouched' => $untouched, 'edited' => $edited, 'added' => $added]);`,
		map[string]any{"host": host, "packages": packages}, &got)

	if want := "[0 1 2]"; texts(got.Untouched) != want {
		t.Errorf("untouched pool: %s, want the places %s", texts(got.Untouched), want)
	}
	if texts(got.Edited[:1]) != "[0]" || texts(got.Edited[2:]) != "[2]" || !isDump(got.Edited[1], "acme/b") {
		t.Errorf("edited pool: %s, want 0, a dump of acme/b, 2", texts(got.Edited))
	}
	if len(got.Added) != 4 || !isDump(got.Added[0], "acme/new") || texts(got.Added[1:2]) != "[0]" || !isDump(got.Added[2], "acme/b") || texts(got.Added[3:]) != "[2]" {
		t.Errorf("pool with an added package: %s, want dumps of acme/new and the edited acme/b, and the other places", texts(got.Added))
	}
}

func texts(list []json.RawMessage) string {
	out := "["
	for i, raw := range list {
		if i > 0 {
			out += " "
		}
		out += string(raw)
	}
	return out + "]"
}

func isDump(raw json.RawMessage, name string) bool {
	var dump struct{ Name string }
	return json.Unmarshal(raw, &dump) == nil && dump.Name == name
}
