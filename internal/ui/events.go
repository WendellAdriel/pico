package ui

// EventKind names a step of a dependency command, so a View can draw it in Pico's design.
type EventKind int

const (
	EventLoadingRepositories EventKind = iota + 1
	EventResolving
	EventLockUnchanged
	EventLockOperations
	EventLockOperation
	EventLockWritten
	EventInstallingFromLock
	EventPlatformChecked
	EventNothingToInstall
	EventPackageOperations
	EventDownloading
	EventPackageOperation
	EventAutoload
	EventManifestUpdated
	EventRunningUpdate
	EventPatchesResolving
	EventPatchesLock
	EventPatching
	// EventPatched has no Composer line: it tells a View that a package's patches applied.
	EventPatched
	// EventPatchFolder is patch's result: Row.Name was copied to File, and Row.Note is the command that saves it.
	EventPatchFolder
	// EventPatchWritten is patch-commit's patch file, File.
	EventPatchWritten
	// EventFetched has no Composer line: Row.Name's files are ready, FromStore when the store already had them.
	EventFetched
	// EventSolverProblems is a failed resolution: Text is Composer's error line and Detail its problem text.
	EventSolverProblems
	// EventScript runs a script: Text is Composer's "> " line, ScriptEvent the event and Script what runs.
	EventScript
	// EventAuditSkipped means there was nothing to audit. A View draws nothing, as for a clean audit.
	EventAuditSkipped
	// EventVersionChosen is the constraint Row.To chosen for Row.Name, which had none.
	EventVersionChosen
)

// Row actions for package events.
const (
	ActionInstall   = "install"
	ActionLock      = "lock"
	ActionUpgrade   = "upgrade"
	ActionDowngrade = "downgrade"
	ActionRemove    = "remove"
	ActionAlias     = "alias"
	// ActionReinstall is a removal and an install of the same package, drawn as one row.
	ActionReinstall = "reinstall"
)

// PackageRow is one package in an operation list. From is empty unless the version changes.
type PackageRow struct {
	Action string
	Name   string
	From   string
	To     string
	// Note is what happened besides the version change, such as "Extracting archive".
	Note string
}

// Event is a step a dependency command reports. Text is Composer's line for it, printed unchanged when
// no View draws the command.
type Event struct {
	Kind      EventKind
	Verbosity Verbosity
	Text      string
	Row       PackageRow
	// Installs, Updates and Removals count the operations of EventLockOperations and EventPackageOperations.
	Installs, Updates, Removals int
	// File is the manifest of EventManifestUpdated, the lock of EventPatchesLock, or the path of a patch event.
	File string
	// Stdout prints Text on stdout, where Composer writes the line.
	Stdout bool
	// Dev is set on EventInstallingFromLock when require-dev packages are installed, and Optimized on EventAutoload.
	Dev, Optimized bool
	// FromStore is set on EventFetched when no download was needed.
	FromStore bool
	// DownloadOnly is set on EventPackageOperations when the operations only fetch packages.
	DownloadOnly bool
	// Detail prints after Text at normal verbosity, as the problem text of EventSolverProblems does.
	Detail string
	// Problems are each solver problem in Pico's plain sentences, and Hints the Try steps, as markup.
	Problems [][]string
	Hints    []string
	// ScriptEvent and Script name the event and the command or callback of EventScript.
	ScriptEvent, Script string
}

// View draws a command's events and messages in Pico's terminal design.
type View interface {
	Event(e Event)
	// Message receives every other stderr line, with Composer's tags, so the View keeps them in order.
	Message(v Verbosity, message string)
	// Notice receives warnings and errors that have Pico's card.
	Notice(v Verbosity, n Notice)
	// Close ends the drawing, such as a live progress area, before the command returns. failed skips
	// the summary, since the command's error follows.
	Close(failed bool)
}

// Pause stops the View's live status line while a child process uses the terminal, and returns the function
// that starts it again. Without a live View it does nothing.
func (o *IO) Pause() (resume func()) {
	if pauser, ok := o.View.(interface{ Pause() func() }); ok {
		return pauser.Pause()
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.endStatus()
	return func() {}
}

// Emit reports a step: to the View when one draws this command, or as Composer's line otherwise.
func (o *IO) Emit(e Event) {
	if e.Verbosity == 0 {
		e.Verbosity = Normal
	}
	if e.Verbosity > o.Verbosity {
		return
	}
	if o.View != nil {
		o.View.Event(e)
		return
	}
	if e.Text == "" {
		return
	}
	if e.Stdout {
		o.WriteAt(e.Verbosity, e.Text)
		return
	}
	if e.Kind == EventScript {
		// The line shows what runs, so Pico's wording never changes it.
		o.mu.Lock()
		defer o.mu.Unlock()
		o.endStatus()
		o.releaseHeld()
		o.afterCard, o.headerLast = false, false
		text := e.Text
		if o.DrawsCards() && e.Script != "" {
			mark := "›"
			if o.ASCII {
				mark = ">"
			}
			text = Indent + "<pico-accent>" + mark + "</pico-accent> <pico-name>" + Escape(e.ScriptEvent) + "</pico-name> <pico-muted>" + Escape(e.Script) + "</pico-muted>"
		}
		write(o.Err, Format(text, o.ErrDecorated)+"\n")
		return
	}
	o.WriteErrorAt(e.Verbosity, e.Text)
	if e.Detail != "" {
		o.WriteErrorAt(Normal, e.Detail)
	}
}
