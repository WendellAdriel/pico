package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/WendellAdriel/pico/internal/install"
	"github.com/WendellAdriel/pico/internal/script"
	"github.com/WendellAdriel/pico/internal/ui"
	"github.com/WendellAdriel/pico/internal/workspace"
)

// warnMark marks an interrupted member's row.
const warnMark = "!"

// memberWaitDelay bounds the wait for a member's output once it exited, as when a process it started
// keeps the pipe open.
const memberWaitDelay = time.Second

// runMembers runs the member command in each member of order (decision 4): drawn as live rows on a color
// terminal, otherwise each member's own output in run order between marker lines on stderr.
func (r *workspaceRun) runMembers(ws *workspace.Workspace, order []*workspace.Member) error {
	start := time.Now()
	// validate's workspace check already warned about the cycles.
	cycles := ws.Cycles()
	if strings.EqualFold(r.command[0], "validate") {
		cycles = nil
	}
	for _, cycle := range cycles {
		if slices.ContainsFunc(cycle, func(m *workspace.Member) bool { return slices.Contains(order, m) }) {
			text := workspace.CycleText(cycle) + ". They run one after another in path order."
			ui.Report(r.c.IO, ui.Normal, ui.Warning("<warning>Members depend on each other: "+ui.Escape(text)+"</warning>",
				"Members depend on each other", ui.Escape(text)))
		}
	}
	var results []workspace.Result
	if r.drawsRows() {
		results = r.runDrawn(ws, order, start)
	} else {
		results = r.runPiped(ws, order, start)
	}
	if r.c.Ctx.Err() != nil {
		return &ExitError{Code: 130}
	}
	for _, result := range results {
		if result.Outcome == workspace.Failed {
			return &ExitError{Code: max(result.Code, 1)}
		}
	}
	return nil
}

// drawsRows reports whether the run draws live rows: a color terminal, neither quiet nor -vvv. Members
// get no input either way, so --no-interaction draws too and a color terminal never shows Composer's
// lines (decision 0016).
func (r *workspaceRun) drawsRows() bool {
	o := r.c.IO
	return o.ErrDecorated && o.Terminal && o.Verbosity > ui.Quiet && o.Verbosity < ui.Debug
}

// runMember runs pico with args in m's folder, its stdin empty, and returns its exit code. Canceling ctx
// passes the signal Pico received on and waits for the member to end.
func (r *workspaceRun) runMember(ctx context.Context, m *workspace.Member, args, env []string, stdout, stderr io.Writer) (int, error) {
	cmd := exec.CommandContext(context.Background(), r.c.App.path, args...) // #nosec G204 -- Pico's own executable.
	cmd.Dir = m.Dir
	cmd.Env = append(memberEnviron(r.c.Env), env...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = memberWaitDelay
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var err error
	select {
	case err = <-waited:
	case <-ctx.Done():
		signal := os.Signal(os.Interrupt)
		if cause := (script.SignalCause{}); errors.As(context.Cause(ctx), &cause) && cause.Signal != nil {
			signal = cause.Signal
		}
		_ = cmd.Process.Signal(signal)
		err = <-waited
	}
	// ErrWaitDelay means the member exited and a process it started kept the output open: its exit code stands.
	if exitErr := (*exec.ExitError)(nil); err != nil && !errors.As(err, &exitErr) && !errors.Is(err, exec.ErrWaitDelay) {
		return 0, err
	}
	if status, ok := cmd.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return 128 + int(status.Signal()), nil
	}
	return cmd.ProcessState.ExitCode(), nil
}

// memberEnviron is the environment members start with: Pico's own, without the project lock a script's
// Pico holds, since members lock their own projects, and without a parent workspace's result file.
func memberEnviron(env *Env) []string {
	return slices.DeleteFunc(slices.Clone(environOf(env)), func(pair string) bool {
		return strings.HasPrefix(pair, install.HeldLockEnv+"=") || strings.HasPrefix(pair, workspaceResultEnv+"=")
	})
}

