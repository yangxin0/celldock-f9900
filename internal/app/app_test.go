package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"celldock-f9900/internal/at"
	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/demo"
	"celldock-f9900/internal/phone"
	"celldock-f9900/internal/store"
)

type world struct {
	*App
	phone *demo.Phone
	voice *demo.Voice
}

func open(t *testing.T, sound callaudio.Device) world {
	t.Helper()
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := world{phone: demo.New(), voice: &demo.Voice{Script: []string{"Hello.", "Can we move Friday?", "I'll pass that on."}, Every: 30 * time.Millisecond}}
	w.App = New(Options{Phone: w.phone, Store: s, Sound: sound, Voice: func() Voice { return w.voice }})
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	go w.Run(ctx)
	return w
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func (w world) phase() string {
	if c := w.state().Call; c != nil {
		return c.Phase
	}
	return ""
}

// ringing is a call GPT counts down for.
func (w world) ringing(t *testing.T) string {
	t.Helper()
	id := w.phone.Ring("5550119")
	until(t, "the countdown", func() bool { c := w.state().Call; return c != nil && c.AnswerAt != nil })
	return id
}

func TestGPTAnswersIsRecordedAndIsTakenOver(t *testing.T) {
	w := open(t, demo.Sound{})
	id := w.ringing(t)
	if err := w.Do("gpt"); err != nil {
		t.Fatal(err)
	}
	until(t, "GPT's words", func() bool {
		c := w.state().Call
		return c != nil && c.Phase == "gpt" && len(c.Turns) >= 2 && c.Recorded
	})
	if err := w.Do("takeover"); err != nil {
		t.Fatal(err)
	}
	if w.phase() != "you" {
		t.Fatal(w.phase())
	}
	time.Sleep(100 * time.Millisecond)
	if w.phase() != "you" {
		t.Fatal("GPT hung up a call that was taken over")
	}
	w.phone.Leave(id)
	until(t, "the call kept with its summary", func() bool { c := w.Store.Calls(); return len(c) == 1 && c[0].Title != "" })
	c := w.Store.Calls()[0]
	if c.How != "gpt+you" || c.TookOver <= 0 || !c.Recording || c.Turns[0].Who != "gpt" || c.Turns[1].Who != "them" {
		t.Fatalf("%+v", c)
	}
	if sound, err := callaudio.Mono(w.Store.Recording(c.ID)); err != nil || len(sound) < 1000 {
		t.Fatal(len(sound), err)
	}
	if err := w.Store.DeleteCall(c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(w.Store.Recording(c.ID)); !os.IsNotExist(err) {
		t.Fatal("the recording outlived its call")
	}
}

// A GPT that can't be heard must never pick up.
func TestGPTLeavesTheCallAlone(t *testing.T) {
	for name, c := range map[string]struct {
		sound callaudio.Device
		set   func(world)
		why   string
	}{
		"sound isn't set up": {demo.Sound{Unready: callaudio.ErrNotSetUp}, func(world) {}, "call sound isn’t set up"},
		"no internet":        {demo.Sound{}, func(w world) { w.voice.Fail = errors.New("dial tcp: timeout") }, "no internet"},
		"off":                {demo.Sound{}, func(w world) { s := w.Store.Settings(); s.GPT = false; _ = w.Store.SetSettings(s) }, ""},
		"someone known": {demo.Sound{}, func(w world) {
			s := w.Store.Settings()
			s.Who = "unknown"
			_ = w.Store.SetSettings(s)
			_ = w.Store.SetName("5550119", "Chen Yu")
		}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := open(t, c.sound)
			c.set(w)
			id := w.phone.Ring("+865550119")
			until(t, "ringing, with the reason", func() bool { v := w.state().Call; return v != nil && v.Why == c.why && v.AnswerAt == nil })
			time.Sleep(400 * time.Millisecond)
			if v := w.state().Call; v.Phase != "ringing" || v.AnswerAt != nil || v.Why != c.why {
				t.Fatalf("%+v", v)
			}
			if err := w.Do("gpt"); err == nil {
				t.Fatal("GPT was let answer")
			}
			w.phone.Leave(id)
			until(t, "missed", func() bool { l := w.Store.Calls(); return len(l) == 1 && l[0].How == "missed" })
			if slices.Contains(w.phone.History(), "answer") {
				t.Fatal("answered")
			}
		})
	}
}

func TestYouAnswerFirst(t *testing.T) {
	w := open(t, demo.Sound{})
	id := w.ringing(t)
	if err := w.Do("answer"); err != nil {
		t.Fatal(err)
	}
	until(t, "you", func() bool { return w.phase() == "you" })
	if w.state().Call.Recorded {
		t.Fatal("your own call is recorded")
	}
	w.phone.Leave(id)
	until(t, "kept", func() bool { l := w.Store.Calls(); return len(l) == 1 && l[0].How == "you" && !l[0].Recording })
}

func TestTextsWaitForTheNetworkAndGoOnce(t *testing.T) {
	w := open(t, demo.Sound{})
	until(t, "a first look", func() bool { return w.state().Cellular.Known })
	w.mu.Lock()
	w.cellular.Registered = false
	w.mu.Unlock()
	if err := w.Text("555 0119", "hi"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if m := w.Store.Messages()[0]; m.State != "sending" || m.Started || len(w.phone.History()) != 0 {
		t.Fatalf("%+v %v", m, w.phone.History())
	}
	w.look() // the network is back
	until(t, "sent", func() bool { return w.Store.Messages()[0].State == "sent" })
	if h := w.phone.History(); len(h) != 1 || h[0] != "send 5550119 hi" {
		t.Fatal(h)
	}
	if err := w.Text("Lin Wei", "hi"); err == nil {
		t.Fatal("a name was taken for a number")
	}
}

func TestAFailedTextIsNotTriedAgainByItself(t *testing.T) {
	for err, why := range map[error]string{&at.Error{Line: "+CMS ERROR: 38"}: "refused", phone.ErrUnknown: "may have been sent"} {
		w := open(t, demo.Sound{})
		w.phone.Refuse = err
		until(t, "a first look", func() bool { return w.state().Cellular.Known })
		_ = w.Text("10000", "hi")
		until(t, "failed", func() bool { return w.Store.Messages()[0].State == "failed" })
		w.look()
		time.Sleep(50 * time.Millisecond)
		m := w.Store.Messages()[0]
		if !strings.Contains(m.Why, why) || len(w.phone.History()) != 1 {
			t.Fatalf("%+v %v", m, w.phone.History())
		}
	}
}

func TestOnlyThePageMayUseTheAPI(t *testing.T) {
	w := open(t, demo.Sound{})
	h := w.Handler(fstest.MapFS{"index.html": {Data: []byte("page")}}, "secret", "127.0.0.1:7883")
	ask := func(method, path, host, cookie, origin string) int {
		r := httptest.NewRequest(method, path, strings.NewReader("{}"))
		r.Host = host
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "celldock", Value: cookie})
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		_, _ = io.Copy(io.Discard, rec.Body)
		return rec.Code
	}
	const host, origin = "127.0.0.1:7883", "http://127.0.0.1:7883"
	for _, c := range []struct {
		method, path, host, cookie, origin string
		want                               int
	}{
		{"GET", "/", host, "", "", 403},
		{"GET", "/?token=wrong", host, "", "", 403},
		{"GET", "/?token=secret", host, "", "", 303},
		{"GET", "/api/state", host, "", "", 403},
		{"GET", "/api/state", host, "secret", "", 200},
		{"GET", "/api/state", "evil.example:7883", "secret", "", 403},
		{"POST", "/api/seen", host, "secret", "", 403},
		{"POST", "/api/seen", host, "secret", "http://evil.example", 403},
		{"POST", "/api/seen", host, "secret", origin, 200},
	} {
		if got := ask(c.method, c.path, c.host, c.cookie, c.origin); got != c.want {
			t.Errorf("%s %s host %s cookie %q origin %q: %d, want %d", c.method, c.path, c.host, c.cookie, c.origin, got, c.want)
		}
	}
}
