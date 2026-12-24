// Package store keeps texts, calls, names and settings as JSON files, and
// recordings beside them, in one folder only its owner can read.
package store

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Message struct {
	ID     string    `json:"id"`
	Number string    `json:"number"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
	Mine   bool      `json:"mine,omitempty"`
	Read   bool      `json:"read,omitempty"`
	// State of a message of mine: "sending", "sent" or "failed".
	State string `json:"state,omitempty"`
	Why   string `json:"why,omitempty"`
	// Started is set once the modem was given it, so that a restart never
	// sends it twice.
	Started bool `json:"started,omitempty"`
}

// Turn is something said on a call: by "gpt", "them", "you", or "after"
// when the sound doesn't tell you and them apart.
type Turn struct {
	Who  string  `json:"who"`
	Text string  `json:"text"`
	At   float64 `json:"at"` // seconds into the recording
}

type Call struct {
	ID       string    `json:"id"`
	Number   string    `json:"number"`
	At       time.Time `json:"at"`
	Incoming bool      `json:"incoming"`
	Seconds  int       `json:"seconds"` // talked
	// How it went: "missed", "declined", "you", "gpt" or "gpt+you".
	How       string  `json:"how"`
	TookOver  float64 `json:"took_over,omitempty"`
	Title     string  `json:"title,omitempty"`
	Summary   string  `json:"summary,omitempty"`
	Turns     []Turn  `json:"turns,omitempty"`
	Recording bool    `json:"recording,omitempty"`
	Seen      bool    `json:"seen,omitempty"`
}

type Settings struct {
	GPT          bool    `json:"gpt"`
	Who          string  `json:"who"` // "everyone" or "unknown"
	RingSeconds  int     `json:"ring_seconds"`
	Greeting     string  `json:"greeting"`
	Instructions string  `json:"instructions"`
	LimitGB      float64 `json:"limit_gb"`
}

// Usage is data used, by day ("2026-12-23"), and the interface's counters
// when last read.
type Usage struct {
	Days map[string]uint64 `json:"days"`
	Last uint64            `json:"last"`
}

type Store struct {
	mu       sync.Mutex
	dir      string
	messages []Message
	calls    []Call
	names    map[string]string
	settings Settings
	usage    Usage
}

func Defaults() Settings {
	return Settings{GPT: true, Who: "everyone", RingSeconds: 10, Greeting: "Any message?",
		Instructions: "Take a message. Ask who is calling and when to call back. Never promise anything for me."}
}

func Open(dir string) (*Store, error) {
	if err := os.MkdirAll(filepath.Join(dir, "recordings"), 0o700); err != nil {
		return nil, err
	}
	s := &Store{dir: dir, names: map[string]string{}, settings: Defaults(), usage: Usage{Days: map[string]uint64{}}}
	for name, into := range map[string]any{"messages": &s.messages, "calls": &s.calls, "names": &s.names, "settings": &s.settings, "usage": &s.usage} {
		data, err := os.ReadFile(s.path(name))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err == nil {
			err = json.Unmarshal(data, into)
		}
		if err != nil {
			return nil, errors.New(s.path(name) + ": " + err.Error())
		}
	}
	for i := range s.messages {
		if m := &s.messages[i]; m.State == "sending" && m.Started {
			m.State, m.Why = "failed", "The app stopped while sending, so it may have been sent."
		}
	}
	return s, nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name+".json") }

// save replaces the file whole, so that a power cut leaves the old or the
// new one.
func (s *Store) save(name string, v any) error {
	data, err := json.MarshalIndent(v, "", " ")
	if err != nil {
		return err
	}
	return WriteFile(s.path(name), data)
}

// WriteFile writes data to path for its owner only, whole or not at all.
func WriteFile(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s *Store) Messages() []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.messages...)
}

// AddMessage keeps m, unless the same incoming text is there already.
func (s *Store) AddMessage(m Message) (added bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !m.Mine {
		for _, o := range s.messages {
			if !o.Mine && o.Number == m.Number && o.Body == m.Body && o.At.Equal(m.At) {
				return false, nil
			}
		}
	}
	s.messages = append(s.messages, m)
	return true, s.save("messages", s.messages)
}

// EditMessages calls edit with every message; it returns what to do.
func (s *Store) EditMessages(edit func(*Message) (changed, remove bool)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	kept, any := make([]Message, 0, len(s.messages)), false
	for _, m := range s.messages {
		changed, remove := edit(&m)
		any = any || changed || remove
		if !remove {
			kept = append(kept, m)
		}
	}
	if !any {
		return nil
	}
	s.messages = kept
	return s.save("messages", s.messages)
}

func (s *Store) Calls() []Call {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Call(nil), s.calls...)
}

func (s *Store) Call(id string) (Call, bool) {
	for _, c := range s.Calls() {
		if c.ID == id {
			return c, true
		}
	}
	return Call{}, false
}

// PutCall adds c, or replaces the one with its ID.
func (s *Store) PutCall(c Call) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.calls {
		if s.calls[i].ID == c.ID {
			s.calls[i] = c
			return s.save("calls", s.calls)
		}
	}
	s.calls = append(s.calls, c)
	return s.save("calls", s.calls)
}

func (s *Store) SeeCalls() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	any := false
	for i := range s.calls {
		any = any || !s.calls[i].Seen
		s.calls[i].Seen = true
	}
	if !any {
		return nil
	}
	return s.save("calls", s.calls)
}

// DeleteCall deletes a call, its transcript and its recording.
func (s *Store) DeleteCall(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.calls {
		if s.calls[i].ID != id {
			continue
		}
		if err := os.Remove(s.recording(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		s.calls = append(s.calls[:i:i], s.calls[i+1:]...)
		return s.save("calls", s.calls)
	}
	return errors.New("this call is already deleted")
}

func (s *Store) recording(id string) string {
	return filepath.Join(s.dir, "recordings", filepath.Base(id)+".wav")
}

// Recording is where the sound of call id is kept.
func (s *Store) Recording(id string) string { return s.recording(id) }

func (s *Store) Names() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.names))
	for k, v := range s.names {
		out[k] = v
	}
	return out
}

func (s *Store) SetName(key, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name = strings.TrimSpace(name); name == "" {
		delete(s.names, key)
	} else {
		s.names[key] = name
	}
	return s.save("names", s.names)
}

func (s *Store) Settings() Settings {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.settings
}

func (s *Store) SetSettings(v Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v.Who != "unknown" {
		v.Who = "everyone"
	}
	v.RingSeconds = min(max(v.RingSeconds, 5), 30)
	s.settings = v
	return s.save("settings", v)
}

// Count adds what total grew by since it was last read, to today. A smaller
// total means the counter began again.
func (s *Store) Count(total uint64, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if total == s.usage.Last {
		return nil
	}
	grew := total
	switch {
	case s.usage.Last == 0 && len(s.usage.Days) == 0:
		grew = 0 // the counter ran before the app did
	case total > s.usage.Last:
		grew = total - s.usage.Last
	}
	s.usage.Last = total
	s.usage.Days[now.Format(time.DateOnly)] += grew
	old := now.AddDate(0, -13, 0).Format(time.DateOnly)
	for day := range s.usage.Days {
		if day < old {
			delete(s.usage.Days, day)
		}
	}
	return s.save("usage", s.usage)
}

func (s *Store) Used(now time.Time) (today, month uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for day, n := range s.usage.Days {
		if strings.HasPrefix(day, now.Format("2006-01-")) {
			month += n
		}
	}
	return s.usage.Days[now.Format(time.DateOnly)], month
}
