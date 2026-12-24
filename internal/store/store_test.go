package store

import (
	"os"
	"testing"
	"time"
)

func TestSurvivesARestart(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now()
	in := Message{ID: "1", Number: "10000", Body: "hi", At: at}
	if added, _ := s.AddMessage(in); !added {
		t.Fatal("not added")
	}
	if added, _ := s.AddMessage(in); added {
		t.Fatal("the same text was added twice")
	}
	_, _ = s.AddMessage(Message{ID: "2", Mine: true, State: "sending", Started: true})
	_, _ = s.AddMessage(Message{ID: "3", Mine: true, State: "sending"})
	if err := os.WriteFile(s.Recording("c"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = s.PutCall(Call{ID: "c", How: "gpt", Recording: true})
	if s, err = Open(dir); err != nil {
		t.Fatal(err)
	}
	m := s.Messages()
	if len(m) != 3 || m[1].State != "failed" || m[2].State != "sending" {
		t.Fatalf("%+v", m)
	}
	if err := s.DeleteCall("c"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(s.Recording("c")); !os.IsNotExist(err) {
		t.Fatal("the recording is still there")
	}
}

func TestADamagedFileIsNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(dir+"/calls.json", []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err == nil {
		t.Fatal("opened as if empty")
	}
}

func TestUsageAcrossARestartOfTheCounter(t *testing.T) {
	s, _ := Open(t.TempDir())
	day := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	for _, n := range []uint64{100, 150, 30} {
		_ = s.Count(n, day)
	}
	_ = s.Count(40, day.AddDate(0, 0, 1))
	if today, month := s.Used(day.AddDate(0, 0, 1)); today != 10 || month != 90 {
		t.Fatal(today, month)
	}
}