// runPiped runs the members with their output unchanged. Each member's output is a block between a
// "> path (name): command" line and a "< path: exit N, time" line on stderr; blocks print in run order,
// the earliest unfinished one as it comes, and the others once every block before them is done.
func (r *workspaceRun) runPiped(ws *workspace.Workspace, order []*workspace.Member, start time.Time) []workspace.Result {
	o := r.c.IO
	out := &orderedOutput{io: o, blocks: make([]outputBlock, len(order))}
	command := "pico " + shellLine(r.command)
	results := ws.Run(r.c.Ctx, order, workspace.RunOptions{
		Jobs: r.jobs, KeepGoing: r.keepGoing,
		Started: func(i int) {
			out.write(i, true, "> "+order[i].Path+" ("+order[i].Name+"): "+command+"\n")
		},
		Finished: func(i int, result workspace.Result) {
			switch result.Outcome {
			case workspace.Skipped:
				out.write(i, true, "- "+order[i].Path+" ("+order[i].Name+"): skipped\n")
			case workspace.Interrupted:
				out.write(i, true, "< "+order[i].Path+": interrupted, "+ui.FormatElapsed(result.Elapsed)+"\n")
			default:
				line := "< " + order[i].Path + ": exit " + strconv.Itoa(result.Code) + ", " + ui.FormatElapsed(result.Elapsed) + "\n"
				if result.Err != nil {
					line = "< " + order[i].Path + ": " + result.Err.Error() + "\n"
				}
				out.write(i, true, line)
			}
			out.finish(i)
		},
	}, func(ctx context.Context, m *workspace.Member) (int, error) {
		i := slices.Index(order, m)
		return r.runMember(ctx, m, r.command, nil, out.writer(i, false), out.writer(i, true))
	})
	o.WriteErrorRaw("Workspace " + r.command[0] + ": " + tally(results, false) + " in " + ui.FormatElapsed(time.Since(start)) + "\n")
	return results
}

// orderedOutput prints the members' output in run order.
type orderedOutput struct {
	io     *ui.IO
	mu     sync.Mutex
	blocks []outputBlock
	// head is the earliest block not done: its output prints at once.
	head int
}

type outputBlock struct {
	chunks []outputChunk
	done   bool
}

type outputChunk struct {
	stderr bool
	data   string
}

func (p *orderedOutput) write(i int, stderr bool, data string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if i == p.head {
		p.print(outputChunk{stderr, data})
		return
	}
	p.blocks[i].chunks = append(p.blocks[i].chunks, outputChunk{stderr, data})
}

// finish marks block i done, and prints the blocks that waited for it.
func (p *orderedOutput) finish(i int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.blocks[i].done = true
	for p.head < len(p.blocks) && p.blocks[p.head].done {
		p.head++
		if p.head < len(p.blocks) {
			for _, chunk := range p.blocks[p.head].chunks {
				p.print(chunk)
			}
			p.blocks[p.head].chunks = nil
		}
	}
}

func (p *orderedOutput) print(chunk outputChunk) {
	if chunk.stderr {
		p.io.WriteErrorRaw(chunk.data)
	} else {
		p.io.WriteRaw(chunk.data)
	}
}

func (p *orderedOutput) writer(i int, stderr bool) io.Writer {
	return chunkWriter(func(data []byte) { p.write(i, stderr, string(data)) })
}

type chunkWriter func([]byte)

func (w chunkWriter) Write(data []byte) (int, error) {
	w(data)
	return len(data), nil
}

