package app

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/gpt"
	"celldock-f9900/internal/phone"
	"celldock-f9900/internal/store"
)

const (
	// lead is how long before answering GPT is connected.
	lead = 5 * time.Second
	// longest and quiet end a call that only GPT is on.
	longest = 5 * time.Minute
	quiet   = 25 * time.Second
)

// call is one call from its first ring to its end. App.mu guards it, but
// for sound, which its own goroutine keeps.
type call struct {
	phoneID  string
	record   store.Call
	phase    string // "ringing", "dialing", "gpt", "you"
	since    time.Time
	answerAt time.Time // when GPT answers; zero if it won't
	why      string    // why GPT can't answer
	declined bool
	muted    bool
	speaker  bool
	ctx      context.Context
	stop     context.CancelFunc
	hurry    chan struct{}
	hurried  bool
	session  gpt.Session
	line     callaudio.Line
	done     chan struct{} // closed once the sound has been put away

	words    sync.Mutex
	turns    []store.Turn
	lastWord time.Time
	seconds  float64
	out      []int16
	loudThem float64
	loudUs   float64
	apart    bool // the phone hears the two sides apart
}

func (a *App) callChanged(p phone.Call) {
	a.mu.Lock()
	c := a.calls[p.ID]
	if c == nil {
		if p.State == phone.Ended {
			a.mu.Unlock()
			return
		}
		c = &call{phoneID: p.ID, phase: "dialing", since: time.Now(), hurry: make(chan struct{}),
			record: store.Call{ID: newID(), Number: p.Number, At: time.Now(), Incoming: p.Incoming}}
		c.ctx, c.stop = context.WithCancel(context.Background())
		if p.Incoming {
			c.phase = "ringing"
		}
		busy := len(a.calls) > 0
		a.calls[p.ID] = c
		a.order = append(a.order, p.ID)
		if p.Incoming && p.State == phone.Ringing && !busy {
			go a.standby(c)
		}
	}
	if p.Number != "" {
		c.record.Number = p.Number
	}
	switch p.State {
	case phone.Active:
		// Answered here, or in the phone's own Calls app.
		if c.phase == "ringing" || c.phase == "dialing" {
			c.phase, c.since, c.answerAt, c.record.How = "you", time.Now(), time.Time{}, "you"
			c.stop()
		}
	case phone.Ended:
		delete(a.calls, p.ID)
		for i, id := range a.order {
			if id == p.ID {
				a.order = append(a.order[:i:i], a.order[i+1:]...)
				break
			}
		}
		c.stop()
		go a.finish(c, time.Now())
	}
	a.mu.Unlock()
	a.changed()
}

