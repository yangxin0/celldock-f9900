// Command celldock-f9900 is SMS, calls answered by GPT, and mobile data on
// the f9900 phone. It serves its page to the phone itself only.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"strconv"
	"syscall"
	"time"

	"celldock-f9900/internal/app"
	"celldock-f9900/internal/callaudio"
	"celldock-f9900/internal/demo"
	"celldock-f9900/internal/f9900"
	"celldock-f9900/internal/gpt"
	"celldock-f9900/internal/phone"
	"celldock-f9900/internal/probe"
	"celldock-f9900/internal/store"
	"celldock-f9900/web"
)

func main() {
	log.SetFlags(0)
	dir := flag.String("dir", "/var/lib/celldock-f9900", "where texts, calls, recordings and settings are kept")
	run := flag.String("run", "/run/celldock-f9900", "where the page's token is put for the window")
	addr := flag.String("addr", "127.0.0.1:7883", "where the page is served, on this phone only")
	port := flag.String("port", "/dev/stty_lte7", "the modem's spare AT port")
	iface := flag.String("interface", "seth_lte0", "the cellular network interface")
	owner := flag.String("user", "f9900", "whose desktop the window is on")
	made := flag.Bool("demo", false, "made-up phone, for a computer")
	flag.Usage = func() {
		fmt.Fprintf(flag.CommandLine.Output(), "celldock-f9900 [flags]          run the app\ncelldock-f9900 [flags] key      read an OpenAI key from standard input and keep it\ncelldock-f9900 [flags] check    hear GPT's greeting, to see that the key works (costs a little)\ncelldock-f9900 [flags] probe    find the sound of calls with a test call\n\n")
		flag.PrintDefaults()
	}
	flag.Parse()
	var err error
	switch flag.Arg(0) {
	case "":
		err = serve(*dir, *run, *addr, *port, *iface, *owner, *made)
	case "key":
		err = key(*dir)
	case "check":
		err = check(*dir)
	case "probe":
		err = tryCall(*dir, *port, *iface, *owner)
	default:
		flag.Usage()
		os.Exit(2)
	}
	if err != nil {
		log.Fatal(err)
	}
}

func key(dir string) error {
	in := bufio.NewScanner(os.Stdin)
	in.Scan()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := app.KeyFile(filepath.Join(dir, "openai.key")).Set(in.Text()); err != nil {
		return err
	}
	fmt.Println("The key is kept.")
	return nil
}

func check(dir string) error {
	k := app.KeyFile(filepath.Join(dir, "openai.key")).Read()
	if k == "" {
		return errors.New("there is no key")
	}
	c := &gpt.Client{Key: k}
	if err := c.CheckNow(); err != nil {
		return err
	}
	fmt.Println("OpenAI takes the key.")
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	began := time.Now()
	s, err := c.Talk(ctx, gpt.Instructions(store.Defaults().Greeting, store.Defaults().Instructions))
	if err != nil {
		return err
	}
	defer s.Close()
	fmt.Printf("GPT is there after %.1f s.\n", time.Since(began).Seconds())
	if err := s.Greet(); err != nil {
		return err
	}
	began = time.Now()
	var said string
	var sound int
	hush := time.NewTicker(20 * time.Millisecond)
	defer hush.Stop()
	for {
		select {
		case <-hush.C: // a silent caller
			if err := s.Hear(callaudio.EncodeMuLaw(make([]int16, callaudio.Block))); err != nil {
				return err
			}
		case e := <-s.Events():
			if e.Err != nil || e.Closed {
				return fmt.Errorf("GPT stopped: %v", e.Err)
			}
			if sound == 0 && len(e.Audio) > 0 {
				fmt.Printf("It speaks after %.1f s.\n", time.Since(began).Seconds())
			}
			sound += len(e.Audio)
			said += e.Said
			if time.Since(began) > 8*time.Second {
				fmt.Printf("It said, in %.1f s of sound: %s\n", float64(sound)/callaudio.Rate, said)
				return nil
			}
		case <-ctx.Done():
			return fmt.Errorf("GPT said nothing more after: %q", said)
		}
	}
}

func tryCall(dir, port, iface, owner string) error {
	u, err := user.Lookup(owner)
	if err != nil {
		return err
	}
	uid, _ := strconv.Atoi(u.Uid)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	p, err := f9900.Open(ctx, f9900.Options{Port: port, Interface: iface, UID: uid})
	if err != nil {
		return err
	}
	return probe.Run(ctx, p, filepath.Join(dir, "probe"))
}

