package f9900

import (
	"testing"
	"time"
)

func TestReadingTheModem(t *testing.T) {
	for v, want := range map[string][2]bool{"2,1": {true, false}, "0,5": {true, true}, "2,2": {}, "2,3": {}, "": {}} {
		if home, roaming := registered(v); home != want[0] || roaming != want[1] {
			t.Errorf("%q: %v %v", v, home, roaming)
		}
	}
	for v, want := range map[string]int{"99,99,255,255,20,45": 66, "99,99,255,255,20,3": 5, "99,99,255,255,20,90": 100, "63,99,255,255,255,255": 100, "99,99,255,255,255,255": -1, "": -1} {
		if got := signal(v); got != want {
			t.Errorf("%q: %d", v, got)
		}
	}
	if name, network := operator(`0,2,"46011",7`); name != "China Telecom" || network != "4G" {
		t.Error(name, network)
	}
	if name, network := operator("0"); name != "" || network != "" {
		t.Error(name, network)
	}
}

func TestTimes(t *testing.T) {
	want := time.Date(2026, 12, 23, 9, 14, 0, 0, time.UTC)
	for _, s := range []string{"2026-12-23T17:14:00+08:00", "2026-12-23T17:14:00+08", "2026-12-23T09:14:00Z"} {
		if got := when(s); !got.Equal(want) {
			t.Errorf("%s is %s", s, got)
		}
	}
}
