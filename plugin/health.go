package plugin

import (
	"strings"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

// Its own self-check (nina-live wasmplug/ABI.md tell("plugin_health"), docs/design/plugin-health.md; the user,
// 2026-12-11: "if Tuya is not logged in … this should be relayed: the person, the director, everybody knows the
// state of the plugin"). Its link is what its calls to Tuya's cloud say:
//
//   - well: Tuya answered a request of the signed-in account;
//   - unset: there is no sign-in: never one, or the person signed out on its card. Nothing failed: no news to the
//     person, its devices away, her world's line "not set up yet" (nina-controller, 2026-12-12: "a plugin never set
//     up is not 'no longer signed in'"; nina-live core/pluginhealth.go);
//   - unsigned: Tuya refuses the sign-in there is (its token, its signature, its renewal: tuya.Unsigned). The person
//     signs in again on her Settings; nothing here cures it;
//   - unreachable: Tuya's cloud gave no answer twice in a row (tuya.Unreachable: the network, or its servers failing).
//     Once is not said: the reading is asked again in twenty seconds, so a dropped connection is not news to the
//     person and does not take the devices away for five minutes.
//
// Nina is told when it changes, and once after its start when it is known (the first reading, or no sign-in). Her
// world then puts its devices down and says why, her rules get plugin(tuya, K), the person is told once each way
// (of unset, nothing).
type health struct{ link, why, fix string }

const (
	fixSetUp   = "sign in on her Settings, Tuya (the Smart Life user code and its QR code)"
	fixSignIn  = "sign in again on her Settings, Tuya"
	fixNetwork = "check her internet connection; she asks Tuya again by herself"
	again      = 20 * time.Second // a reading that got no answer is asked again this soon
)

// outcome: what one call to Tuya's cloud (a round of readings, a command, the list of devices) says of its link. A
// refusal of that request alone (a device not in the account, a wrong value) says nothing of it.
func (p *Plugin) outcome(err error) {
	switch e := err.(type) {
	case nil:
		p.misses, p.link = 0, health{link: "well"}
	case *tuya.Unsigned:
		p.misses, p.link = 0, health{"unsigned", e.Why, fixSignIn}
	case *tuya.Unreachable:
		if p.misses++; p.misses >= 2 {
			p.link = health{"unreachable", e.Why, fixNetwork}
		} else if soon := p.H.Now().Add(again); p.nextRead.IsZero() || soon.Before(p.nextRead) {
			p.nextRead = soon
		}
	}
	p.tellHealth()
}

// signedOut: no sign-in (never one, or the person signed out on its card): not set up.
func (p *Plugin) signedOut(why string) {
	p.misses, p.link = 0, health{"unset", why, fixSetUp}
	p.tellHealth()
}

// tellHealth tells Nina its link when it is not what she was last told. A call before she runs (her home's plugin is
// started before her) is refused with "tell again": asked at the next tick. Any other refusal (a Nina from before
// plugin_health) is logged once and asked again a minute on; of unset, not asked again at all (unsetRefused).
func (p *Plugin) tellHealth() {
	if p.link.link == "" || p.link == p.toldLink || p.link.link == "unset" && p.unsetRefused {
		return
	}
	now := p.H.Now()
	if now.Before(p.tellAfter) {
		return
	}
	b := tuya.Quote([]byte(`{"link":`), p.link.link)
	b = tuya.Quote(append(b, `,"why":`...), p.link.why)
	b = tuya.Quote(append(b, `,"fix":`...), p.link.fix)
	if err := p.H.Tell("plugin_health", append(b, '}')); err != nil {
		if strings.Contains(err.Error(), "tell again") {
			return
		}
		if p.link.link == "unset" {
			// a Nina from before the value (she answers: link "unset": well, unsigned, unreachable or refused), or
			// from before plugin_health: she is told nothing of it, as before this plugin told its state, and never
			// "unsigned" in its place (nothing was refused, nothing ended: she would tell the person it is "no
			// longer signed in"). She is the same Nina until this module starts again with her: not asked again.
			p.unsetRefused = true
			p.H.Log("not set up, and she does not take that word yet (an older Nina): not told (" + err.Error() + ")")
			return
		}
		if p.tellAfter.IsZero() {
			p.H.Log("its state not told (" + p.link.link + "): " + err.Error())
		}
		p.tellAfter = now.Add(time.Minute)
		return
	}
	p.toldLink, p.tellAfter = p.link, time.Time{}
}
