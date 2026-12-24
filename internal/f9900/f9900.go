// Package f9900 is the phone itself. Texts go out and the network is read
// straight from the modem, over a spare AT port. Calls and incoming texts
// come through the phone's own modem manager on D-Bus: it owns the port the
// modem reports them on, and it sets up a call's sound. The app runs beside
// it and never stops or changes it.
package f9900

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"

	"celldock-f9900/internal/at"
	"celldock-f9900/internal/phone"
	"celldock-f9900/internal/sms"
)

const (
	mm         = "org.freedesktop.ModemManager1"
	voice      = mm + ".Modem.Voice"
	messaging  = mm + ".Modem.Messaging"
	callIface  = mm + ".Call"
	smsIface   = mm + ".Sms"
	properties = "org.freedesktop.DBus.Properties"
)

type Options struct {
	Port      string // "/dev/stty_lte7"
	Interface string // the cellular network interface, "seth_lte0"
	UID       int    // whose desktop session holds the call's speaker and microphone
}

type Phone struct {
	o      Options
	bus    *dbus.Conn
	events chan phone.Event
	mu     sync.Mutex
	port   *at.Port
	ref    byte
	calls  map[dbus.ObjectPath]phone.Call
}

func Open(ctx context.Context, o Options) (*Phone, error) {
	bus, err := dbus.ConnectSystemBus()
	if err != nil {
		return nil, fmt.Errorf("the system bus: %w", err)
	}
	p := &Phone{o: o, bus: bus, events: make(chan phone.Event, 64), calls: map[dbus.ObjectPath]phone.Call{}, ref: byte(time.Now().Unix())}
	signals := make(chan *dbus.Signal, 256)
	bus.Signal(signals)
	for _, m := range [][]dbus.MatchOption{
		{dbus.WithMatchSender(mm), dbus.WithMatchInterface(voice)},
		{dbus.WithMatchSender(mm), dbus.WithMatchInterface(messaging)},
		{dbus.WithMatchSender(mm), dbus.WithMatchInterface(callIface)},
		{dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"), dbus.WithMatchArg(0, mm)},
	} {
		if err := bus.AddMatchSignal(m...); err != nil {
			return nil, err
		}
	}
	go func() {
		p.scan()
		for {
			select {
			case <-ctx.Done():
				bus.Close()
				return
			case s, ok := <-signals:
				if !ok {
					log.Print("the system bus closed")
					return
				}
				p.signal(s)
			}
		}
	}()
	return p, nil
}

func (p *Phone) Events() <-chan phone.Event { return p.events }

func (p *Phone) signal(s *dbus.Signal) {
	path := func() dbus.ObjectPath {
		if len(s.Body) > 0 {
			if o, ok := s.Body[0].(dbus.ObjectPath); ok {
				return o
			}
		}
		return ""
	}
	switch s.Name {
	case messaging + ".Added":
		if received, ok := s.Body[len(s.Body)-1].(bool); ok && received {
			p.text(path())
		}
	case voice + ".CallAdded":
		p.call(path())
	case voice + ".CallDeleted":
		p.ended(path())
	case callIface + ".StateChanged":
		p.call(s.Path)
	case "org.freedesktop.DBus.NameOwnerChanged":
		if len(s.Body) == 3 {
			if owner, _ := s.Body[2].(string); owner != "" {
				log.Print("the phone's modem manager started")
				p.scan()
				return
			}
			log.Print("the phone's modem manager stopped")
			for path := range p.known() {
				p.ended(path)
			}
		}
	}
}

func (p *Phone) known() map[dbus.ObjectPath]phone.Call {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := map[dbus.ObjectPath]phone.Call{}
	for k, v := range p.calls {
		out[k] = v
	}
	return out
}

// scan reads the calls and texts that are there already.
func (p *Phone) scan() {
	var objects map[dbus.ObjectPath]map[string]map[string]dbus.Variant
	if err := p.do(mm, "/org/freedesktop/ModemManager1", "org.freedesktop.DBus.ObjectManager.GetManagedObjects").Store(&objects); err != nil {
		log.Printf("the phone's modem manager: %v", err)
		return
	}
	for modem, interfaces := range objects {
		if _, ok := interfaces[messaging]; ok {
			var texts []dbus.ObjectPath
			if p.do(mm, modem, messaging+".List").Store(&texts) == nil {
				for _, t := range texts {
					p.text(t)
				}
			}
		}
		if _, ok := interfaces[voice]; ok {
			var calls []dbus.ObjectPath
			if p.do(mm, modem, voice+".ListCalls").Store(&calls) == nil {
				for _, c := range calls {
					p.call(c)
				}
			}
		}
	}
}

func (p *Phone) do(name string, path dbus.ObjectPath, method string, args ...any) *dbus.Call {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	return p.bus.Object(name, path).CallWithContext(ctx, method, 0, args...)
}

func (p *Phone) read(path dbus.ObjectPath, iface string) (map[string]dbus.Variant, error) {
	var v map[string]dbus.Variant
	err := p.do(mm, path, properties+".GetAll", iface).Store(&v)
	return v, err
}

func (p *Phone) text(path dbus.ObjectPath) {
	v, err := p.read(path, smsIface)
	if err != nil {
		log.Printf("an incoming text could not be read: %v", err)
		return
	}
	state, _ := v["State"].Value().(uint32)
	number, _ := v["Number"].Value().(string)
	body, _ := v["Text"].Value().(string)
	stamp, _ := v["Timestamp"].Value().(string)
	if state != 3 || number == "" { // 3 is received
		return
	}
	p.events <- phone.Event{Text: &phone.Text{Number: number, Body: body, At: when(stamp)}}
}

// when reads "2026-12-23T17:14:00+08:00", and "+08", which ModemManager writes.
func when(stamp string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z07"} {
		if t, err := time.Parse(layout, stamp); err == nil {
			return t
		}
	}
	return time.Now()
}

