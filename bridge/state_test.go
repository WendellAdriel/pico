package bridge_test

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

// PHP reuses the id of a freed object, so a service replaced twice may get the id of the first one.
func TestAServiceReplacedTwiceIsAChange(t *testing.T) {
	state, err := filepath.Abs("ComposerState.php")
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Untouched, Replaced, Deprecated []string }
	testphp.Composer(t, `
		$deprecated = [];
		set_error_handler(function (int $level, string $message, string $file) use (&$deprecated, $input): bool {
			if ($level === E_DEPRECATED && $file === $input['state']) {
				$deprecated[] = $message;
			}
			return false;
		});
		require $input['state'];
		$io = new Composer\IO\NullIO();
		$composer = Composer\Factory::create($io, ['name' => 'acme/app'], true);
		$archives = function () use ($composer) {
			return new Composer\Package\Archiver\ArchiveManager($composer->getDownloadManager(), $composer->getLoop());
		};
		$changes = function (Pico\Bridge\ComposerState $before) use ($composer): array {
			return array_column($before->changes($composer, 'acme/plugin'), 'change');
		};
		$composer->setArchiveManager($archives());
		$before = Pico\Bridge\ComposerState::capture($composer);
		$untouched = $changes($before);
		$composer->setArchiveManager($archives());
		$composer->setArchiveManager($archives());
		echo json_encode(['untouched' => $untouched, 'replaced' => $changes($before), 'deprecated' => $deprecated]);`,
		map[string]string{"state": state}, &got)

	if len(got.Untouched) != 0 {
		t.Errorf("untouched services: %q, want no change", got.Untouched)
	}
	if want := []string{"replaced the archive manager"}; !slices.Equal(got.Replaced, want) {
		t.Errorf("archive manager replaced twice: %q, want %q", got.Replaced, want)
	}
	if len(got.Deprecated) != 0 {
		t.Errorf("deprecations in ComposerState.php: %q", got.Deprecated)
	}
}
