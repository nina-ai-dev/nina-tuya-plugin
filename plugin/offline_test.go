package plugin

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/internal/native"
)

// lightState: the last state of the light it gave her world in these lines ("" when none).
func lightState(raw string) string {
	const at = `"entity_id":"light.tuya_bfae7cdac7f189f072g2jp","state":"`
	s := ""
	for rest := raw; ; {
		i := strings.Index(rest, at)
		if i < 0 {
			return s
		}
		rest = rest[i+len(at):]
		s, _, _ = strings.Cut(rest, `"`)
	}
}

// A light switched off at the wall (Pascal, 2026-12-12): Tuya's cloud lists it offline, its details still say online
// and on, its commands are refused with 2001. Her world is told it unavailable, from the list alone and at once on a
// 2001; plugged in again, it is told its state again.
func TestALightSwitchedOffAtTheWallIsUnavailable(t *testing.T) {
	var scanned, unplugged atomic.Bool
	scanned.Store(true)
	srv := smartLife(&scanned, &unplugged)
	defer srv.Close()
	h := &native.Host{Clock: time.Now(), Rooms: `[{"slot":"r1","name":"bedroom","words":["bedroom"]}]`}
	p := &Plugin{H: h, LoginURL: srv.URL, Poll: 2 * time.Second}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if c, a := call(p, "/ui/login", map[string]string{"user_code": "UC1"}); c != 200 {
		t.Fatalf("login: %d %s", c, a)
	}
	step := func(d time.Duration) string {
		h.Clock = h.Clock.Add(d)
		p.Tick(h.Clock)
		_, _, raw := told(h)
		return raw
	}
	step(3 * time.Second)
	if p.cli == nil {
		t.Fatal("not signed in")
	}
	if c, a := call(p, "/ui/room", map[string]string{"id": "bfae7cdac7f189f072g2jp", "room": "bedroom"}); c != 200 {
		t.Fatalf("a room: %d %s", c, a)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"turn_on","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Fatalf("on: %s", got)
	}
	if s := lightState(step(6 * time.Minute)); s != "on" && s != "" {
		t.Fatalf("plugged in: %q", s)
	}
	_, _, _ = told(h)

	// 1. unplugged, then her rule's off: refused (2001), and her world told it unavailable at once
	unplugged.Store(true)
	got, _ := p.Tool("nina_home_do", []byte(`{"act":"turn_off","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`))
	_, _, raw := told(h)
	if got != `{"ok":false}` || lightState(raw) != "unavailable" {
		t.Errorf("off at 2001: %s, her world %q:\n%s", got, lightState(raw), raw)
	}
	if _, err := p.Tool("tuya_control", []byte(`{"device":"Light","action":"on"}`)); err == nil || !strings.Contains(err.Error(), "offline") {
		t.Errorf("her task's tool, unplugged: %v", err)
	}
	// its details still say online and on: unavailable all the same, round after round
	for i := 0; i < 3; i++ {
		if s := lightState(step(6 * time.Minute)); s != "" && s != "unavailable" {
			t.Errorf("round %d, its stale details taken: %q", i, s)
		}
	}
	if l, ok := p.thing("bfae7cdac7f189f072g2jp"); !ok || l.Online {
		t.Error("its details' online taken over the list's offline")
	}

	// 2. plugged in again: told its state again within a round or two
	unplugged.Store(false)
	back := ""
	for i := 0; i < 2 && back == ""; i++ {
		if s := lightState(step(6 * time.Minute)); s != "" && s != "unavailable" {
			back = s
		}
	}
	if back != "on" {
		t.Errorf("plugged in again: %q", back)
	}
	if got, _ := p.Tool("nina_home_do", []byte(`{"act":"turn_off","entity":"light.tuya_bfae7cdac7f189f072g2jp"}`)); got != `{"ok":true}` {
		t.Errorf("off, plugged in: %s", got)
	}

	// 3. unplugged with no command: its list alone (read again half an hour on) makes it unavailable
	_, _, _ = told(h)
	unplugged.Store(true)
	gone := false
	for i := 0; i < 7 && !gone; i++ {
		gone = lightState(step(6*time.Minute)) == "unavailable"
	}
	if !gone {
		t.Error("unplugged, listed offline: still told available")
	}

}
