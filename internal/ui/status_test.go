package ui

import (
	"bytes"
	"context"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/WendellAdriel/pico/internal/testphp"
)

func statusEnv(vars map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		v, ok := vars[name]
		return v, ok
	}
}

func commands(encoders []statusEncoder) string {
	names := make([]string, len(encoders))
	for i, e := range encoders {
		names[i] = e.command()
	}
	return strings.Join(names, ",")
}

// The protocols, payloads and exit code mapping match Composer's TerminalStatusPolicy, encoders and ProgramStatus.
func TestProgramStatusMatchesComposer(t *testing.T) {
	envs := []map[string]string{
		{}, {"COMPOSER_TERMINAL_STATUS": "off"}, {"COMPOSER_TERMINAL_STATUS": "0"}, {"COMPOSER_TERMINAL_STATUS": " auto "},
		{"COMPOSER_TERMINAL_STATUS": " 9;4 , 7501,9;4"}, {"COMPOSER_TERMINAL_STATUS": "7501"}, {"WT_SESSION": "x"},
		{"WT_SESSION": "x", "TMUX": "1"}, {"WT_SESSION": "x", "SSH_TTY": "/dev/pts/1"}, {"ConEmuANSI": "ON"},
		{"ConEmuANSI": "ON", "TERM": "screen.xterm"}, {"ConEmuANSI": "ON", "TERM": "tmux"}, {"ConEmuANSI": "ON", "TERM": "screenish"},
		{"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.1.9"}, {"TERM_PROGRAM": "ghostty", "TERM_PROGRAM_VERSION": "1.10.0"},
		{"TERM_PROGRAM": "iTerm.app", "TERM_PROGRAM_VERSION": "3.6.6"}, {"TERM_PROGRAM": "iTerm.app", "TERM_PROGRAM_VERSION": "3.6.6beta1"},
	}
	statuses := []ProgramStatus{
		{State: StateWorking}, {State: StateDone}, {State: StateError}, {State: StateIdle},
		{State: StateBlocked, Message: "Continue as <info>root</info>? [yes]", Kind: KindPermission},
		{State: StateBlocked, Message: "Password:", Kind: KindAuth},
		{State: StateBlocked, Message: "Token", Kind: "other"},
		{State: StateDone, Message: "kind only applies when blocked", Kind: KindAuth},
		{State: StateBlocked, Message: "bad \xff\x1b[31mred\x1b[0m\x07 tab\t \u0085end  ", Kind: KindQuestion},
		{State: StateBlocked, Message: strings.Repeat("a", 2047) + "étail"},
		{State: StateBlocked, Message: "\\<info>escaped</info> &lt;"},
	}
	type status struct {
		// Message is base64, so invalid UTF-8 reaches PHP unchanged.
		State, Message, Kind string
	}
	input := map[string]any{"envs": envs, "statuses": []status{}, "codes": []int{0, 1, 2, 4, 129, 130, 143, 255}}
	for _, s := range statuses {
		input["statuses"] = append(input["statuses"].([]status), status{string(s.State), base64.StdEncoding.EncodeToString([]byte(s.Message)), s.Kind})
	}
	var want struct {
		Policies []string            `json:"policies"`
		Payloads []map[string]string `json:"payloads"`
		Starts   map[string]string   `json:"starts"`
		Codes    []string            `json:"codes"`
	}
	testphp.Composer(t, `
		$out = ['policies' => [], 'payloads' => [], 'starts' => [], 'codes' => []];
		foreach ($input['envs'] as $env) {
			$out['policies'][] = implode(',', array_map(fn ($e) => $e->getCommand(), (new Composer\Console\TerminalStatusPolicy((array) $env))->getEncoders()));
		}
		$encoders = (new Composer\Console\TerminalStatusPolicy(['COMPOSER_TERMINAL_STATUS' => '9;4,7501']))->getEncoders();
		foreach ($input['statuses'] as $s) {
			$status = (new Composer\Console\ProgramStatus($s['State'], $s['Message'] === '' ? null : base64_decode($s['Message'])))->withProtocolOption('osc7501', 'kind', $s['Kind'] === '' ? null : $s['Kind']);
			$row = [];
			foreach ($encoders as $e) {
				$row[$e->getCommand()] = $e->encode($status);
			}
			$out['payloads'][] = $row;
		}
		foreach ($encoders as $e) {
			$out['starts'][$e->getCommand()] = (string) $e->encodeStart();
		}
		foreach ($input['codes'] as $code) {
			$out['codes'][] = Composer\Console\ProgramStatus::fromExitCode($code)->getState();
		}
		echo json_encode($out);
	`, input, &want)

	for i, env := range envs {
		if got := commands(StatusEncoders(statusEnv(env))); got != want.Policies[i] {
			t.Errorf("protocols for %v: %q, Composer %q", env, got, want.Policies[i])
		}
	}
	encoders := StatusEncoders(statusEnv(map[string]string{"COMPOSER_TERMINAL_STATUS": "9;4,7501"}))
	for i, s := range statuses {
		for _, e := range encoders {
			if got := e.encode(s); got != want.Payloads[i][e.command()] {
				t.Errorf("%s payload for %+v:\n got %q\nwant %q", e.command(), s, got, want.Payloads[i][e.command()])
			}
		}
	}
	for _, e := range encoders {
		if got := e.start(); got != want.Starts[e.command()] {
			t.Errorf("%s start: %q, Composer %q", e.command(), got, want.Starts[e.command()])
		}
	}
	for i, code := range input["codes"].([]int) {
		if got := StatusFromExitCode(code).State; string(got) != want.Codes[i] {
			t.Errorf("exit code %d: %s, Composer %s", code, got, want.Codes[i])
		}
	}
}

// Status goes only to a decorated, non-quiet terminal, and a prompt reports itself as blocked until answered.
func TestProgramStatusWrites(t *testing.T) {
	on := statusEnv(map[string]string{"COMPOSER_TERMINAL_STATUS": "7501"})
	for name, io := range map[string]*IO{
		"piped":     {ErrDecorated: true, Verbosity: Normal},
		"no colors": {ErrTerminal: true, Verbosity: Normal},
		"quiet":     {ErrDecorated: true, ErrTerminal: true, Verbosity: Quiet},
	} {
		var err bytes.Buffer
		io.Err = &err
		if io.EnableProgramStatus(on) {
			t.Errorf("%s: status enabled", name)
		}
		io.StartProgramStatus()
		io.WriteProgramStatus(StatusFromExitCode(0))
		if err.Len() > 0 {
			t.Errorf("%s: wrote %q", name, err.String())
		}
	}

	var err bytes.Buffer
	io := &IO{In: strings.NewReader("y\n"), Err: &err, ErrDecorated: true, ErrTerminal: true, Verbosity: Normal, Interactive: true}
	if !io.EnableProgramStatus(on) {
		t.Fatal("status disabled on a terminal")
	}
	io.StartProgramStatus()
	if ok, e := io.Confirm(context.Background(), Question{Composer: "Continue?"}, false); e != nil || !ok {
		t.Fatalf("Confirm: %v %v", ok, e)
	}
	io.WriteProgramStatus(StatusFromExitCode(1))
	want := "\x1b]7501;state=working:app=composer\x1b\\" +
		"\x1b]7501;state=blocked:app=composer:kind=permission:msg=Q29udGludWU/\x1b\\" +
		"Continue?" +
		"\x1b]7501;state=working:app=composer\x1b\\" +
		"\x1b]7501;state=error:app=composer\x1b\\"
	if got := err.String(); got != want {
		t.Errorf("stderr:\n got %q\nwant %q", got, want)
	}
}