// standby counts down to GPT answering.
func (a *App) standby(c *call) {
	s := a.Store.Settings()
	number := func() string { a.mu.Lock(); defer a.mu.Unlock(); return c.record.Number }
	if !s.GPT {
		return
	}
	if s.Who == "unknown" {
		time.Sleep(300 * time.Millisecond) // the number may come after the first ring
		if a.known(number()) {
			return
		}
	}
	cannot := func(why string) {
		a.mu.Lock()
		c.why, c.answerAt = why, time.Time{}
		a.mu.Unlock()
		log.Printf("GPT can't answer: %s", why)
		a.changed()
	}
	if why := a.whyNot(); why != "" {
		cannot(why)
		return
	}
	at := time.Now().Add(time.Duration(s.RingSeconds) * time.Second)
	a.mu.Lock()
	if c.phase != "ringing" || c.declined {
		a.mu.Unlock()
		return
	}
	c.answerAt = at
	a.mu.Unlock()
	a.changed()
	voice := a.Voice()
	checked := make(chan error, 1)
	go func() { checked <- voice.CheckNow() }()

	wait := func(until time.Time) error {
		t := time.NewTimer(time.Until(until))
		defer t.Stop()
		for {
			select {
			case <-c.ctx.Done():
				return c.ctx.Err()
			case <-c.hurry:
				return nil
			case <-t.C:
				return nil
			case err := <-checked:
				if err != nil {
					return reach(err)
				}
				checked = nil
			}
		}
	}
	if err := wait(at.Add(-lead)); err != nil {
		if c.ctx.Err() == nil {
			cannot(err.Error())
		}
		return
	}
	ctx, cancel := context.WithTimeout(c.ctx, 15*time.Second)
	session, err := voice.Talk(ctx, gpt.Instructions(s.Greeting, s.Instructions))
	cancel()
	if err != nil {
		if c.ctx.Err() == nil {
			cannot(reach(err).Error())
		}
		return
	}
	if err := wait(at); err != nil {
		session.Close()
		if c.ctx.Err() == nil {
			cannot(err.Error())
		}
		return
	}
	a.mu.Lock()
	if c.phase != "ringing" || c.declined || c.ctx.Err() != nil {
		a.mu.Unlock()
		session.Close()
		return
	}
	c.phase, c.since, c.answerAt, c.session, c.record.How = "gpt", time.Now(), time.Time{}, session, "gpt"
	c.done = make(chan struct{})
	a.mu.Unlock()
	a.changed()
	if err := a.Phone.Answer(c.phoneID); err != nil {
		session.Close()
		a.mu.Lock()
		close(c.done)
		c.phase, c.session, c.record.How, c.done = "ringing", nil, "", nil
		a.mu.Unlock()
		cannot("the call couldn’t be answered")
		return
	}
	a.carry(c)
}

func reach(err error) error {
	if errors.Is(err, gpt.ErrKey) {
		return errors.New("OpenAI didn’t accept the key")
	}
	log.Printf("GPT: %v", err)
	if strings.HasPrefix(err.Error(), "OpenAI answered") || strings.HasPrefix(err.Error(), "GPT ") && !strings.Contains(err.Error(), "reached") {
		return errors.New("OpenAI has a problem")
	}
	return errors.New("no internet")
}

// carry takes the sound between the call and GPT, and records it.
func (a *App) carry(c *call) {
	defer close(c.done)
	defer c.session.Close()
	line, err := a.Sound.Open()
	if err == nil {
		err = line.Mic(false)
	}
	if err != nil {
		log.Printf("call sound: %v", err)
		if line != nil {
			_ = line.Close()
		}
		a.mu.Lock()
		c.record.Title = "GPT couldn’t speak, so it hung up"
		a.mu.Unlock()
		_ = a.Phone.HangUp(c.phoneID)
		return
	}
	defer line.Close()
	a.mu.Lock()
	c.line = line
	// Taken over while the sound opened.
	if c.phase == "you" {
		_ = line.Mic(true)
	}
	a.mu.Unlock()
	rec, err := callaudio.Record(a.Store.Recording(c.record.ID))
	if err != nil {
		log.Printf("the call is not recorded: %v", err)
	} else {
		defer rec.Close()
		a.mu.Lock()
		c.record.Recording = true
		a.mu.Unlock()
	}
	c.words.Lock()
	c.lastWord = time.Now()
	c.words.Unlock()
	go a.follow(c)
	if err := c.session.Greet(); err != nil {
		log.Printf("GPT: %v", err)
	}
	began, hung := time.Now(), false
	var heard []int16
	for {
		them, us, err := line.Read()
		if err != nil {
			if c.ctx.Err() == nil {
				log.Printf("%v", err)
				a.hangUpGPT(c)
			}
			return
		}
		if c.ctx.Err() != nil {
			return
		}
		a.mu.Lock()
		mine := c.phase == "gpt"
		a.mu.Unlock()
		say := c.take(len(them), mine)
		if err := line.Write(say); err != nil && c.ctx.Err() == nil {
			log.Printf("sound into the call: %v", err)
			a.hangUpGPT(c)
		}
		side := say
		if !mine {
			side = us
		}
		if rec != nil {
			if err := rec.Add(them, side); err != nil {
				log.Printf("the recording stopped: %v", err)
				rec.Close()
				rec = nil
			}
		}
		c.words.Lock()
		c.seconds = time.Since(began).Seconds()
		if rec != nil {
			c.seconds = rec.Seconds()
		}
		c.apart = us != nil
		c.loudThem = c.loudThem*0.98 + loud(them)
		c.loudUs = c.loudUs*0.98 + loud(us)
		silent := time.Since(c.lastWord) > quiet
		c.words.Unlock()
		for i, s := range them {
			if !mine && i < len(us) {
				s = callaudio.Mix(s, us[i])
			}
			heard = append(heard, s)
		}
		if len(heard) >= callaudio.Rate/10 {
			_ = c.session.Hear(callaudio.EncodeMuLaw(heard))
			heard = heard[:0]
		}
		if mine && !hung && (silent || time.Since(began) > longest) {
			hung = true
			a.hangUpGPT(c)
		}
	}
}