// tally counts the results: "2 succeeded, 1 failed, 1 interrupted, 1 skipped", the parts after the
// first only when not zero, styled for a terminal when styled is set.
func tally(results []workspace.Result, styled bool) string {
	var counts [4]int
	for _, result := range results {
		counts[result.Outcome]++
	}
	parts := []string{}
	for _, part := range []struct {
		outcome     workspace.Outcome
		text, style string
	}{{workspace.Succeeded, "succeeded", "pico-success"}, {workspace.Failed, "failed", "pico-danger"},
		{workspace.Interrupted, "interrupted", "pico-warning"}, {workspace.Skipped, "skipped", "pico-muted"}} {
		n := counts[part.outcome]
		if n == 0 && part.outcome != workspace.Succeeded {
			continue
		}
		text := strconv.Itoa(n) + " " + part.text
		if styled {
			text = "<" + part.style + ">" + text + "</" + part.style + ">"
		}
		parts = append(parts, text)
	}
	if !styled {
		return strings.Join(parts, ", ")
	}
	return strings.Join(parts, "  <pico-muted>·</pico-muted>  ")
}

// memberRow is a member's state on a color terminal.
type memberRow struct {
	running bool
	started time.Time
	result  *workspace.Result
	detail  string
	output  string
}

// runDrawn runs the members under a header, a live row each, then prints the rows, the output of the
// members that failed (of every member with -v) and the summary.
func (r *workspaceRun) runDrawn(ws *workspace.Workspace, order []*workspace.Member, start time.Time) []workspace.Result {
	o := r.c.IO
	o.WriteHeader(ui.Header("pico", r.typed+" "+r.command[0], ui.Count(len(order), "member")+" · "+ui.Count(r.jobs, "job")))
	var mu sync.Mutex
	rows := make([]memberRow, len(order))
	render := func(spin string) []string {
		mu.Lock()
		defer mu.Unlock()
		// The blank line under the header is where the printed rows' blank line goes when the run ends.
		return append([]string{""}, r.rowLines(order, rows, spin, o.ErrDecorated)...)
	}
	live := o.StartRows(r.c.Ctx, render)
	// An application option may stand before the command, where a -- in the member's arguments can't reach it.
	args := append([]string{"--ansi"}, r.command...)
	results := ws.Run(r.c.Ctx, order, workspace.RunOptions{
		Jobs: r.jobs, KeepGoing: r.keepGoing,
		Started: func(i int) {
			mu.Lock()
			defer mu.Unlock()
			rows[i].running, rows[i].started = true, time.Now()
		},
		Finished: func(i int, result workspace.Result) {
			mu.Lock()
			defer mu.Unlock()
			rows[i].running, rows[i].result = false, &result
		},
	}, func(ctx context.Context, m *workspace.Member) (int, error) {
		i := slices.Index(order, m)
		file, err := os.CreateTemp("", "pico-workspace-*")
		if err != nil {
			return 0, err
		}
		_ = file.Close()
		defer os.Remove(file.Name()) //nolint:errcheck // A temporary file.
		env := []string{workspaceResultEnv + "=" + file.Name(), "COLUMNS=" + strconv.Itoa(r.c.App.width)}
		var output lockedBuffer
		code, err := r.runMember(ctx, m, args, env, &output, &output)
		detail, _ := os.ReadFile(file.Name()) // #nosec G304 -- the file this run created.
		mu.Lock()
		defer mu.Unlock()
		rows[i].output = output.String()
		rows[i].detail = strings.TrimSpace(string(detail))
		return code, err
	})
	live.Stop()
	block := strings.Join(r.rowLines(order, rows, "", o.OutDecorated), "\n")
	for i, m := range order {
		if results[i].Outcome != workspace.Failed && (o.Verbosity < ui.Verbose || results[i].Outcome != workspace.Succeeded) {
			continue
		}
		text := strings.TrimRight(rows[i].output, "\n")
		if !o.OutDecorated {
			// Members draw for the terminal; a redirected stdout gets their text without colors.
			text = ansi.Strip(text)
		}
		if results[i].Err != nil {
			text = ui.Format("<pico-danger>"+ui.Escape(results[i].Err.Error())+"</pico-danger>", o.OutDecorated)
		}
		rule := ui.Format("<pico-muted>── "+ui.Escape(m.Path)+" ──</pico-muted>", o.OutDecorated)
		block += "\n\n" + ui.Indent + rule
		if text != "" {
			block += "\n" + text
		}
	}
	summary := tally(results, true) + "  <pico-muted>·</pico-muted>  <pico-muted>" + ui.FormatElapsed(time.Since(start)) + "</pico-muted>"
	o.WriteBlock(block + "\n\n" + ui.Indent + ui.Format(summary, o.OutDecorated))
	return results
}

