// Package demo is a phone, a GPT and call sound that are made up, to look at
// the page on a computer and to test the app.
package demo

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/gpt"
	"celldock-f9900/internal/phone"
)

type Phone struct {
	events chan phone.Event
	mu     sync.Mutex
	n      int
	Did    []string
	Net    phone.Cellular
	// Refuse is what Send returns.
	Refuse error
	up     *phone.Call
}

func New() *Phone {
	return &Phone{events: make(chan phone.Event, 64), Net: phone.Cellular{Known: true, Registered: true, SIM: true, Operator: "China Telecom", Network: "4G", Signal: 84, Data: true, Received: 86 << 20}}
}

func (p *Phone) Events() <-chan phone.Event { return p.events }
func (p *Phone) Cellular() phone.Cellular   { p.mu.Lock(); defer p.mu.Unlock(); return p.Net }

func (p *Phone) did(format string, v ...any) {
	p.mu.Lock()
	p.Did = append(p.Did, fmt.Sprintf(format, v...))
	p.mu.Unlock()
}

// History is what the phone was told, in order.
func (p *Phone) History() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.Did...)
}

func (p *Phone) Send(number, text string) error {
	p.did("send %s %s", number, text)
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.Refuse
}

// Text is a text coming in.
func (p *Phone) Text(number, body string, at time.Time) {
	p.events <- phone.Event{Text: &phone.Text{Number: number, Body: body, At: at}}
}

// Ring is a call coming in.
func (p *Phone) Ring(number string) string {
	p.mu.Lock()
	p.n++
	c := phone.Call{ID: fmt.Sprint("call", p.n), Number: number, Incoming: true, State: phone.Ringing}
	p.up = &c
	p.mu.Unlock()
	p.events <- phone.Event{Call: &c}
	return c.ID
}

func (p *Phone) move(id string, s phone.State) error {
	p.mu.Lock()
	if p.up == nil || p.up.ID != id {
		p.mu.Unlock()
		return errors.New("there is no such call")
	}
	c := *p.up
	c.State = s
	if s == phone.Ended {
		p.up = nil
	}
	p.mu.Unlock()
	p.events <- phone.Event{Call: &c}
	return nil
}

func (p *Phone) Answer(id string) error { p.did("answer"); return p.move(id, phone.Active) }
func (p *Phone) HangUp(id string) error { p.did("hangup"); return p.move(id, phone.Ended) }

// Leave is the other person hanging up.
func (p *Phone) Leave(id string) { _ = p.move(id, phone.Ended) }

func (p *Phone) Mute(on bool) error    { p.did("mute %v", on); return nil }
func (p *Phone) Speaker(on bool) error { p.did("speaker %v", on); return nil }
func (p *Phone) SetData(on bool) error {
	p.did("data %v", on)
	p.mu.Lock()
	p.Net.Data = on
	p.mu.Unlock()
	return nil
}

// Voice says a script: a line of its own, then what it hears, and so on.
type Voice struct {
	Fail   error
	Script []string
	Every  time.Duration
}

func (v *Voice) CheckNow() error { return v.Fail }

func (v *Voice) Summarize(context.Context, string) (string, string, error) {
	return "Wants to move Friday to 3 pm", "Chen Yu asks to meet at 3 pm on Friday.", nil
}

func (v *Voice) Talk(context.Context, string) (gpt.Session, error) {
	if v.Fail != nil {
		return nil, v.Fail
	}
	return &session{v: v, events: make(chan gpt.Event, 64), done: make(chan struct{})}, nil
}

type session struct {
	v      *Voice
	events chan gpt.Event
	done   chan struct{}
	once   sync.Once
}

func (s *session) Events() <-chan gpt.Event { return s.events }
func (s *session) Hear([]byte) error        { return nil }
func (s *session) Silence() error           { return nil }
func (s *session) Close()                   { s.once.Do(func() { close(s.done) }) }
func (s *session) Greet() error {
	go func() {
		defer close(s.events)
		for i, line := range s.v.Script {
			e := gpt.Event{Said: line, Audio: nil}
			if i%2 == 1 {
				e = gpt.Event{Heard: line}
			}
			select {
			case s.events <- e:
			case <-s.done:
				return
			}
			select {
			case <-time.After(s.v.Every):
			case <-s.done:
				return
			}
		}
		<-s.done
	}()
	return nil
}

// Sound is a call's sound: a low hum from them, a higher one from us.
type Sound struct{ Unready error }

func (s Sound) Ready() error { return s.Unready }
func (s Sound) Open() (callaudio.Line, error) {
	return &line{t: time.NewTicker(20 * time.Millisecond)}, nil
}

type line struct {
	t *time.Ticker
	n int
}

func (l *line) Read() (them, us []int16, err error) {
	<-l.t.C
	them, us = make([]int16, callaudio.Block), make([]int16, callaudio.Block)
	for i := range them {
		x := float64(l.n) / callaudio.Rate * 2 * math.Pi
		them[i], us[i] = int16(3000*math.Sin(x*220)), int16(1500*math.Sin(x*440))
		l.n++
	}
	return them, us, nil
}
func (l *line) Write([]int16) error { return nil }
func (l *line) Mic(bool) error      { return nil }
func (l *line) Close() error        { l.t.Stop(); return nil }
