// Package app is what the phone does with texts and calls, and the page's
// API over it.
package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"strings"
	"sync"
	"time"

	"celldock-f9900/internal/at"
	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/gpt"
	"celldock-f9900/internal/phone"
	"celldock-f9900/internal/sms"
	"celldock-f9900/internal/store"
)

// Voice is the GPT that answers.
type Voice interface {
	CheckNow() error
	Talk(ctx context.Context, instructions string) (gpt.Session, error)
	Summarize(ctx context.Context, transcript string) (title, summary string, err error)
}

type Options struct {
	Phone phone.Phone
	Store *store.Store
	Sound callaudio.Device
	// Voice returns nil when there is no key.
	Voice func() Voice
	// SetKey keeps a key; nil when it can't be changed.
	SetKey func(string) error
}

type App struct {
	Options
	mu       sync.Mutex
	calls    map[string]*call // by the phone's ID, until they end
	order    []string
	cellular phone.Cellular
	watchers map[chan struct{}]bool
	outbox   chan struct{}
}

func New(o Options) *App {
	return &App{Options: o, calls: map[string]*call{}, watchers: map[chan struct{}]bool{}, outbox: make(chan struct{}, 1), cellular: phone.Cellular{Signal: -1}}
}

// Run follows the phone until ctx ends.
func (a *App) Run(ctx context.Context) {
	go a.send(ctx)
	go func() {
		for {
			a.look()
			select {
			case <-ctx.Done():
				return
			case <-time.After(10 * time.Second):
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case e, ok := <-a.Phone.Events():
			if !ok {
				return
			}
			switch {
			case e.Text != nil:
				a.received(*e.Text)
			case e.Call != nil:
				a.callChanged(*e.Call)
			}
		}
	}
}

func (a *App) look() {
	c := a.Phone.Cellular()
	if c.Data || c.Received+c.Sent > 0 {
		if err := a.Store.Count(c.Received+c.Sent, time.Now()); err != nil {
			log.Printf("data used was not kept: %v", err)
		}
	}
	a.mu.Lock()
	was := a.cellular
	a.cellular = c
	a.mu.Unlock()
	if c.Registered && !was.Registered {
		a.kick()
	}
	a.changed()
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// Texts

func (a *App) received(t phone.Text) {
	added, err := a.Store.AddMessage(store.Message{ID: newID(), Number: t.Number, Body: t.Body, At: t.At})
	if err != nil {
		log.Printf("a text was not kept: %v", err)
	}
	if added {
		a.changed()
	}
}

// Text puts a text on its way. It waits here until there is a network.
func (a *App) Text(number, body string) error {
	if strings.TrimSpace(body) == "" {
		return errors.New("The message is empty")
	}
	if _, err := sms.Encode(number, body, 0); err != nil {
		return sentence(err)
	}
	_, err := a.Store.AddMessage(store.Message{ID: newID(), Number: sms.Digits(number), Body: body, At: time.Now(), Mine: true, Read: true, State: "sending"})
	if err == nil {
		a.kick()
		a.changed()
	}
	return err
}

func (a *App) Retry(id string) error {
	err := a.Store.EditMessages(func(m *store.Message) (bool, bool) {
		if m.ID != id || m.State != "failed" {
			return false, false
		}
		m.State, m.Why, m.Started, m.At = "sending", "", false, time.Now()
		return true, false
	})
	a.kick()
	a.changed()
	return err
}

// Remove takes back a text that has not gone out.
func (a *App) Remove(id string) error {
	defer a.changed()
	return a.Store.EditMessages(func(m *store.Message) (bool, bool) {
		return false, m.ID == id && m.Mine && (m.State == "failed" || m.State == "sending" && !m.Started)
	})
}

func (a *App) Read(key string) error {
	defer a.changed()
	return a.Store.EditMessages(func(m *store.Message) (bool, bool) {
		if m.Mine || m.Read || phone.Key(m.Number) != key {
			return false, false
		}
		m.Read = true
		return true, false
	})
}

func (a *App) kick() {
	select {
	case a.outbox <- struct{}{}:
	default:
	}
}

func (a *App) send(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.outbox:
		case <-time.After(15 * time.Second):
		}
		for a.sendNext() {
		}
	}
}

func (a *App) sendNext() bool {
	a.mu.Lock()
	up := a.cellular.Registered
	a.mu.Unlock()
	if !up {
		return false
	}
	var next *store.Message
	err := a.Store.EditMessages(func(m *store.Message) (bool, bool) {
		if next != nil || m.State != "sending" || m.Started {
			return false, false
		}
		m.Started = true
		c := *m
		next = &c
		return true, false
	})
	// A text whose start isn't on disk could go out twice.
	if err != nil {
		log.Printf("a text waits: %v", err)
		return false
	}
	if next == nil {
		return false
	}
	state, why := "sent", ""
	if err := a.Phone.Send(next.Number, next.Body); err != nil {
		log.Printf("a text was not sent: %v", err)
		state, why = "failed", refusal(err)
	}
	if err := a.Store.EditMessages(func(m *store.Message) (bool, bool) {
		if m.ID != next.ID {
			return false, false
		}
		m.State, m.Why = state, why
		return true, false
	}); err != nil {
		log.Printf("a text's state was not kept: %v", err)
	}
	a.changed()
	return true
}

func refusal(err error) string {
	var said *at.Error
	switch {
	case errors.Is(err, phone.ErrUnknown):
		return "The modem didn’t answer, so it may have been sent."
	case errors.As(err, &said):
		return "Not sent: the network refused it."
	}
	return "Not sent: " + err.Error() + "."
}

func sentence(err error) error {
	s := err.Error()
	return errors.New(strings.ToUpper(s[:1]) + s[1:])
}

// GPT

// whyNot says why GPT can't answer calls, "" if it can as far as is known
// without asking OpenAI.
func (a *App) whyNot() string {
	if err := a.Sound.Ready(); err != nil {
		if errors.Is(err, callaudio.ErrNotSetUp) {
			return "call sound isn’t set up"
		}
		return err.Error()
	}
	if a.Voice() == nil {
		return "no OpenAI key"
	}
	return ""
}

// known is whether the user named the number or has written to it.
func (a *App) known(number string) bool {
	key := phone.Key(number)
	if a.Store.Names()[key] != "" {
		return true
	}
	for _, m := range a.Store.Messages() {
		if m.Mine && phone.Key(m.Number) == key {
			return true
		}
	}
	return false
}

// Watching

func (a *App) watch() (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	a.mu.Lock()
	a.watchers[ch] = true
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		delete(a.watchers, ch)
		a.mu.Unlock()
	}
}

func (a *App) changed() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for ch := range a.watchers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// KeyFile is a key in a file only its owner reads.
type KeyFile string

func (f KeyFile) Read() string {
	data, err := os.ReadFile(string(f))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (f KeyFile) Set(key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 400 || strings.ContainsAny(key, " \t\r\n") {
		return errors.New("This is not an OpenAI key")
	}
	return store.WriteFile(string(f), []byte(key+"\n"))
}