func serve(dir, run, addr, port, iface, owner string, made bool) error {
	host, _, err := net.SplitHostPort(addr)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return errors.New("-addr must be on this phone, such as 127.0.0.1:7883")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	s, err := store.Open(dir)
	if err != nil {
		return err
	}
	keep := app.KeyFile(filepath.Join(dir, "openai.key"))
	o := app.Options{Store: s, SetKey: keep.Set, Sound: callaudio.ALSA{Path: filepath.Join(dir, "audio.json")}, Voice: func() app.Voice {
		if k := keep.Read(); k != "" {
			return &gpt.Client{Key: k}
		}
		return nil
	}}
	uid, gid := os.Getuid(), os.Getgid()
	var play *demo.Phone
	if made {
		play = demo.New()
		voice := &demo.Voice{Every: 2500 * time.Millisecond, Script: []string{"Hello, I'm an AI assistant. This call is recorded. Any message?", "Can we move Friday to 3 pm?", "Friday at 3 pm. I'll pass that on.", "Great, thank you."}}
		o.Phone, o.Sound, o.Voice = play, demo.Sound{}, func() app.Voice { return voice }
		seed(s)
	} else {
		u, err := user.Lookup(owner)
		if err != nil {
			return err
		}
		uid, _ = strconv.Atoi(u.Uid)
		gid, _ = strconv.Atoi(u.Gid)
		if o.Phone, err = f9900.Open(ctx, f9900.Options{Port: port, Interface: iface, UID: uid}); err != nil {
			return err
		}
	}
	token, err := newToken(run, uid, gid)
	if err != nil {
		return err
	}
	a := app.New(o)
	go a.Run(ctx)
	handler := a.Handler(web.Files, token, addr)
	if play != nil {
		mux := http.NewServeMux()
		mux.Handle("/", handler)
		mux.HandleFunc("/demo/ring", func(w http.ResponseWriter, r *http.Request) { play.Ring(r.FormValue("n")) })
		mux.HandleFunc("/demo/text", func(w http.ResponseWriter, r *http.Request) {
			play.Text(r.FormValue("n"), r.FormValue("t"), time.Now())
		})
		handler = mux
		log.Printf("http://%s/?token=%s", addr, token)
	}
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	go func() { <-ctx.Done(); server.Close() }()
	log.Printf("serving the page on %s", addr)
	if err := server.Serve(l); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// newToken makes a token for this run and gives it to the window's user.
func newToken(dir string, uid, gid int) (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := hex.EncodeToString(b)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, "token")
	if err := store.WriteFile(path, []byte(token)); err != nil {
		return "", err
	}
	if uid != os.Getuid() {
		return token, os.Chown(path, uid, gid)
	}
	return token, nil
}

func seed(s *store.Store) {
	if len(s.Messages()) > 0 {
		return
	}
	now := time.Now()
	for k, v := range map[string]string{"5550164": "Lin Wei", "5550119": "Chen Yu", "5550156": "Zhao Min"} {
		_ = s.SetName(k, v)
	}
	for i, m := range []store.Message{
		{Number: "5550156", Body: "See you tomorrow.", At: now.AddDate(0, 0, -3), Read: true},
		{Number: "5550142", Body: "Your table is booked for Friday.", At: now.AddDate(0, 0, -2), Read: true},
		{Number: "5550142", Body: "Can we come at 7 instead?", At: now.AddDate(0, 0, -2).Add(time.Minute), Mine: true, State: "failed", Why: "Not sent: the network refused it."},
		{Number: "5550119", Body: "The parcel is at the front desk.", At: now.AddDate(0, 0, -1), Read: true},
		{Number: "10000", Body: "您的本月流量已使用 1.2 GB。", At: now.Add(-20 * time.Minute)},
		{Number: "5550164", Body: "Did the documents arrive?", At: now.Add(-8 * time.Minute), Read: true},
		{Number: "5550164", Body: "Yes, this morning. Thank you!", At: now.Add(-6 * time.Minute), Mine: true, State: "sent"},
		{Number: "5550164", Body: "Great. Are you free for lunch at 12? I found a new place.", At: now.Add(-2 * time.Minute)},
	} {
		m.ID = fmt.Sprint("seed", i)
		_, _ = s.AddMessage(m)
	}
	_ = s.PutCall(store.Call{ID: "s1", Number: "5550177", At: now.AddDate(0, 0, -1), Incoming: true, How: "missed", Seen: true})
	_ = s.PutCall(store.Call{ID: "s2", Number: "5550164", At: now.Add(-6 * time.Hour), Incoming: true, How: "you", Seconds: 240, Seen: true})
	_ = s.PutCall(store.Call{ID: "s3", Number: "5550142", At: now.Add(-2 * time.Minute), Incoming: true, How: "gpt", Seconds: 40, Title: "Can seat you at 7 on Friday", Summary: "The restaurant can seat you at 7 pm on Friday.",
		Turns: []store.Turn{{Who: "gpt", Text: "Hello, I'm an AI assistant. This call is recorded. Any message?"}, {Who: "them", Text: "We can seat you at 7 on Friday.", At: 9}}})
}

var _ phone.Phone = (*f9900.Phone)(nil)
