// Package phone is what the app asks of the phone it runs on.
package phone

import (
	"errors"
	"strings"
	"time"
)

// ErrUnknown means a text may or may not have gone out.
var ErrUnknown = errors.New("the modem did not answer, so it may have been sent")

// State is where a call stands.
type State string

const (
	Ringing State = "ringing"
	Dialing State = "dialing"
	Active  State = "active"
	Ended   State = "ended"
)

type Call struct {
	ID       string
	Number   string
	Incoming bool
	State    State
}

type Text struct {
	Number string
	Body   string
	At     time.Time
}

// Event is an incoming text or a change of a call; one of them is set.
type Event struct {
	Text *Text
	Call *Call
}

// Cellular is what the network and its data connection look like. Known is
// false when the modem could not be read.
type Cellular struct {
	Known      bool   `json:"known"`
	Registered bool   `json:"registered"`
	Roaming    bool   `json:"roaming"`
	Operator   string `json:"operator"`
	Network    string `json:"network"` // "4G"
	Signal     int    `json:"signal"`  // percent, -1 unknown
	SIM        bool   `json:"sim"`
	Data       bool   `json:"data"`
	WiFi       bool   `json:"wifi"`
	Received   uint64 `json:"-"` // bytes since the interface came up
	Sent       uint64 `json:"-"`
}

type Phone interface {
	Events() <-chan Event
	Cellular() Cellular
	// Send returns ErrUnknown when it can't tell whether the text went out.
	Send(number, text string) error
	Answer(id string) error
	HangUp(id string) error
	Mute(on bool) error
	Speaker(on bool) error
	SetData(on bool) error
}

// Key is what two spellings of one number share.
func Key(number string) string {
	n := strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(strings.TrimSpace(number))
	for _, p := range []string{"+86", "0086"} {
		if rest, ok := strings.CutPrefix(n, p); ok && rest != "" {
			return rest
		}
	}
	return n
}
