package banner

import (
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/WendellAdriel/pico/internal/lazyregexp"
	_ "github.com/WendellAdriel/pico/internal/oscheck"
)

// terminal is the keyboard side of the terminal, switched to read single keys without echo while the
// banner draws. Ctrl-C reaches it as a key, which skips the animation.
type terminal struct {
	fd    int
	saved *unix.Termios
	// late holds the replies that came after the queries' deadline, until the device attributes end them.
	late    []byte
	waiting bool
	// asked is when the queries went out, and heard whether any reply came before their deadline.
	asked time.Time
	heard bool
}

// openTerminal switches in to single keys without echo or signals. It fails when in is not a terminal, or
// when Pico runs in the background, where changing the terminal would stop it.
func openTerminal(in *os.File) (*terminal, error) {
	fd := int(in.Fd()) // #nosec G115 -- a file descriptor fits an int.
	saved, err := unix.IoctlGetTermios(fd, getTermios)
	if err != nil {
		return nil, err
	}
	if group, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP); err != nil || group != unix.Getpgrp() {
		return nil, errors.New("not the terminal's foreground process")
	}
	raw := *saved
	raw.Lflag &^= unix.ECHO | unix.ICANON | unix.ISIG
	raw.Cc[unix.VMIN], raw.Cc[unix.VTIME] = 1, 0
	if err := unix.IoctlSetTermios(fd, setTermios, &raw); err != nil {
		return nil, err
	}
	return &terminal{fd: fd, saved: saved}, nil
}

func (t *terminal) restore() {
	_ = unix.IoctlSetTermios(t.fd, setTermios, t.saved)
}

// read waits up to d for input and returns what arrived, nil when nothing did.
func (t *terminal) read(d time.Duration) []byte {
	fds := []unix.PollFd{{Fd: int32(t.fd), Events: unix.POLLIN}} // #nosec G115 -- a file descriptor fits an int32.
	n, err := unix.Poll(fds, max(0, int(d.Milliseconds())))
	if err != nil || n == 0 || fds[0].Revents&unix.POLLIN == 0 {
		return nil
	}
	buf := make([]byte, 1024)
	got, err := unix.Read(t.fd, buf)
	if err != nil || got <= 0 {
		return nil
	}
	return buf[:got]
}

// key waits up to d and reports whether a key was pressed. Input that starts with an escape is a late
// reply to the queries, or a key such as an arrow, and skips nothing.
func (t *terminal) key(d time.Duration) bool {
	in := t.read(d)
	if t.waiting && in != nil {
		t.late = append(t.late, in...)
		t.waiting = !deviceAttr.Match(t.late)
	}
	return len(in) > 0 && in[0] != 0x1b
}

// settle waits for the device attributes when they came after the deadline, so a slow terminal's answers
// never show up as typed input. A terminal that answered part of the queries gets up to a second after
// them; one that answered nothing may not answer at all, so it gets 400 ms. What is still unread then is
// dropped. Keys typed ahead stay for the next program when no reply is outstanding.
func (t *terminal) settle() {
	if !t.waiting {
		return
	}
	limit := 400 * time.Millisecond
	if t.heard {
		limit = time.Second
	}
	deadline := t.asked.Add(limit)
	for t.waiting && time.Until(deadline) > 0 {
		t.late = append(t.late, t.read(time.Until(deadline))...)
		t.waiting = !deviceAttr.Match(t.late)
	}
	if t.waiting {
		flushInput(t.fd)
	}
}

// caps is what the terminal answered: its image protocols, background and cell size in pixels.
type caps struct {
	kitty, sixel bool
	background   *rgb
	cellW, cellH int
}

// The queries ask, in order, whether kitty graphics work, for the background color, for the cell size and
// for the device attributes. Every terminal answers the last, so its reply ends the wait.
const queries = "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\" + "\x1b]11;?\x1b\\" + "\x1b[16t" + "\x1b[c"

var (
	kittyReply = lazyregexp.New(`\x1b_Gi=31;OK`)
	colorReply = lazyregexp.New(`\x1b\]11;rgba?:([0-9a-fA-F]{1,4})/([0-9a-fA-F]{1,4})/([0-9a-fA-F]{1,4})`)
	cellReply  = lazyregexp.New(`\x1b\[6;([0-9]+);([0-9]+)t`)
	deviceAttr = lazyregexp.New(`\x1b\[\?([0-9;]*)c`)
)

// probe sends the queries and reads the replies for up to wait. When the device attributes have not come
// by then, the terminal is still waiting for them, and settle takes them later.
func (t *terminal) probe(out io.Writer, wait time.Duration) caps {
	_, _ = io.WriteString(out, queries)
	t.asked = time.Now()
	deadline := t.asked.Add(wait)
	var got []byte
	for !deviceAttr.Match(got) {
		left := time.Until(deadline)
		if left <= 0 {
			t.waiting = true
			break
		}
		got = append(got, t.read(left)...)
	}
	t.heard = len(got) > 0
	c := parseReplies(got)
	if c.cellW == 0 {
		if ws, err := unix.IoctlGetWinsize(t.fd, unix.TIOCGWINSZ); err == nil && ws.Col > 0 && ws.Row > 0 && ws.Xpixel > 0 {
			c.cellW, c.cellH = int(ws.Xpixel/ws.Col), int(ws.Ypixel/ws.Row)
		}
	}
	return c
}

// parseReplies reads the terminal's answers to the queries.
func parseReplies(got []byte) caps {
	var c caps
	c.kitty = kittyReply.Match(got)
	if m := colorReply.FindSubmatch(got); m != nil {
		channel := func(hex []byte) uint8 {
			v, _ := strconv.ParseUint(string(hex), 16, 16)
			return uint8(v * 255 / (1<<(4*len(hex)) - 1)) // #nosec G115 -- v has len(hex) hex digits, so this is at most 255.
		}
		c.background = &rgb{channel(m[1]), channel(m[2]), channel(m[3])}
	}
	if m := cellReply.FindSubmatch(got); m != nil {
		c.cellH, _ = strconv.Atoi(string(m[1]))
		c.cellW, _ = strconv.Atoi(string(m[2]))
	}
	if m := deviceAttr.FindSubmatch(got); m != nil {
		for _, p := range strings.Split(string(m[1]), ";") {
			c.sixel = c.sixel || p == "4"
		}
	}
	return c
}

// light reports whether a background is light, so the banner takes its darker colors.
func light(bg *rgb) bool {
	if bg == nil {
		return false
	}
	return 0.2126*float64(bg.r)+0.7152*float64(bg.g)+0.0722*float64(bg.b) > 140
}
