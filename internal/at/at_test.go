package at

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestCheckRefusesEverythingElse(t *testing.T) {
	for _, ok := range []string{"AT", "AT+CSQ", "AT+COPS?", "AT+CMGS=23", "AT+CMGF=0"} {
		if err := Check(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"AT+CFUN=0", "AT+CFUN=1,1", "at+cfun=0", "AT+CSQ;+CFUN=0", "AT+CSQ\rAT+CFUN=0", "AT+CSQ\n", "AT+COPS=2", "AT+CNMI=0", "ATD10000;", "ATA", "AT+CMGD=1,4", "AT+CMGS=0", "AT+SPPAURI?", "", " AT"} {
		if Check(bad) == nil {
			t.Errorf("%q was let through", bad)
		}
	}
}

// modem answers each line written with answer(line).
type modem struct {
	out     *io.PipeWriter
	in      *io.PipeReader
	answer  func(string) string
	written []string
}

func (m *modem) Read(b []byte) (int, error) { return m.in.Read(b) }
func (m *modem) Close() error               { return m.out.Close() }
func (m *modem) Write(b []byte) (int, error) {
	line := strings.TrimRight(string(b), "\r")
	m.written = append(m.written, line)
	if reply := m.answer(line); reply != "" {
		go func() { _, _ = m.out.Write([]byte(reply)) }()
	}
	return len(b), nil
}

func start(answer func(string) string) (*Port, *modem) {
	r, w := io.Pipe()
	m := &modem{in: r, out: w, answer: answer}
	return New(m), m
}

func TestRefusedCommandNeverReachesTheModem(t *testing.T) {
	p, m := start(func(string) string { return "\r\nOK\r\n" })
	if _, err := p.Do("AT+CFUN=0", time.Second); err == nil {
		t.Fatal("sent")
	}
	if len(m.written) != 0 {
		t.Fatalf("written: %q", m.written)
	}
}

func TestAnswerRefusalAndPrompt(t *testing.T) {
	p, m := start(func(line string) string {
		switch line {
		case "AT+CSQ":
			return "AT+CSQ\r\r\n+CSQ: 26,99\r\n\r\nOK\r\n"
		case "AT+CMGS=18":
			return "\r\n> "
		case "AT+CMGS=19": // as the f9900 does
			return "\r\n> \r"
		case "0011AA\x1a":
			return "0011AA\r\n+CMGS: 7\r\n\r\nOK\r\n"
		}
		return "\r\n+CMS ERROR: 38\r\n"
	})
	lines, err := p.Do("AT+CSQ", time.Second)
	if v, _ := Find(lines, "+CSQ:"); err != nil || v != "26,99" {
		t.Fatalf("%q %v", lines, err)
	}
	lines, err = p.DoPrompt("AT+CMGS=18", "0011AA", time.Second)
	if v, _ := Find(lines, "+CMGS:"); err != nil || v != "7" {
		t.Fatalf("%q %v; written %q", lines, err, m.written)
	}
	lines, err = p.DoPrompt("AT+CMGS=19", "0011AA", time.Second)
	if v, _ := Find(lines, "+CMGS:"); err != nil || v != "7" {
		t.Fatalf("%q %v; written %q", lines, err, m.written)
	}
	var refused *Error
	if _, err := p.Do("AT+CPIN?", time.Second); !errors.As(err, &refused) || refused.Line != "+CMS ERROR: 38" {
		t.Fatalf("%v", err)
	}
}

func TestLateAnswerIsNotTheNextCommands(t *testing.T) {
	var m *modem
	p, m := start(func(line string) string {
		switch line {
		case "AT+COPS?":
			go func() { time.Sleep(120 * time.Millisecond); _, _ = m.out.Write([]byte("+COPS: 0\r\nOK\r\n")) }()
			return ""
		case "AT":
			return "OK\r\n"
		case "AT+CSQ":
			return "+CSQ: 10,99\r\nOK\r\n"
		}
		return ""
	})
	if _, err := p.Do("AT+COPS?", 30*time.Millisecond); !errors.Is(err, ErrNoAnswer) {
		t.Fatal(err)
	}
	lines, err := p.Do("AT+CSQ", time.Second)
	if err != nil || len(lines) != 1 || lines[0] != "+CSQ: 10,99" {
		t.Fatalf("%q %v", lines, err)
	}
}

func TestAnIdlePortIsNotAFailedOne(t *testing.T) {
	for _, err := range []error{syscall.EAGAIN, syscall.EINTR, syscall.ENODATA} {
		if !idle(err) {
			t.Errorf("%v counts as a failure", err)
		}
	}
	for _, err := range []error{nil, io.EOF, syscall.EIO, syscall.ENODEV} {
		if idle(err) {
			t.Errorf("%v counts as idle", err)
		}
	}
}

func TestAPayloadThatWasNotAskedForIsNotGiven(t *testing.T) {
	for _, says := range []string{"", "\r\nOK\r\n"} {
		p, m := start(func(string) string { return says })
		_, err := p.DoPrompt("AT+CMGS=18", "0011AA", 50*time.Millisecond)
		if !errors.Is(err, ErrNotGiven) || strings.Contains(fmt.Sprintf("%q", m.written), "0011AA") {
			t.Fatalf("%v; written %q", err, m.written)
		}
	}
	// Asked for and given, but then silence: it may have worked.
	p, _ := start(func(line string) string {
		if strings.HasPrefix(line, "AT+CMGS") {
			return "\r\n> \r"
		}
		return ""
	})
	if _, err := p.DoPrompt("AT+CMGS=18", "0011AA", 50*time.Millisecond); !errors.Is(err, ErrNoAnswer) || errors.Is(err, ErrNotGiven) {
		t.Fatal(err)
	}
}
