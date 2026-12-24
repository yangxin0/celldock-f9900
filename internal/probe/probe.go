// Package probe finds, in one test call, how the phone hears a call and
// which way sound gets into it. It answers the next incoming call, records
// it, and plays 1 beep by way 1, 2 beeps by way 2, and so on. The caller says
// how many beeps came through.
package probe

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/phone"
)

// Way is one way into a call.
type Way struct {
	Name    string
	Device  string
	Mixer   []string
	Speaker bool
}

var Ways = []Way{
	{Name: "digital FM as the microphone", Device: "hw:0,4", Mixer: []string{"AD IISMUX=1"}},
	{Name: "main playback", Device: "hw:0,0"},
	{Name: "deep buffer playback", Device: "hw:0,5"},
	{Name: "main playback, looped in the codec", Device: "hw:0,0", Mixer: []string{"Aud Loop in VBC Switch=on"}},
	{Name: "main playback through the loudspeaker", Device: "hw:0,0", Speaker: true},
}

const (
	talk = 8 * time.Second // the caller speaks first
	rest = 1200 * time.Millisecond
	rate = 48000
)

func hz(way int) float64 { return 700 + 150*float64(way) }

// Beeps is n beeps of a quarter second, in stereo.
func Beeps(n int, hz float64) []byte {
	var b []byte
	for range n {
		for i := range rate / 2 {
			v := 0.0
			if i < rate/4 {
				v = 9000 * math.Sin(2*math.Pi*hz*float64(i)/rate) * math.Min(1, math.Min(float64(i), float64(rate/4-i))/480)
			}
			s := uint16(int16(v))
			b = binary.LittleEndian.AppendUint16(b, s)
			b = binary.LittleEndian.AppendUint16(b, s)
		}
	}
	return b
}

// Tone is how much of a block is one frequency, 0 to 1.
func Tone(x []float64, hz, rate float64) float64 {
	k := 2 * math.Cos(2*math.Pi*hz/rate)
	var a, b, all float64
	for _, v := range x {
		a, b = v+k*a-b, a
		all += v * v
	}
	if all == 0 {
		return 0
	}
	return math.Min(1, 2*(a*a+b*b-k*a*b)/(all*float64(len(x))))
}

type span struct{ from, to float64 }

