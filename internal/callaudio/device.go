package callaudio

import (
	"bufio"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
)

// Line is the open sound of a call. Read returns the next block: them, and
// us when the phone hears this side apart (nil if not). It paces the call.
type Line interface {
	Read() (them, us []int16, err error)
	Write(block []int16) error
	// Mic lets this side's microphone into the call, or keeps it out.
	Mic(on bool) error
	Close() error
}

// Device opens the sound of the call that is up.
type Device interface {
	// Ready says why GPT can't use the sound of calls, nil if it can.
	Ready() error
	Open() (Line, error)
}

// Config is how this phone's call sound is reached. It is found by a test
// call (celldock-f9900 probe) and kept in audio.json. Until Ready is set, GPT
// answers no calls: it would pick up and be heard by no one.
type Config struct {
	Ready    bool   `json:"ready"`
	Capture  string `json:"capture"`  // ALSA device, "hw:0,2"
	Channels int    `json:"channels"` // 2 if the sides are apart
	Them     int    `json:"them"`     // the channel the caller is on
	Playback string `json:"playback"`
	PlayRate int    `json:"play_rate"`
	// Mixer is set, as amixer takes it, once a call's sound opens, and Undo
	// when it closes.
	Mixer []string `json:"mixer"`
	Undo  []string `json:"undo"`
	// MicOn and MicOff let the room be heard by the caller, or not. GPT
	// speaks with the microphone off.
	MicOn  []string `json:"mic_on"`
	MicOff []string `json:"mic_off"`
}

type ALSA struct{ Path string }

var ErrNotSetUp = errors.New("call sound is not set up")

func (a ALSA) config() (Config, error) {
	c := Config{Capture: "hw:0,2", Channels: 2, PlayRate: 48000}
	data, err := os.ReadFile(a.Path)
	if err == nil {
		err = json.Unmarshal(data, &c)
	}
	if os.IsNotExist(err) {
		return c, ErrNotSetUp
	}
	if err == nil && (!c.Ready || c.Playback == "") {
		err = ErrNotSetUp
	}
	if err == nil && (c.PlayRate%Rate != 0 || c.Channels < 1 || c.Channels > 2) {
		err = errors.New("audio.json has a rate or channels that can't be used")
	}
	return c, err
}

func (a ALSA) Ready() error { _, err := a.config(); return err }

func (a ALSA) Open() (Line, error) {
	c, err := a.config()
	if err != nil {
		return nil, err
	}
	if err := SetMixer(c.Mixer); err != nil {
		return nil, err
	}
	l := &alsaLine{c: c}
	if l.rec, l.in, err = Capture(c.Capture, Rate, c.Channels); err != nil {
		_ = SetMixer(c.Undo)
		return nil, err
	}
	if l.play, l.out, err = Playback(c.Playback, c.PlayRate); err != nil {
		_ = l.Close()
		return nil, err
	}
	return l, nil
}

// Capture runs arecord; its sound is read as raw samples.
func Capture(device string, rate, channels int) (*exec.Cmd, io.Reader, error) {
	cmd := exec.Command("arecord", "-q", "-D", device, "-t", "raw", "-f", "S16_LE", "-r", strconv.Itoa(rate), "-c", strconv.Itoa(channels), "--period-size", strconv.Itoa(rate/50), "--buffer-size", strconv.Itoa(rate/50*8))
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return nil, nil, fmt.Errorf("call sound can't be recorded: %w", err)
	}
	return cmd, bufio.NewReaderSize(pipe, 1<<14), nil
}

// Playback runs aplay in stereo.
func Playback(device string, rate int) (*exec.Cmd, io.WriteCloser, error) {
	cmd := exec.Command("aplay", "-q", "-D", device, "-t", "raw", "-f", "S16_LE", "-r", strconv.Itoa(rate), "-c", "2", "--period-size", strconv.Itoa(rate/50), "--buffer-size", strconv.Itoa(rate/50*6))
	cmd.Stderr = os.Stderr
	pipe, err := cmd.StdinPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		return nil, nil, fmt.Errorf("sound can't be played into the call: %w", err)
	}
	return cmd, pipe, nil
}

// SetMixer sets controls written as "name=value".
func SetMixer(settings []string) error {
	for _, s := range settings {
		name, value, ok := strings.Cut(s, "=")
		if !ok {
			return fmt.Errorf("audio.json: %q is not name=value", s)
		}
		if out, err := exec.Command("amixer", "-q", "-c", "0", "cset", "name="+name, value).CombinedOutput(); err != nil {
			return fmt.Errorf("mixer %s: %w %s", name, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

type alsaLine struct {
	c         Config
	rec, play *exec.Cmd
	in        io.Reader
	out       io.WriteCloser
}

func (l *alsaLine) Read() (them, us []int16, err error) {
	raw := make([]byte, Block*2*l.c.Channels)
	if _, err := io.ReadFull(l.in, raw); err != nil {
		return nil, nil, fmt.Errorf("call sound stopped: %w", err)
	}
	them = make([]int16, Block)
	if l.c.Channels == 1 {
		for i := range them {
			them[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
		}
		return them, nil, nil
	}
	us = make([]int16, Block)
	for i := range them {
		a, b := int16(binary.LittleEndian.Uint16(raw[i*4:])), int16(binary.LittleEndian.Uint16(raw[i*4+2:]))
		if l.c.Them == 1 {
			a, b = b, a
		}
		them[i], us[i] = a, b
	}
	return them, us, nil
}

func (l *alsaLine) Write(block []int16) error {
	_, err := l.out.Write(Stereo(block, l.c.PlayRate/Rate))
	return err
}

// Stereo repeats each sample up times on both channels, sliding between
// them so that the steps can't be heard.
func Stereo(block []int16, up int) []byte {
	b := make([]byte, 0, len(block)*up*4)
	for i, s := range block {
		next := s
		if i+1 < len(block) {
			next = block[i+1]
		}
		for k := range up {
			v := uint16(int16(int(s) + (int(next)-int(s))*k/up))
			b = binary.LittleEndian.AppendUint16(b, v)
			b = binary.LittleEndian.AppendUint16(b, v)
		}
	}
	return b
}

func (l *alsaLine) Mic(on bool) error {
	if on {
		return SetMixer(l.c.MicOn)
	}
	return SetMixer(l.c.MicOff)
}

func (l *alsaLine) Close() error {
	if l.out != nil {
		_ = l.out.Close()
	}
	for _, cmd := range []*exec.Cmd{l.play, l.rec} {
		if cmd != nil && cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}
	return errors.Join(SetMixer(l.c.MicOn), SetMixer(l.c.Undo))
}