// callState is what ModemManager's MMCallState means here.
func callState(n int32) phone.State {
	switch n {
	case 1, 2:
		return phone.Dialing
	case 3, 6:
		return phone.Ringing
	case 4, 5:
		return phone.Active
	case 7:
		return phone.Ended
	}
	return ""
}

func (p *Phone) call(path dbus.ObjectPath) {
	v, err := p.read(path, callIface)
	if err != nil {
		p.ended(path)
		return
	}
	n, _ := v["State"].Value().(int32)
	direction, _ := v["Direction"].Value().(int32)
	number, _ := v["Number"].Value().(string)
	c := phone.Call{ID: string(path), Number: number, Incoming: direction == 1, State: callState(n)}
	if c.State == phone.Ended {
		p.ended(path)
		return
	}
	if c.State == "" {
		return
	}
	p.mu.Lock()
	was, seen := p.calls[path]
	p.calls[path] = c
	p.mu.Unlock()
	if !seen || was != c {
		p.events <- phone.Event{Call: &c}
	}
}

func (p *Phone) ended(path dbus.ObjectPath) {
	p.mu.Lock()
	c, ok := p.calls[path]
	delete(p.calls, path)
	p.mu.Unlock()
	if ok {
		c.State = phone.Ended
		p.events <- phone.Event{Call: &c}
	}
}

func (p *Phone) Answer(id string) error {
	return p.do(mm, dbus.ObjectPath(id), callIface+".Accept").Err
}

func (p *Phone) HangUp(id string) error {
	return p.do(mm, dbus.ObjectPath(id), callIface+".Hangup").Err
}

// audio asks the desktop's callaudiod, which the modem manager follows. The
// desktop's bus lets in only its own user, not root, so that user asks.
func (p *Phone) audio(method string, on bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "busctl", fmt.Sprintf("--address=unix:path=/run/user/%d/bus", p.o.UID), "call",
		"org.mobian_project.CallAudio", "/org/mobian_project/CallAudio", "org.mobian_project.CallAudio", method, "b", strconv.FormatBool(on))
	if os.Getuid() == 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(p.o.UID), Gid: uint32(p.o.UID)}}
	}
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w %s", method, err, strings.TrimSpace(string(out)))
	}
	if strings.TrimSpace(string(out)) != "b true" {
		return errors.New("the phone didn’t switch it")
	}
	return nil
}

func (p *Phone) Speaker(on bool) error { return p.audio("EnableSpeaker", on) }
func (p *Phone) Mute(on bool) error    { return p.audio("MuteMic", on) }

// modem opens the port again if it failed.
func (p *Phone) modem() (*at.Port, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.port != nil {
		select {
		case <-p.port.Failed():
			_ = p.port.Close()
			p.port = nil
		default:
			return p.port, nil
		}
	}
	port, err := at.Open(p.o.Port)
	if err != nil {
		return nil, fmt.Errorf("the modem can't be opened: %w", err)
	}
	_, _ = port.Do("ATE0", 2*time.Second)
	p.port = port
	return port, nil
}

func (p *Phone) Send(number, text string) error {
	p.mu.Lock()
	p.ref++
	ref := p.ref
	p.mu.Unlock()
	pdus, err := sms.Encode(number, text, ref)
	if err != nil {
		return err
	}
	port, err := p.modem()
	if err != nil {
		return err
	}
	if _, err := port.Do("AT+CMGF=0", 5*time.Second); err != nil {
		return err
	}
	for i, pdu := range pdus {
		lines, err := port.DoPrompt(fmt.Sprintf("AT+CMGS=%d", pdu.Length), pdu.Hex, 60*time.Second)
		var refused *at.Error
		switch {
		case (errors.As(err, &refused) || errors.Is(err, at.ErrNotGiven)) && i > 0:
			return fmt.Errorf("only %d of its %d parts went out", i, len(pdus))
		case errors.As(err, &refused):
			return err
		case errors.Is(err, at.ErrNotGiven):
			log.Printf("sending: %v", err)
			return errors.New("the modem wasn’t ready")
		case err != nil:
			log.Printf("sending: %v", err)
			return phone.ErrUnknown
		}
		if _, ok := at.Find(lines, "+CMGS:"); !ok {
			return phone.ErrUnknown
		}
	}
	return nil
}

