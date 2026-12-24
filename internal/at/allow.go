// Package at talks to the modem over one of its spare AT ports.
package at

import (
	"fmt"
	"regexp"
)

// The phone's own modem manager shares this modem, and some commands crash
// it (AT+CFUN=0 with LTE up needs a restart of the phone). So nothing is
// sent unless it matches one of these, whole. A line of several commands
// ("AT+CSQ;+CFUN=0") matches none of them.
var allowed = []*regexp.Regexp{
	regexp.MustCompile(`^AT$`),
	regexp.MustCompile(`^ATE0$`),
	regexp.MustCompile(`^AT\+CMEE=1$`),
	regexp.MustCompile(`^AT\+(CSQ|CESQ|CLCC)$`),
	regexp.MustCompile(`^AT\+(COPS|CEREG|CREG|CPIN|CSCA)\?$`),
	regexp.MustCompile(`^AT\+CMGF=0$`),
	regexp.MustCompile(`^AT\+CMGS=[1-9][0-9]{0,2}$`),
}

// Check refuses every command that isn't on the list.
func Check(command string) error {
	for _, re := range allowed {
		if re.MatchString(command) {
			return nil
		}
	}
	return fmt.Errorf("%q is not a command this app may send", command)
}
