package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

// Choice is display data only. The caller acts on the selected index, never
// on text copied back from the terminal.
type Choice struct {
	Title, ID, Description, Details, Search string
	Commands                                []string
}

type picker struct {
	choices []Choice
	hits    []int
	query   string
	cursor  int
	detail  bool
}

func (p *picker) filter() {
	q := strings.ToLower(strings.TrimSpace(p.query))
	p.cursor = 0
	p.hits = p.hits[:0]
	for i, c := range p.choices {
		if strings.Contains(strings.ToLower(c.Search), q) {
			p.hits = append(p.hits, i)
		}
	}
	if q != "" {
		rank := func(i int) int {
			c := p.choices[i]
			switch {
			case strings.EqualFold(q, c.ID):
				return 3
			case slices.ContainsFunc(c.Commands, func(cmd string) bool { return strings.EqualFold(q, cmd) }):
				return 2
			case strings.HasPrefix(strings.ToLower(c.Title), q):
				return 1
			}
			return 0
		}
		slices.SortStableFunc(p.hits, func(a, b int) int { return rank(b) - rank(a) })
	}
}

// key consumes one printable character or a decoded control sequence.
func (p *picker) key(k string) (chosen int, done bool) {
	if k == "\x03" || k == "\x04" {
		return -1, true
	}
	if p.detail {
		switch k {
		case "y", "Y":
			return p.hits[p.cursor], true
		case "n", "N", "\x1b", "\x7f", "\r", "\n":
			p.detail = false
		}
		return -1, false
	}
	switch k {
	case "\x1b":
		return -1, true
	case "\x1b[A", "\x10":
		p.cursor = max(0, p.cursor-1)
	case "\x1b[B", "\x0e":
		if p.cursor+1 < len(p.hits) {
			p.cursor++
		}
	case "\r", "\n":
		p.detail = len(p.hits) > 0
	case "\x7f", "\b":
		if p.query != "" {
			_, n := utf8.DecodeLastRuneInString(p.query)
			p.query = p.query[:len(p.query)-n]
			p.filter()
		}
	case "\x15":
		p.query = ""
		p.filter()
	default:
		if r, n := utf8.DecodeRuneInString(k); n == len(k) && unicode.IsPrint(r) && len(p.query) < 128 {
			p.query += k
			p.filter()
		}
	}
	return -1, false
}

func (p *picker) draw(w io.Writer, width, height int) {
	var b strings.Builder
	b.WriteString("\x1b[H\x1b[2J")
	line := func(s string) {
		s = safe(s)
		// Reserve two cells for non-ASCII characters on CJK terminals.
		left := max(1, width-2)
		for i, r := range s {
			left--
			if r > 127 {
				left--
			}
			if left < 0 {
				s = s[:i] + "…"
				break
			}
		}
		b.WriteString(s + "\r\n")
	}
	line(fmt.Sprintf("toy explore    %d / %d", len(p.hits), len(p.choices)))
	line("Search  " + p.query + "▏")
	line("")
	if p.detail {
		c := p.choices[p.hits[p.cursor]]
		b.WriteString(safe(c.ID) + "\r\n")
		line(c.Title)
		line(c.Description)
		b.WriteString(safe(c.Details) + "\r\n")
		line("")
		line("Install? [y/N]")
	} else {
		size := max(1, height-7)
		start := max(0, p.cursor-size+1)
		if len(p.hits) == 0 {
			line("No matches. Press Ctrl-U to clear.")
		}
		for i := start; i < min(len(p.hits), start+size); i++ {
			c := p.choices[p.hits[i]]
			prefix := "  "
			if i == p.cursor {
				prefix = "› "
			}
			line(prefix + c.Title + "  " + c.ID + "  " + c.Description)
		}
		line("")
		line("↑ ↓ move    Enter details    Esc quit")
	}
	fmt.Fprint(w, b.String())
}

// Pick uses the alternate screen only on a real terminal. Restore it before
// returning, including on read errors, so installation and warnings are normal.
func Pick(ctx context.Context, choices []Choice) (int, error) {
	if !IsTTY() || !term.IsTerminal(int(os.Stdin.Fd())) {
		return -1, errors.New("explore needs an interactive terminal")
	}
	fd := int(os.Stdin.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return -1, err
	}
	defer term.Restore(fd, old)
	fmt.Fprint(out, "\x1b[?1049h\x1b[?25l\x1b[?2004h")
	defer fmt.Fprint(out, "\x1b[?2004l\x1b[?25h\x1b[?1049l")
	p := picker{choices: choices}
	p.filter()
	buf := make([]byte, 256)
	var pending string
	pasting := false
	for {
		if err := ctx.Err(); err != nil {
			return -1, err
		}
		width, height, err := term.GetSize(int(os.Stderr.Fd()))
		if err != nil || width == 0 {
			width, height = 80, 24
		}
		p.draw(out, width, height)
		// MakeRaw disables the terminal's signal handling. Poll so an external
		// SIGTERM can still cancel and restore the previous terminal state.
		poll := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		for {
			if err := ctx.Err(); err != nil {
				return -1, err
			}
			ready, err := unix.Poll(poll, 200)
			if errors.Is(err, unix.EINTR) {
				continue
			}
			if err != nil {
				return -1, err
			}
			if ready > 0 {
				break
			}
		}
		n, err := os.Stdin.Read(buf)
		if err != nil {
			return -1, err
		}
		pending += string(buf[:n])
		for len(pending) > 0 && utf8.FullRuneInString(pending) {
			_, size := utf8.DecodeRuneInString(pending)
			if strings.HasPrefix(pending, "\x1b[") {
				size = strings.IndexFunc(pending[2:], func(r rune) bool { return r >= 0x40 && r <= 0x7e })
				if size < 0 {
					if len(pending) > 64 {
						pending = ""
					}
					break
				}
				size += 3
			}
			key := pending[:size]
			pending = pending[size:]
			switch key {
			case "\x1b[200~":
				pasting = true
				continue
			case "\x1b[201~":
				pasting = false
				continue
			}
			if pasting && (p.detail || key[0] < 32 || key == "\x7f") {
				continue
			}
			wasDetail := p.detail
			if selected, done := p.key(key); done {
				return selected, nil
			}
			// Pasted newlines must not confirm the prompt before it is seen.
			if !wasDetail && p.detail {
				pending = ""
				break
			}
		}
	}
}