func (p *Phone) Cellular() phone.Cellular {
	c := phone.Cellular{Signal: -1}
	p.links(&c)
	c.Received, c.Sent = counter(p.o.Interface, "rx_bytes"), counter(p.o.Interface, "tx_bytes")
	port, err := p.modem()
	if err != nil {
		log.Print(err)
		return c
	}
	ask := func(command, prefix string) string {
		lines, err := port.Do(command, 4*time.Second)
		if err != nil {
			var refused *at.Error
			if !errors.As(err, &refused) {
				log.Printf("%s: %v", command, err)
			}
			return ""
		}
		v, _ := at.Find(lines, prefix)
		return v
	}
	registration := ask("AT+CEREG?", "+CEREG:")
	if registration == "" {
		return c
	}
	c.Known = true
	c.Registered, c.Roaming = registered(registration)
	if !c.Registered {
		c.Registered, c.Roaming = registered(ask("AT+CREG?", "+CREG:"))
	}
	c.SIM = ask("AT+CPIN?", "+CPIN:") == "READY"
	c.Signal = signal(ask("AT+CESQ", "+CESQ:"))
	c.Operator, c.Network = operator(ask("AT+COPS?", "+COPS:"))
	return c
}

func registered(v string) (home, roaming bool) {
	f := strings.Split(v, ",")
	if len(f) < 2 {
		return false, false
	}
	n := strings.TrimSpace(f[1])
	return n == "1" || n == "5", n == "5"
}

// signal reads +CESQ as the phone's own status bar does: 4G by its strength
// from -125 to -80 dBm, 2G by its level.
func signal(v string) int {
	f := strings.Split(v, ",")
	if len(f) != 6 {
		return -1
	}
	rsrp, err1 := strconv.Atoi(strings.TrimSpace(f[5]))
	level, err2 := strconv.Atoi(strings.TrimSpace(f[0]))
	switch {
	case err1 == nil && rsrp >= 0 && rsrp <= 97:
		return min(100, max(5, (rsrp-15)*100/45))
	case err2 == nil && level >= 0 && level <= 63:
		return max(5, level*100/63)
	}
	return -1
}

var operators = map[string]string{
	"46000": "China Mobile", "46002": "China Mobile", "46004": "China Mobile", "46007": "China Mobile", "46008": "China Mobile",
	"46001": "China Unicom", "46006": "China Unicom", "46009": "China Unicom",
	"46003": "China Telecom", "46005": "China Telecom", "46011": "China Telecom", "46012": "China Telecom", "46015": "China Broadnet",
}

func operator(v string) (name, network string) {
	f := strings.Split(v, ",")
	if len(f) < 3 {
		return "", ""
	}
	name = strings.Trim(f[2], `" `)
	if known := operators[name]; known != "" {
		name = known
	}
	if len(f) > 3 {
		switch strings.TrimSpace(f[3]) {
		case "0", "1", "3":
			network = "2G"
		case "2", "4", "5", "6":
			network = "3G"
		case "7", "9":
			network = "4G"
		case "10", "11", "12", "13":
			network = "5G"
		}
	}
	return name, network
}

func counter(iface, name string) uint64 {
	data, _ := os.ReadFile("/sys/class/net/" + iface + "/statistics/" + name)
	n, _ := strconv.ParseUint(strings.TrimSpace(string(data)), 10, 64)
	return n
}

func nmcli(wait time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	out, err := exec.CommandContext(ctx, "nmcli", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func (p *Phone) links(c *phone.Cellular) {
	out, err := nmcli(5*time.Second, "-t", "-f", "TYPE,STATE", "device")
	if err != nil {
		log.Printf("the network connections: %v", err)
		return
	}
	for _, line := range strings.Split(out, "\n") {
		c.Data = c.Data || line == "gsm:connected"
		c.WiFi = c.WiFi || line == "wifi:connected"
	}
}

func (p *Phone) SetData(on bool) error {
	out, err := nmcli(5*time.Second, "-t", "-f", "UUID,TYPE", "connection", "show")
	if err != nil {
		return err
	}
	for _, line := range strings.Split(out, "\n") {
		if uuid, ok := strings.CutSuffix(line, ":gsm"); ok {
			way := "down"
			if on {
				way = "up"
			}
			if _, err := nmcli(40*time.Second, "connection", way, "uuid", uuid); err != nil {
				log.Printf("mobile data: %v", err)
				return errors.New("Mobile data didn’t switch")
			}
			return nil
		}
	}
	return errors.New("There is no mobile data connection on this phone")
}
