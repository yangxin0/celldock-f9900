package at

import (
	"errors"
	"os"
	"testing"
	"time"
)

// Only runs on the phone, with CELLDOCK_PORT=/dev/stty_lte7 and the app
// stopped. The one text it gives the
// modem is one byte long, which no modem can send.
func TestRealPortStaysOpenWhenIdle(t *testing.T) {
	path := os.Getenv("CELLDOCK_PORT")
	if path == "" {
		t.Skip("CELLDOCK_PORT isn't set")
	}
	p, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for i := 0; i < 2; i++ {
		if lines, err := p.Do("AT", 3*time.Second); err != nil {
			t.Fatalf("round %d: %q %v", i, lines, err)
		}
		select {
		case <-p.Failed():
			t.Fatalf("round %d: the idle port failed: %v", i, p.err)
		case <-time.After(4 * time.Second):
		}
	}
	if _, err := p.Do("AT+CMGF=0", 3*time.Second); err != nil {
		t.Fatal(err)
	}
	var refused *Error
	if lines, err := p.DoPrompt("AT+CMGS=18", "00", 15*time.Second); !errors.As(err, &refused) {
		t.Fatalf("a broken text: %q %v", lines, err)
	}
	t.Log(refused)

	// Leave a prompt open, as a crash would.
	if _, err := p.rw.Write([]byte("AT+CMGS=18\r")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	_ = p.Close()
	time.Sleep(1200 * time.Millisecond)
	q, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer q.Close()
	if lines, err := q.Do("AT+CPIN?", 3*time.Second); err != nil {
		t.Fatalf("after an open prompt: %q %v", lines, err)
	}
}