// Run waits for a call and tries every way on it.
func Run(ctx context.Context, p phone.Phone, dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	log.Print("call the phone now")
	var id string
	for id == "" {
		select {
		case <-ctx.Done():
			return errors.New("no call came")
		case e := <-p.Events():
			if e.Call != nil && e.Call.Incoming && e.Call.State == phone.Ringing {
				id = e.Call.ID
			}
		}
	}
	gone := make(chan struct{})
	go func() {
		for e := range p.Events() {
			if e.Call != nil && e.Call.ID == id && e.Call.State == phone.Ended {
				close(gone)
				return
			}
		}
	}()
	if err := p.Answer(id); err != nil {
		return err
	}
	defer p.HangUp(id)
	log.Print("answered")
	began := time.Now()
	wait := func(d time.Duration) bool {
		select {
		case <-gone:
			return false
		case <-ctx.Done():
			return false
		case <-time.After(d):
			return true
		}
	}
	if !wait(1500 * time.Millisecond) {
		return errors.New("the call ended early")
	}
	type take struct {
		file     string
		channels int
		cmd      *exec.Cmd
		began    time.Time
	}
	var takes []take
	for _, d := range []struct {
		device   string
		channels int
	}{{"hw:0,2", 2}, {"hw:0,3", 2}, {"hw:0,3", 1}} {
		if len(takes) > 0 && takes[len(takes)-1].file == "3.raw" {
			break
		}
		file := d.device[5:] + ".raw"
		cmd := exec.Command("arecord", "-q", "-D", d.device, "-t", "raw", "-f", "S16_LE", "-r", "8000", "-c", fmt.Sprint(d.channels), "--period-size", "160", "--buffer-size", "1280", filepath.Join(dir, file))
		var said strings.Builder
		cmd.Stderr = &said
		if err := cmd.Start(); err != nil {
			return err
		}
		died := make(chan struct{})
		go func() { _ = cmd.Wait(); close(died) }()
		select {
		case <-died:
			log.Printf("%s with %d channels can't be recorded: %s", d.device, d.channels, strings.TrimSpace(said.String()))
		case <-time.After(700 * time.Millisecond):
			takes = append(takes, take{file, d.channels, cmd, time.Now().Add(-700 * time.Millisecond)})
			log.Printf("recording %s, %d channels", d.device, d.channels)
		}
	}
	stopped := false
	stop := func() {
		if !stopped {
			stopped = true
			for _, t := range takes {
				_ = t.cmd.Process.Kill()
			}
		}
	}
	defer stop()
	log.Printf("the caller speaks for %s", talk)
	speech := time.Now()
	ok := wait(talk)
	played := make([]span, len(Ways))
	at := time.Now()
	for i, w := range Ways {
		if !ok {
			break
		}
		from := time.Now()
		err := try(p, w, Beeps(i+1, hz(i+1)))
		played[i] = span{from.Sub(began).Seconds(), time.Since(began).Seconds()}
		if err != nil {
			log.Printf("way %d, %s: %v", i+1, w.Name, err)
		} else {
			log.Printf("way %d, %s: played", i+1, w.Name)
		}
		ok = wait(rest)
	}
	if ok {
		log.Print("the caller says how many beeps came through")
		wait(talk)
	}
	stop()
	time.Sleep(200 * time.Millisecond)
	for _, t := range takes {
		raw, err := os.ReadFile(filepath.Join(dir, t.file))
		if err != nil {
			return err
		}
		offset := t.began.Sub(began).Seconds()
		for ch := range t.channels {
			x := channel(raw, t.channels, ch)
			cut := func(from, to float64) []float64 {
				a, b := int((from-offset)*8000), int((to-offset)*8000)
				a, b = min(max(a, 0), len(x)), min(max(b, 0), len(x))
				return x[a:max(a, b)]
			}
			log.Printf("%s channel %d: %.1f s, caller speaking %.0f", t.file, ch, float64(len(x))/8000, level(cut(speech.Sub(began).Seconds(), at.Sub(began).Seconds())))
			for i, s := range played {
				if s.to > 0 {
					log.Printf("  way %d: level %.0f, tone %.2f", i+1, level(cut(s.from, s.to)), strongest(cut(s.from, s.to), hz(i+1)))
				}
			}
		}
	}
	return nil
}

var value = regexp.MustCompile(`: values=(\S+)`)

// try plays by one way and puts the mixer back as it was.
func try(p phone.Phone, w Way, sound []byte) (err error) {
	var undo []string
	for _, s := range w.Mixer {
		name, _, _ := strings.Cut(s, "=")
		out, err := exec.Command("amixer", "-c", "0", "cget", "name="+name).Output()
		m := value.FindSubmatch(out)
		if err != nil || m == nil {
			return fmt.Errorf("%s can't be read", name)
		}
		undo = append(undo, name+"="+string(m[1]))
	}
	defer func() { err = errors.Join(err, callaudio.SetMixer(undo)) }()
	if err := callaudio.SetMixer(w.Mixer); err != nil {
		return err
	}
	if w.Speaker {
		if err := p.Speaker(true); err != nil {
			return err
		}
		defer p.Speaker(false)
		time.Sleep(500 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(len(sound)/4)*time.Second/rate+2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "aplay", "-q", "-D", w.Device, "-t", "raw", "-f", "S16_LE", "-r", fmt.Sprint(rate), "-c", "2")
	cmd.Stdin = strings.NewReader(string(sound))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%w %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func channel(raw []byte, channels, ch int) []float64 {
	x := make([]float64, len(raw)/2/channels)
	for i := range x {
		x[i] = float64(int16(binary.LittleEndian.Uint16(raw[(i*channels+ch)*2:])))
	}
	return x
}

func level(x []float64) float64 {
	var sum float64
	for _, v := range x {
		sum += v * v
	}
	return math.Sqrt(sum / math.Max(1, float64(len(x))))
}

// strongest is the clearest a tone gets in any tenth of a second.
func strongest(x []float64, hz float64) (best float64) {
	for ; len(x) >= 800; x = x[400:] {
		if level(x[:800]) > 20 {
			best = math.Max(best, Tone(x[:800], hz, 8000))
		}
	}
	return best
}