// rowLines draws one row per member: its mark, path, name, state and time. spin is the running mark;
// "" draws the final rows. decorated is whether the stream the rows go to shows colors.
func (r *workspaceRun) rowLines(order []*workspace.Member, rows []memberRow, spin string, decorated bool) []string {
	o := r.c.IO
	pathWidth, nameWidth := 0, 0
	for _, m := range order {
		pathWidth, nameWidth = max(pathWidth, ansi.StringWidth(m.Path)), max(nameWidth, ansi.StringWidth(m.Name))
	}
	type cells struct{ mark, state, elapsed string }
	all := make([]cells, len(order))
	for i := range order {
		row := &rows[i]
		mark, state, elapsed := "<pico-muted>·</pico-muted>", "<pico-muted>waiting</pico-muted>", ""
		switch {
		case row.result != nil && row.result.Outcome == workspace.Succeeded:
			mark, state = "<pico-success>"+checkMark(o)+"</pico-success>", "done"
			if row.detail != "" {
				state = ui.Escape(row.detail)
			}
			elapsed = ui.FormatElapsed(row.result.Elapsed)
		case row.result != nil && row.result.Outcome == workspace.Failed:
			mark, state = "<pico-danger>"+failMark(o)+"</pico-danger>", "<pico-danger>exit "+strconv.Itoa(row.result.Code)+"</pico-danger>"
			if row.result.Err != nil {
				state = "<pico-danger>could not start</pico-danger>"
			}
			elapsed = ui.FormatElapsed(row.result.Elapsed)
		case row.result != nil && row.result.Outcome == workspace.Interrupted:
			mark, state = "<pico-warning>"+ui.Escape(warnMark)+"</pico-warning>", "<pico-warning>interrupted</pico-warning>"
			elapsed = ui.FormatElapsed(row.result.Elapsed)
		case row.result != nil:
			mark, state = "<pico-muted>-</pico-muted>", "<pico-muted>skipped</pico-muted>"
		case row.running:
			mark, state = spin, "running"
			elapsed = ui.FormatElapsed(time.Since(row.started).Truncate(100 * time.Millisecond))
		}
		all[i] = cells{mark, state, elapsed}
	}
	render := func(withName bool) []string {
		lines := make([]string, len(order))
		for i, m := range order {
			line := ui.Indent + ui.Format(all[i].mark, decorated) + " " + m.Path + strings.Repeat(" ", pathWidth-ansi.StringWidth(m.Path)) + "  "
			if withName {
				line += ui.Format("<pico-name>"+ui.Escape(m.Name)+"</pico-name>", decorated) + strings.Repeat(" ", nameWidth-ansi.StringWidth(m.Name)) + "  "
			}
			line += ui.Format(all[i].state, decorated)
			if all[i].elapsed != "" {
				line += "  " + ui.Format("<pico-muted>"+all[i].elapsed+"</pico-muted>", decorated)
			}
			lines[i] = line
		}
		return lines
	}
	// A narrow terminal drops the name column before it cuts a row's result or time.
	lines := render(true)
	if slices.ContainsFunc(lines, func(line string) bool { return ansi.StringWidth(line) > r.c.App.width-1 }) {
		lines = render(false)
	}
	for i, line := range lines {
		lines[i] = ansi.Truncate(line, r.c.App.width-1, "…")
	}
	return lines
}

// lockedBuffer is a member's output, which its stdout and stderr both write.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}