func loud(b []int16) (sum float64) {
	for _, s := range b {
		sum += float64(s) * float64(s)
	}
	return sum
}

// take is the next n samples GPT says. Silence that piles up is dropped, so
// that it doesn't fall behind.
func (c *call) take(n int, mine bool) []int16 {
	c.words.Lock()
	defer c.words.Unlock()
	block := make([]int16, n)
	if !mine {
		c.out = nil
		return block
	}
	for len(c.out) > callaudio.Rate/2 && loud(c.out[:n])/float64(n) < 100*100 {
		c.out = c.out[n:]
	}
	c.out = c.out[copy(block, c.out):]
	return block
}

// follow keeps what GPT says and hears.
func (a *App) follow(c *call) {
	for e := range c.session.Events() {
		switch {
		case e.Closed:
			if c.ctx.Err() == nil {
				if e.Err != nil {
					log.Printf("GPT was cut off: %v", e.Err)
				}
				a.hangUpGPT(c)
			}
			return
		case e.Err != nil:
			log.Printf("GPT: %v", e.Err)
		case e.Audio != nil:
			c.words.Lock()
			c.out = append(c.out, callaudio.DecodeMuLaw(e.Audio)...)
			c.words.Unlock()
		case e.Said != "" || e.Heard != "":
			a.mu.Lock()
			mine := c.phase == "gpt"
			a.mu.Unlock()
			who, text := "gpt", e.Said
			if e.Heard != "" {
				who, text = "them", e.Heard
			}
			if !mine && who == "gpt" {
				continue // it was told to be silent, and is not heard
			}
			c.words.Lock()
			if !mine {
				who = "after"
				if c.apart {
					who = "them"
					if c.loudUs > c.loudThem {
						who = "you"
					}
				}
			}
			c.lastWord = time.Now()
			if n := len(c.turns); n > 0 && c.turns[n-1].Who == who {
				c.turns[n-1].Text += text
			} else if strings.TrimSpace(text) != "" {
				c.turns = append(c.turns, store.Turn{Who: who, Text: strings.TrimLeft(text, " "), At: max(0, c.seconds-1)})
			}
			c.words.Unlock()
			a.changed()
		}
	}
}

// hangUpGPT ends a call only GPT is on. Once the user is on it, it is theirs.
func (a *App) hangUpGPT(c *call) {
	a.mu.Lock()
	mine := c.phase == "gpt" && c.ctx.Err() == nil
	a.mu.Unlock()
	if mine {
		if err := a.Phone.HangUp(c.phoneID); err != nil {
			log.Printf("hanging up: %v", err)
		}
	}
}

