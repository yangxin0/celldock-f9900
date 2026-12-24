# Working on this repo

- Read `DESIGN.md` before any change you can see. It has the screen's size;
  don't ask for it. Draw on the canvas first, then match it at 720 × 540, dark
  and light.
- Keep it to SMS, calls answered by GPT, and cellular. No advanced mode. Add no
  features on your own.
- Never stop, replace or change the phone's own modem manager.
- Never send `AT+CFUN=0` or `AT+CFUN=1,1`; they can crash the modem. New modem
  commands go in `internal/at/allow.go`, with a reason.
- Never send a text again by itself once it may have gone out.
- Copy no code from the original CellDock; its licence doesn't allow it.
- No keys, phone numbers or other personal details in code, tests or logs.
- Before you say it works: `make test`, and look at the page with `make demo`.
- Commit and push only when asked. No AI markers in commits.
