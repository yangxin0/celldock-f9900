package gpt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestACallWithGPT(t *testing.T) {
	got := make(chan map[string]any, 16)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer k" {
			w.WriteHeader(401)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		say := func(s string) { _ = c.Write(r.Context(), websocket.MessageText, []byte(s)) }
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var m map[string]any
			_ = json.Unmarshal(data, &m)
			got <- m
			switch m["type"] {
			case "session.start":
				say(`{"type":"session.started"}`)
			case "session.instructions.append":
				say(`{"type":"session.output_audio.delta","delta":"` + base64.StdEncoding.EncodeToString([]byte{1, 2}) + `"}`)
				say(`{"type":"session.output_transcript.delta","delta":"Hello"}`)
				say(`{"type":"session.input_transcript.delta","delta":"Hi"}`)
			case "session.close":
				say(`{"type":"session.closed"}`)
			}
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := (&Client{Key: "wrong", Base: srv.URL}).Talk(ctx, ""); !errors.Is(err, ErrKey) {
		t.Fatal(err)
	}
	s, err := (&Client{Key: "k", Base: srv.URL}).Talk(ctx, Instructions("Any message?", "Be kind."))
	if err != nil {
		t.Fatal(err)
	}
	start := <-got
	session := start["session"].(map[string]any)
	if text := session["instructions"].(string); !strings.Contains(text, "This call is recorded. Any message?") || !strings.Contains(text, "Be kind.") {
		t.Error(text)
	}
	if session["store"] != false {
		t.Error("OpenAI is asked to keep the call")
	}
	if err := s.Greet(); err != nil {
		t.Fatal(err)
	}
	if e := <-s.Events(); len(e.Audio) != 2 {
		t.Errorf("%+v", e)
	}
	if e := <-s.Events(); e.Said != "Hello" {
		t.Errorf("%+v", e)
	}
	if e := <-s.Events(); e.Heard != "Hi" {
		t.Errorf("%+v", e)
	}
	s.Close()
	if e := <-s.Events(); !e.Closed || e.Err != nil {
		t.Errorf("%+v", e)
	}
}

func TestSummary(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"output":[{"type":"reasoning"},{"type":"message","content":[{"type":"output_text","text":"Move Friday to 3 pm\nChen Yu asks to meet at 3 pm.\n"}]}]}`))
	}))
	defer srv.Close()
	title, summary, err := (&Client{Key: "k", Base: srv.URL}).Summarize(context.Background(), "Caller: hi")
	if err != nil || title != "Move Friday to 3 pm" || summary != "Chen Yu asks to meet at 3 pm." {
		t.Fatal(title, summary, err)
	}
}
