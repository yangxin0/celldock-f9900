package gpt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// Event is something a voice session said: Audio in μ-law at 8000 Hz, words
// it Heard or Said, or that it Closed, with Err if it was cut off.
type Event struct {
	Audio  []byte
	Heard  string
	Said   string
	Closed bool
	Err    error
}

// Session is a voice on a call.
type Session interface {
	Events() <-chan Event
	Hear(muLaw []byte) error
	// Greet makes it speak first; Silence keeps it listening only.
	Greet() error
	Silence() error
	Close()
}

type live struct {
	conn   *websocket.Conn
	events chan Event
	ctx    context.Context
	stop   context.CancelFunc
	mu     sync.Mutex
	n      int
}

type wire struct {
	Type       string `json:"type"`
	Delta      string `json:"delta"`
	Reason     string `json:"reason"`
	Delegation *struct {
		ID     string `json:"id"`
		Target string `json:"target"`
	} `json:"delegation"`
	Error *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Talk opens a session. ctx bounds only the opening.
func (c *Client) Talk(ctx context.Context, instructions string) (Session, error) {
	conn, res, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(c.url(), "http")+"/v1/live/sessions",
		&websocket.DialOptions{HTTPClient: c.client(), HTTPHeader: map[string][]string{"Authorization": {"Bearer " + c.Key}}})
	if err != nil {
		if res != nil && res.StatusCode == 401 {
			return nil, ErrKey
		}
		if res != nil && res.StatusCode != 101 {
			return nil, fmt.Errorf("GPT answered %d", res.StatusCode)
		}
		return nil, fmt.Errorf("GPT can't be reached: %w", err)
	}
	conn.SetReadLimit(8 << 20)
	s := &live{conn: conn, events: make(chan Event, 512)}
	s.ctx, s.stop = context.WithCancel(context.Background())
	err = s.send(map[string]any{"type": "session.start", "session": map[string]any{
		"model": liveModel, "instructions": instructions, "store": false,
		"audio":      map[string]any{"format": map[string]any{"type": "audio/pcmu", "rate": 8000}, "output": map[string]any{"voice": liveVoice}},
		"delegation": map[string]any{"type": "client"},
	}})
	for err == nil {
		var e wire
		if e, err = s.read(ctx); err != nil {
			break
		}
		switch e.Type {
		case "session.started":
			go s.follow()
			return s, nil
		case "error":
			err = refusal(e)
		case "session.closed":
			err = errors.New("GPT closed the session: " + e.Reason)
		}
	}
	s.stop()
	conn.CloseNow()
	return nil, err
}

func refusal(e wire) error {
	if e.Error == nil {
		return errors.New("GPT refused")
	}
	return errors.New("GPT refused: " + e.Error.Message)
}

func (s *live) read(ctx context.Context) (e wire, err error) {
	for {
		_, data, err := s.conn.Read(ctx)
		if err != nil {
			return e, err
		}
		if json.Unmarshal(data, &e) == nil {
			return e, nil
		}
	}
}

func (s *live) tell(e Event) {
	select {
	case s.events <- e:
	case <-s.ctx.Done():
	}
}

func (s *live) follow() {
	defer close(s.events)
	defer s.conn.CloseNow()
	for {
		e, err := s.read(s.ctx)
		if err != nil {
			s.tell(Event{Closed: true, Err: err})
			return
		}
		switch e.Type {
		case "session.output_audio.delta":
			if b, err := base64.StdEncoding.DecodeString(e.Delta); err == nil && len(b) > 0 {
				s.tell(Event{Audio: b})
			}
		case "session.input_transcript.delta":
			s.tell(Event{Heard: e.Delta})
		case "session.output_transcript.delta":
			s.tell(Event{Said: e.Delta})
		case "session.delegation.created":
			if e.Delegation != nil && e.Delegation.Target == "client" {
				_ = s.send(map[string]any{"type": "session.thinking.append", "delegation_id": e.Delegation.ID,
					"content": "Nothing can be looked up during this call. Take a message."})
			}
		case "error":
			s.tell(Event{Err: refusal(e)})
		case "session.closed":
			s.tell(Event{Closed: true})
			return
		}
	}
}

func (s *live) send(v map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.n++
	v["event_id"] = fmt.Sprintf("f9900_%d", s.n)
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	return s.conn.Write(ctx, websocket.MessageText, data)
}

func (s *live) Events() <-chan Event { return s.events }

func (s *live) Hear(b []byte) error {
	return s.send(map[string]any{"type": "session.input_audio.append", "audio": base64.StdEncoding.EncodeToString(b)})
}

func (s *live) instruct(text string) error {
	return s.send(map[string]any{"type": "session.instructions.append", "delegation_id": nil, "content": text})
}

func (s *live) Greet() error {
	return s.instruct("The call has connected. Say the greeting now, word for word.")
}

func (s *live) Silence() error {
	return s.instruct("The owner has taken over the call. Say nothing more until it ends.")
}

func (s *live) Close() {
	_ = s.send(map[string]any{"type": "session.close"})
	go func() { time.Sleep(3 * time.Second); s.stop() }()
}
