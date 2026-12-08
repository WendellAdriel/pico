package bridge_test

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// After pre-pool-create, the host answers Go with the place of each package Go sent that no listener
// changed, so Go keeps its own, and with a dump of any other. Reading a package, dates included, as
// listeners such as laravel/vet do, or reading constraints, changes nothing; editing an object a package holds in place, such
// as a link's constraint or the release date, is a change.
func TestThePoolComesBackAsPlacesUnlessEdited(t *testing.T) {
	host, err := filepath.Abs("ComposerHost.php")
	if err != nil {
		t.Fatal(err)
	}
	packages := []map[string]any{
		{"name": "acme/a", "version": "1.0.0", "time": "2024-01-02 03:04:05", "require": map[string]string{"acme/b": "^2.0"}},
		{"name": "acme/b", "version": "2.0.0", "time": "2024-02-03 04:05:06"},
		{"name": "acme/c", "version": "3.0.0", "time": "2024-03-04 05:06:07"},
	}
	var got struct{ Untouched, Edited, Added, InPlace, Read, Unserializable []json.RawMessage }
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
		$call('rememberPool', $packages);
		$packages[0]->getRequires()['acme/b']->getConstraint()->setPrettyString('^2.0 edited');
		$packages[2]->getReleaseDate()->modify('+1 day');
		$inPlace = $call('poolPackages', $packages);
		$packages = array_map([$loader, 'load'], $input['packages']);
		$call('rememberPool', $packages);
		$link = $packages[0]->getRequires()['acme/b'];
		(string) $link;
		$link->getConstraint()->getLowerBound();
		Composer\Semver\CompilingMatcher::match($link->getConstraint(), Composer\Semver\Constraint\Constraint::OP_EQ, '2.1.0.0');
		$read = $call('poolPackages', $packages);
		$packages[1]->setExtra(['callback' => function () {}]);
		$unserializable = $call('poolPackages', $packages);
		echo json_encode(['untouched' => $untouched, 'edited' => $edited, 'added' => $added, 'inPlace' => $inPlace,
			'read' => $read, 'unserializable' => $unserializable]);`,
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
	var dated struct{ Name, Time string }
	if len(got.InPlace) != 3 || !isDump(got.InPlace[0], "acme/a") || texts(got.InPlace[1:2]) != "[1]" ||
		json.Unmarshal(edited(got.InPlace[2]), &dated) != nil || dated.Name != "acme/c" || dated.Time != "2024-03-05T05:06:07+00:00" {
		t.Errorf("pool edited in place: %s, want a dump of acme/a, 1, and acme/c dated a day later", texts(got.InPlace))
	}
	var of struct{ Of *int }
	if json.Unmarshal(got.Edited[1], &of) != nil || of.Of == nil || *of.Of != 1 {
		t.Errorf("edited acme/b: %s, want its dump with its index 1, so Go keeps its repository", got.Edited[1])
	}
	if of.Of = nil; json.Unmarshal(got.Added[0], &of) != nil || of.Of != nil {
		t.Errorf("added acme/new: %s, want a bare dump", got.Added[0])
	}
	if want := "[0 1 2]"; texts(got.Read) != want {
		t.Errorf("pool whose constraints were only read: %s, want the places %s", texts(got.Read), want)
	}
	if len(got.Unserializable) != 3 || texts(got.Unserializable[:1]) != "[0]" || !isDump(got.Unserializable[1], "acme/b") || texts(got.Unserializable[2:]) != "[2]" {
		t.Errorf("pool with a closure in acme/b's extra: %s, want 0, a dump of acme/b, 2", texts(got.Unserializable))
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

// isDump reports whether raw is the dump of the named package, bare or, for a package Go sent, with its index.
func isDump(raw json.RawMessage, name string) bool {
	var dump struct{ Name string }
	return json.Unmarshal(edited(raw), &dump) == nil && dump.Name == name
}

// edited unwraps an edited package's {"of": index, "dump": dump}; any other value comes back as it is.
func edited(raw json.RawMessage) json.RawMessage {
	var wrapped struct{ Dump json.RawMessage }
	if json.Unmarshal(raw, &wrapped) == nil && len(wrapped.Dump) > 0 {
		return wrapped.Dump
	}
	return raw
}