func (a *App) finish(c *call, ended time.Time) {
	a.mu.Lock()
	done, r := c.done, &c.record
	switch {
	case r.How != "":
		r.Seconds = int(ended.Sub(c.since).Round(time.Second).Seconds())
		if r.TookOver > 0 {
			r.Seconds = int(ended.Sub(c.since).Seconds() + r.TookOver)
		}
	case c.declined || !r.Incoming:
		r.How = "declined"
	default:
		r.How = "missed"
	}
	r.Seen = r.How == "you" || r.How == "declined" || r.How == "gpt+you"
	speaker, muted := c.speaker, c.muted
	a.mu.Unlock()
	if done != nil {
		<-done
	}
	if speaker {
		_ = a.Phone.Speaker(false)
	}
	if muted {
		_ = a.Phone.Mute(false)
	}
	c.words.Lock()
	a.mu.Lock()
	r.Turns = c.turns
	kept := *r
	a.mu.Unlock()
	c.words.Unlock()
	if err := a.Store.PutCall(kept); err != nil {
		log.Printf("a call was not kept: %v", err)
	}
	a.changed()
	a.summarize(kept)
}

func (a *App) summarize(r store.Call) {
	spoke, b := false, strings.Builder{}
	for _, t := range r.Turns {
		who := map[string]string{"gpt": "Assistant", "them": "Caller", "you": "Owner", "after": "Caller or owner"}[t.Who]
		fmt.Fprintf(&b, "%s: %s\n", who, t.Text)
		spoke = spoke || t.Who != "gpt"
	}
	voice := a.Voice()
	if !spoke || voice == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	title, summary, err := voice.Summarize(ctx, b.String())
	if err != nil {
		log.Printf("the call was not summed up: %v", err)
		return
	}
	// It may have been deleted meanwhile.
	now, ok := a.Store.Call(r.ID)
	if !ok {
		return
	}
	now.Title, now.Summary = title, summary
	if err := a.Store.PutCall(now); err != nil {
		log.Printf("a summary was not kept: %v", err)
	}
	a.changed()
}

// Do acts on the call that is up.
func (a *App) Do(action string) error {
	a.mu.Lock()
	if len(a.order) == 0 {
		a.mu.Unlock()
		return errors.New("The call has ended")
	}
	c := a.calls[a.order[0]]
	id, phase := c.phoneID, c.phase
	defer a.changed()
	switch action {
	case "answer":
		if phase != "ringing" {
			a.mu.Unlock()
			return errors.New("The call is already answered")
		}
		c.stop()
		c.answerAt = time.Time{}
		a.mu.Unlock()
		return a.Phone.Answer(id)
	case "hangup":
		if phase == "ringing" {
			c.declined = true
		}
		c.stop()
		a.mu.Unlock()
		return a.Phone.HangUp(id)
	case "gpt":
		if c.answerAt.IsZero() || c.hurried {
			why := c.why
			a.mu.Unlock()
			if why == "" {
				return errors.New("GPT isn’t answering this call")
			}
			return errors.New("GPT can’t answer: " + why)
		}
		c.hurried = true
		close(c.hurry)
		a.mu.Unlock()
		return nil
	case "takeover":
		if phase != "gpt" {
			a.mu.Unlock()
			return errors.New("GPT isn’t on this call")
		}
		c.words.Lock()
		at := max(c.seconds, 0.1)
		c.words.Unlock()
		c.phase, c.since, c.record.How, c.record.TookOver = "you", time.Now(), "gpt+you", at
		session, line, speaker := c.session, c.line, c.speaker
		c.speaker = false
		a.mu.Unlock()
		var err error
		if line != nil {
			err = line.Mic(true)
		}
		if speaker {
			err = errors.Join(err, a.Phone.Speaker(false))
		}
		return errors.Join(err, session.Silence())
	case "speaker":
		on := !c.speaker
		a.mu.Unlock()
		if err := a.Phone.Speaker(on); err != nil {
			return err
		}
		a.mu.Lock()
		c.speaker = on
		a.mu.Unlock()
		return nil
	case "mute":
		on := !c.muted
		a.mu.Unlock()
		if phase != "you" {
			return errors.New("You aren’t on this call")
		}
		if err := a.Phone.Mute(on); err != nil {
			return err
		}
		a.mu.Lock()
		c.muted = on
		a.mu.Unlock()
		return nil
	}
	a.mu.Unlock()
	return errors.New("There is no such action")
}
