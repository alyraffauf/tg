package cli

import (
	"io"
	"os"
	"sync"

	"github.com/charmbracelet/x/ansi"
)

// transientOutput writes output that is only useful until a step finishes,
// such as the OAuth login URL, and counts the terminal rows it takes so Erase
// can remove it once the step succeeds.
type transientOutput struct {
	mu     sync.Mutex
	out    io.Writer
	theme  uiTheme
	width  int
	height int
	rows   int
	column int
	state  byte
}

func newTransientOutput(out io.Writer) *transientOutput {
	theme := themeFor(out)
	return &transientOutput{
		out:    out,
		theme:  theme,
		width:  theme.caps.width,
		height: terminalHeight(out),
	}
}

func (t *transientOutput) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.count(p)
	if err := writeStyledWithCaps(t.out, t.theme.caps, string(p)); err != nil {
		return 0, err
	}
	return len(p), nil
}

// Tee returns a writer for w whose output also counts toward the erased rows
// when w is the same terminal as t, such as stderr beside stdout.
func (t *transientOutput) Tee(w io.Writer) io.Writer {
	fileA, okA := t.out.(*os.File)
	fileB, okB := w.(*os.File)
	if !okA || !okB || !sameTerminalFiles(fileA, fileB) {
		return w
	}
	return transientTee{t: t, w: w}
}

// CountEcho wraps input so lines the terminal echoes while the user types
// them count toward the erased rows.
func (t *transientOutput) CountEcho(input io.Reader) io.Reader {
	fileA, okA := t.out.(*os.File)
	fileB, okB := input.(*os.File)
	if !okA || !okB || !sameTerminalFiles(fileA, fileB) {
		return input
	}
	return io.TeeReader(input, transientTee{t: t, w: io.Discard})
}

// Erase clears everything written so far. It leaves the output alone when
// part of it has scrolled out of view or the terminal was resized, since the
// rows can no longer be found reliably.
func (t *transientOutput) Erase() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.width == 0 || t.rows >= t.height || terminalWidth(t.out) != t.width || !allowsCursorMovement() {
		return
	}
	sequence := "\r"
	if t.rows > 0 {
		sequence += ansi.CursorUp(t.rows)
	}
	_, _ = io.WriteString(t.out, sequence+ansi.EraseScreenBelow)
	t.rows, t.column = 0, 0
}

// count advances the tracked cursor position over p, wrapping at the
// terminal width the way the terminal does.
func (t *transientOutput) count(p []byte) {
	for len(p) > 0 {
		sequence, width, n, state := ansi.DecodeSequence(p, t.state, nil)
		p, t.state = p[n:], state
		switch {
		case len(sequence) == 1 && sequence[0] == '\n':
			t.rows++
			t.column = 0
		case len(sequence) == 1 && sequence[0] == '\r':
			t.column = 0
		case width > 0:
			if t.width > 0 && t.column+width > t.width {
				t.rows++
				t.column = 0
			}
			t.column += width
		}
	}
}

type transientTee struct {
	t *transientOutput
	w io.Writer
}

func (tee transientTee) Write(p []byte) (int, error) {
	tee.t.mu.Lock()
	defer tee.t.mu.Unlock()
	tee.t.count(p)
	return tee.w.Write(p)
}

// sameTerminalFiles reports whether fileA and fileB are the same terminal
// device, as when stdout and stderr both go to the user's terminal.
func sameTerminalFiles(fileA, fileB *os.File) bool {
	if !isTerminal(fileA) || !isTerminal(fileB) {
		return false
	}
	infoA, errA := fileA.Stat()
	infoB, errB := fileB.Stat()
	return errA == nil && errB == nil && os.SameFile(infoA, infoB)
}

func allowsCursorMovement() bool {
	termName, _ := lookupEnv("TERM")
	return termName != "dumb"
}
