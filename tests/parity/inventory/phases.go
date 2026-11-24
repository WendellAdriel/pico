package inventory

import "strings"

// commandPhases maps each Composer command to the plan phase that delivers it. Unlisted commands land in Phase 12.
var commandPhases = map[string]int{
	"help": 2, "list": 2, "config": 3,
	"install": 9, "update": 9, "require": 9, "remove": 9, "reinstall": 9, "dump-autoload": 9,
	"check-platform-reqs": 9, "validate": 9, "show": 9,
	"run-script": 10,
	"audit":      11, "policy": 11,
}

// alphaDeferred lists repository and downloader types the plan schedules after the alpha (Phase 12).
var alphaDeferred = map[string]bool{"svn": true, "hg": true, "fossil": true, "perforce": true}

var archiveDownloaders = map[string]bool{"zip": true, "tar": true, "gzip": true, "xz": true, "rar": true, "phar": true, "file": true}

// pluginEvents are dispatched to plugins and installers rather than root scripts (Phase 11).
var pluginEvents = map[string]bool{
	"init": true, "command": true, "pre-file-download": true, "post-file-download": true,
	"pre-command-run": true, "pre-pool-create": true,
}

// laterCommandEvents are dispatched by commands that land in Phase 12.
var laterCommandEvents = map[string]bool{
	"pre-status-cmd": true, "post-status-cmd": true, "pre-archive-cmd": true, "post-archive-cmd": true,
	"post-create-project-cmd": true, "post-root-package-install": true,
}

// DefaultPhase picks the owning phase for a new row, following the plan's traceability table.
func DefaultPhase(area, name string) int {
	switch area {
	case "commands":
		return commandPhase(name)
	case "command-aliases", "command-arguments", "command-options":
		command, _, _ := strings.Cut(name, " ")
		return commandPhase(command)
	case "global-options":
		return 2
	case "manifest", "config", "environment":
		return 3
	case "repositories":
		if alphaDeferred[name] {
			return 12
		}
		return 5
	case "downloaders":
		if alphaDeferred[name] {
			return 12
		}
		if archiveDownloaders[name] {
			return 7
		}
		return 8
	case "installers":
		if name == "PluginInstaller" {
			return 11
		}
		return 8
	case "events":
		if pluginEvents[name] {
			return 11
		}
		if laterCommandEvents[name] {
			return 12
		}
		return 10
	case "lock", "runtime":
		return 8
	}
	return 0
}

func commandPhase(command string) int {
	if phase, ok := commandPhases[command]; ok {
		return phase
	}
	return 12
}
