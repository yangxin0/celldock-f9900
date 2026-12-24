# CellDock for f9900

SMS, phone calls that GPT answers, and mobile data, on the f9900 phone's own
2.86 inch screen.

- **Messages**: read, write, try again. A text waits until there is a network
  and is never sent twice by itself.
- **Calls**: a call rings first (10 seconds, can be changed), then GPT answers,
  says it is an AI and that the call is recorded, and takes a message. You can
  answer, let GPT answer at once, listen in, or take over. Every GPT call keeps
  a transcript, a summary and a recording until you delete it.
- **Cellular**: network, signal, mobile data on or off, data used.

It runs beside the phone's own modem manager and never stops or changes it.
Only a short list of modem commands can be sent (`internal/at/allow.go`);
`AT+CFUN` is not among them.

## Parts

| | |
| --- | --- |
| `cmd/celldock-f9900` | the program: a service on the phone that serves the page to it |
| `internal/app` | what happens with texts and calls, and the page's API |
| `internal/f9900` | the phone: modem port, D-Bus, NetworkManager |
| `internal/gpt` | OpenAI: the voice on a call, and the summary |
| `internal/callaudio` | sound in and out of a call, and recordings |
| `internal/probe` | the test call that finds that sound |
| `web` | the page; `shell` is the full-screen window, the service and the installer |

## Use

```sh
make test
make demo      # the page on a computer with a made-up phone
make deploy    # build, copy and install on the phone (PHONE=f9900)
```

On the phone, as root:

```sh
celldock-f9900 key     # reads an OpenAI key from standard input
celldock-f9900 check   # hears GPT's greeting, to see that it works
celldock-f9900 probe   # one test call; finds how to hear and speak on calls
sh install.sh remove   # removes the app, keeps its data
```

GPT answers no calls until `/var/lib/celldock-f9900/audio.json` says how a
call's sound is reached and has `"ready": true`; it would otherwise pick up
and be heard by no one.

Everything is kept in `/var/lib/celldock-f9900`, readable by root only. A GPT
call's sound and words go to OpenAI while it lasts, and its transcript for the
summary; OpenAI is asked not to store them. Calls you answer yourself are not
recorded.

## Licence

MIT, see `LICENSE`. The Inter font in `web` has its own, in
`web/inter.LICENSE.txt`.
