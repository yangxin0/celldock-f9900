package at

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Error is the modem's own refusal: "ERROR", "+CMS ERROR: 38".
type Error struct{ Line string }

func (e *Error) Error() string { return "the modem said " + e.Line }

// ErrNoAnswer means the modem said nothing in time. Whether it did what it
// was asked is unknown.
var ErrNoAnswer = errors.New("the modem did not answer")

// ErrNotGiven means the modem never got the payload, so it did nothing.
var ErrNotGiven = errors.New("the modem did not ask for the payload")

// The modem asks for a payload at once, or not at all.
const promptWait = 10 * time.Second

// idle reports whether a failed read only means that nothing has come yet.
// The f9900's ports say ENODATA for that, not EAGAIN.
func idle(err error) bool {
	return errors.Is(err, syscall.EAGAIN) || errors.Is(err, syscall.EINTR) || errors.Is(err, syscall.ENODATA)
}

// Port is one AT port. One command runs at a time.
type Port struct {
	mu     sync.Mutex
	rw     io.ReadWriteCloser
	chunks chan []byte
	failed chan struct{}
	err    error
	late   bool // an answer may still come for a command that timed out
}

// New reads rw until it fails or is closed.
func New(rw io.ReadWriteCloser) *Port {
	p := &Port{rw: rw, chunks: make(chan []byte, 256), failed: make(chan struct{})}
	go func() {
		defer close(p.failed)
		for {
			buf := make([]byte, 4096)
			n, err := rw.Read(buf)
			if n > 0 {
				p.chunks <- buf[:n]
			}
			if err != nil {
				p.err = err
				return
			}
		}
	}()
	return p
}

func (p *Port) Close() error { return p.rw.Close() }

// Failed is closed once the port can't be read any more.
func (p *Port) Failed() <-chan struct{} { return p.failed }

// Do sends command and returns the lines before OK.
func (p *Port) Do(command string, wait time.Duration) ([]string, error) {
	return p.run(command, "", wait)
}

// DoPrompt sends command, waits for ">", and sends payload ended by Ctrl-Z.
func (p *Port) DoPrompt(command, payload string, wait time.Duration) ([]string, error) {
	if payload == "" || strings.ContainsAny(payload, "\r\n\x1a\x1b") {
		return nil, errors.New("the payload is empty or has a control character")
	}
	return p.run(command, payload, wait)
}

func (p *Port) run(command, payload string, wait time.Duration) ([]string, error) {
	if err := Check(command); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.late {
		if err := p.settle(); err != nil {
			return nil, err
		}
	}
	p.drain()
	lines, err := p.exchange(command, payload, wait)
	if errors.Is(err, ErrNoAnswer) {
		p.late = true
	}
	return lines, err
}

// settle waits out an answer that came too late, so that it isn't taken for
// the next command's. ESC leaves a prompt that is still open.
func (p *Port) settle() error {
	if _, err := p.rw.Write([]byte{0x1b}); err != nil {
		return err
	}
	time.Sleep(200 * time.Millisecond)
	for try := 0; try < 3; try++ {
		p.drain()
		if _, err := p.exchange("AT", "", 2*time.Second); err == nil {
			time.Sleep(50 * time.Millisecond)
			p.late = false
			return nil
		}
	}
	return ErrNoAnswer
}

func (p *Port) drain() {
	for {
		select {
		case <-p.chunks:
		default:
			return
		}
	}
}

func (p *Port) exchange(command, payload string, wait time.Duration) ([]string, error) {
	if _, err := p.rw.Write([]byte(command + "\r")); err != nil {
		return nil, fmt.Errorf("the modem port can't be written: %w", err)
	}
	asked := payload == "" // or the payload has been given
	first := wait
	if !asked {
		first = min(wait, promptWait)
	}
	timer := time.NewTimer(first)
	defer timer.Stop()
	give := func() error {
		asked = true
		timer.Reset(wait)
		if _, err := p.rw.Write([]byte(payload + "\x1a")); err != nil {
			return fmt.Errorf("the modem port can't be written: %w", err)
		}
		return nil
	}
	failed := func(err error) error {
		switch {
		case asked:
			return err
		case err == nil:
			return ErrNotGiven
		}
		return fmt.Errorf("%w: %w", ErrNotGiven, err)
	}
	var buf []byte
	var lines []string
	for {
		select {
		case <-timer.C:
			return lines, failed(ErrNoAnswer)
		case <-p.failed:
			return lines, failed(fmt.Errorf("the modem port closed: %w", p.err))
		case chunk := <-p.chunks:
			buf = append(buf, chunk...)
		}
		for {
			i := bytes.IndexAny(buf, "\r\n")
			if i < 0 {
				break
			}
			line := strings.TrimSpace(string(buf[:i]))
			buf = buf[i+1:]
			switch {
			case line == "" || line == command || (payload != "" && strings.HasPrefix(line, payload)):
			case !asked && line == ">": // the f9900 ends its prompt with a CR
				if err := give(); err != nil {
					return lines, err
				}
			case line == "OK":
				return lines, failed(nil)
			case line == "ERROR" || strings.HasPrefix(line, "+CME ERROR:") || strings.HasPrefix(line, "+CMS ERROR:"):
				return lines, &Error{line}
			default:
				lines = append(lines, line)
			}
		}
		if !asked && string(bytes.TrimSpace(buf)) == ">" {
			buf = nil
			if err := give(); err != nil {
				return lines, err
			}
		}
	}
}

// Find returns what follows prefix on the first line that has it.
func Find(lines []string, prefix string) (string, bool) {
	for _, line := range lines {
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}
