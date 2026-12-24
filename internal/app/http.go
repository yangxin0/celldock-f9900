package app

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"sort"
	"time"

	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/phone"
	"celldock-f9900/internal/store"
)

type threadView struct {
	Key    string    `json:"key"`
	Number string    `json:"number"`
	Name   string    `json:"name"`
	Last   string    `json:"last"`
	At     time.Time `json:"at"`
	State  string    `json:"state,omitempty"`
	Unread int       `json:"unread"`
}

type callView struct {
	store.Call
	Key  string `json:"key"`
	Name string `json:"name"`
}

type liveView struct {
	Number   string       `json:"number"`
	Name     string       `json:"name"`
	Phase    string       `json:"phase"`
	Since    time.Time    `json:"since"`
	AnswerAt *time.Time   `json:"answer_at,omitempty"`
	Why      string       `json:"why,omitempty"`
	Recorded bool         `json:"recorded"`
	Muted    bool         `json:"muted"`
	Speaker  bool         `json:"speaker"`
	Turns    []store.Turn `json:"turns"`
}

type stateView struct {
	Now      time.Time         `json:"now"`
	Cellular phone.Cellular    `json:"cellular"`
	Today    uint64            `json:"today"`
	Month    uint64            `json:"month"`
	Settings store.Settings    `json:"settings"`
	Key      bool              `json:"key"`
	WhyNot   string            `json:"why_not"`
	Call     *liveView         `json:"call"`
	Threads  []threadView      `json:"threads"`
	Calls    []callView        `json:"calls"`
	Names    map[string]string `json:"names"`
}

func (a *App) state() stateView {
	now := time.Now()
	v := stateView{Now: now, Settings: a.Store.Settings(), Key: a.Voice() != nil, WhyNot: a.whyNot(), Names: a.Store.Names(), Threads: []threadView{}, Calls: []callView{}}
	v.Today, v.Month = a.Store.Used(now)
	at := map[string]int{}
	for _, m := range a.Store.Messages() {
		key := phone.Key(m.Number)
		i, ok := at[key]
		if !ok {
			i = len(v.Threads)
			at[key] = i
			v.Threads = append(v.Threads, threadView{Key: key, Name: v.Names[key]})
		}
		t := &v.Threads[i]
		t.Number, t.Last, t.At, t.State = m.Number, m.Body, m.At, m.State
		if !m.Mine && !m.Read {
			t.Unread++
		}
	}
	sort.SliceStable(v.Threads, func(i, j int) bool { return v.Threads[i].At.After(v.Threads[j].At) })
	calls := a.Store.Calls()
	for i := len(calls) - 1; i >= 0; i-- {
		c := calls[i]
		c.Turns = nil
		key := phone.Key(c.Number)
		v.Calls = append(v.Calls, callView{Call: c, Key: key, Name: v.Names[key]})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	v.Cellular = a.cellular
	if len(a.order) > 0 {
		c := a.calls[a.order[0]]
		c.words.Lock()
		v.Call = &liveView{Number: c.record.Number, Name: v.Names[phone.Key(c.record.Number)], Phase: c.phase, Since: c.since, Why: c.why,
			Recorded: c.record.Recording, Muted: c.muted, Speaker: c.speaker, Turns: append([]store.Turn{}, c.turns...)}
		c.words.Unlock()
		if !c.answerAt.IsZero() {
			t := c.answerAt
			v.Call.AnswerAt = &t
		}
	}
	return v
}

func answer(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		v = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(v)
}

// Handler serves the page and its API. Everything but opening the page with
// the token needs the cookie that gives, and changes must come from the page
// itself: any program or web page on the phone can reach this port.
func (a *App) Handler(page fs.FS, token, host string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServerFS(page))
	mux.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { answer(w, a.state(), nil) })
	mux.HandleFunc("GET /api/events", a.events)
	mux.HandleFunc("GET /api/thread", func(w http.ResponseWriter, r *http.Request) {
		list, key := []store.Message{}, r.FormValue("key")
		for _, m := range a.Store.Messages() {
			if phone.Key(m.Number) == key {
				list = append(list, m)
			}
		}
		answer(w, list, nil)
	})
	mux.HandleFunc("GET /api/call", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.Store.Call(r.FormValue("id"))
		if !ok {
			answer(w, nil, errors.New("This call is deleted"))
			return
		}
		key := phone.Key(c.Number)
		answer(w, callView{Call: c, Key: key, Name: a.Store.Names()[key]}, nil)
	})
	mux.HandleFunc("GET /api/recording.wav", func(w http.ResponseWriter, r *http.Request) {
		c, ok := a.Store.Call(r.FormValue("id"))
		if !ok {
			http.NotFound(w, r)
			return
		}
		sound, err := callaudio.Mono(a.Store.Recording(c.ID))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "audio/wav")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, "", c.At, bytes.NewReader(sound))
	})
	type body struct {
		Number   string          `json:"number"`
		Text     string          `json:"text"`
		ID       string          `json:"id"`
		Key      string          `json:"key"`
		Name     string          `json:"name"`
		Action   string          `json:"action"`
		On       bool            `json:"on"`
		Settings *store.Settings `json:"settings"`
	}
	post := func(path string, do func(body) error) {
		mux.HandleFunc("POST /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			var b body
			err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&b)
			if err == nil {
				err = do(b)
			}
			answer(w, map[string]bool{"ok": true}, err)
		})
	}
	post("send", func(b body) error { return a.Text(b.Number, b.Text) })
	post("retry", func(b body) error { return a.Retry(b.ID) })
	post("remove", func(b body) error { return a.Remove(b.ID) })
	post("read", func(b body) error { return a.Read(b.Key) })
	post("name", func(b body) error { defer a.changed(); return a.Store.SetName(b.Key, b.Name) })
	post("seen", func(b body) error { defer a.changed(); return a.Store.SeeCalls() })
	post("call", func(b body) error { return a.Do(b.Action) })
	post("delete-call", func(b body) error { defer a.changed(); return a.Store.DeleteCall(b.ID) })
	post("data", func(b body) error { defer a.look(); return a.Phone.SetData(b.On) })
	post("settings", func(b body) error {
		if b.Settings == nil {
			return errors.New("There are no settings here")
		}
		defer a.changed()
		return a.Store.SetSettings(*b.Settings)
	})
	post("key", func(b body) error {
		if a.SetKey == nil {
			return errors.New("The key can’t be changed here")
		}
		defer a.changed()
		return a.SetKey(b.Key)
	})
	same := func(s string) bool { return subtle.ConstantTimeCompare([]byte(s), []byte(token)) == 1 }
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host {
			http.Error(w, "Open this app on the phone", http.StatusForbidden)
			return
		}
		if t := r.URL.Query().Get("token"); r.Method == http.MethodGet && r.URL.Path == "/" && t != "" && same(t) {
			http.SetCookie(w, &http.Cookie{Name: "celldock", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		if c, err := r.Cookie("celldock"); err != nil || !same(c.Value) {
			http.Error(w, "Open CellDock from the phone's apps", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("Origin") != "http://"+host {
			http.Error(w, "Only the app itself may do this", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		mux.ServeHTTP(w, r)
	})
}

func (a *App) events(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	flush := http.NewResponseController(w)
	ch, stop := a.watch()
	defer stop()
	for {
		data, err := json.Marshal(a.state())
		if err != nil {
			return
		}
		if _, err := w.Write(append(append([]byte("data: "), data...), "\n\n"...)); err != nil || flush.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(20 * time.Second):
		case <-ch:
			time.Sleep(60 * time.Millisecond) // several changes at once are told as one
		}
	}
}
