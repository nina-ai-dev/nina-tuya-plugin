package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/internal/native"
	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

// cloud is Tuya's sharing API for an account already signed in (access token a1, refresh token r1: made-up words, no
// real token is in this repository), with one light. A test turns it: revoked (the sign-in is over: every request and
// its renewal refused), lapsed (the access token ended early; its renewal works and gives a2 and r2), down (no answer:
// the connection closed).
type cloud struct {
	mu                    sync.Mutex
	access, refresh       string
	revoked, lapsed, down bool
	renewals, readings    int
	srv                   *httptest.Server
}

func (c *cloud) set(f func(c *cloud)) { c.mu.Lock(); f(c); c.mu.Unlock() }

func newCloud() *cloud {
	c := &cloud{access: "a1", refresh: "r1"}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.down {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
				}
			}
			return
		}
		refuse := func(code int, msg string) {
			fmt.Fprintf(w, `{"success":false,"t":%d,"code":%d,"msg":%q}`, time.Now().UnixMilli(), code, msg)
		}
		if c.revoked {
			refuse(1010, "token invalid")
			return
		}
		secret, hk := tuya.RequestSecret(nh, r.Header.Get("X-requestId"), c.refresh)
		h := map[string]string{}
		for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
			h[k] = r.Header.Get(k)
		}
		body := ""
		if r.Method == "POST" {
			var b struct{ Encdata string }
			json.NewDecoder(r.Body).Decode(&b)
			body = b.Encdata
		}
		if r.Header.Get("X-sign") != tuya.SignRequest(nh, hk, ordered(h), r.URL.Query().Get("encdata"), body) {
			refuse(1004, "sign invalid")
			return
		}
		answer := func(v string) {
			enc, _ := tuya.Encrypt(nh, []byte(v), secret)
			fmt.Fprintf(w, `{"success":true,"t":%d,"result":%q}`, time.Now().UnixMilli(), enc)
		}
		if r.URL.Path == "/v1.0/m/token/"+c.refresh { // its renewal: signed with the refresh token, whatever the access token
			c.renewals++
			c.access, c.refresh, c.lapsed = "a2", "r2", false
			answer(`{"accessToken":"a2","refreshToken":"r2","expireTime":7200,"uid":"u1"}`)
			return
		}
		if c.lapsed || h["X-token"] != c.access {
			refuse(1010, "token is expired")
			return
		}
		switch {
		case r.URL.Path == "/v1.0/m/life/users/homes":
			answer(`[{"ownerId":"h1","name":"Home"}]`)
		case r.URL.Path == "/v1.0/m/life/ha/home/devices":
			answer(`[{"id":"bfae7cdac7f189f072g2jp","name":"Light","category":"dj","online":true}]`)
		case r.URL.Path == "/v1.0/m/life/ha/devices/detail":
			c.readings++
			answer(`[{"id":"bfae7cdac7f189f072g2jp","name":"Light","category":"dj","online":true,"status":[{"code":"switch_led","value":true}]}]`)
		case strings.HasSuffix(r.URL.Path, "/specifications"):
			answer(`{"functions":[{"code":"switch_led","type":"Boolean","values":"{}"}],"status":[]}`)
		default:
			refuse(1106, "permission deny")
		}
	}))
	return c
}

// rig: a plugin whose settings hold a sign-in to the cloud (its access token good for expires more), on a clock the
// test moves.
type rig struct {
	t *testing.T
	h *native.Host
	p *Plugin
	c *cloud
}

func signedIn(t *testing.T, c *cloud, expires time.Duration) *rig {
	h := &native.Host{Clock: time.Now()}
	tok := tuya.Token{UserCode: "UC1", Endpoint: c.srv.URL, TerminalID: "t1", UID: "u1", AccessToken: "a1", RefreshToken: "r1",
		ExpireMS: h.Clock.Add(expires).UnixMilli(), Username: "ana@example.com"}
	h.Config = append(tok.AppendJSON([]byte(`{"sensors":[],"account":`)), '}')
	p := &Plugin{H: h}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	return &rig{t, h, p, c}
}

// after: her clock d later, and a tick.
func (r *rig) after(d time.Duration) {
	r.h.Clock = r.h.Clock.Add(d)
	r.p.Tick(r.h.Clock)
}

type said struct{ Link, Why, Fix string }

// healthTold: every plugin_health it told her since last asked, and all it told her (for what must never be in it).
func healthTold(h *native.Host) (hs []said, raw string) {
	for _, t := range h.TakeTold() {
		raw += t + "\n"
		if arg, ok := strings.CutPrefix(t, "plugin_health "); ok {
			var s said
			json.Unmarshal([]byte(arg), &s)
			hs = append(hs, s)
		}
	}
	return
}

func (r *rig) want(what string, links ...string) []said {
	r.t.Helper()
	hs, raw := healthTold(r.h)
	var got []string
	for _, s := range hs {
		got = append(got, s.Link)
	}
	if strings.Join(got, ",") != strings.Join(links, ",") {
		r.t.Fatalf("%s: told %v, want %v\n%s", what, got, links, raw)
	}
	for _, secret := range []string{`a1`, `r1`, `a2`, `r2`, "access_token", "refresh_token", "://"} {
		for _, s := range hs {
			if strings.Contains(s.Why+s.Fix, secret) {
				r.t.Errorf("%s: its words carry %q: %+v", what, secret, s)
			}
		}
	}
	return hs
}

// A sign-in Tuya refuses is told as unsigned, with Tuya's words and what the person does about it, once; when Tuya
// takes it again, well, once. Its card's state says it meanwhile. CONTROLS: well is told once after its start and not
// at every reading; an access token that ended early but renews is no news (its renewal kept, the reading made); the
// same refusal at the next reading is not told again; a refusal of one request (a command Tuya does not permit) changes
// nothing.
func TestARefusedSignInIsToldUnsignedAndBackWell(t *testing.T) {
	c := newCloud()
	defer c.srv.Close()
	r := signedIn(t, c, 2*time.Hour)
	r.want("CONTROL: before its first reading its link is not known")
	r.after(6 * time.Second)
	r.want("its first reading", "well")
	r.after(6 * time.Minute)
	r.want("CONTROL: well again at the next reading")

	c.set(func(c *cloud) { c.lapsed = true }) // the access token ended before its time
	r.after(6 * time.Minute)
	r.want("CONTROL: an access token that renews")
	if c.renewals != 1 || !strings.Contains(string(r.h.Config), `"refresh_token":"r2"`) || c.readings != 3 {
		t.Fatalf("its renewal: %d renewals, %d readings, settings %s", c.renewals, c.readings, r.h.Config)
	}
	if _, err := r.p.control("Light", "on", ""); err == nil || !strings.Contains(err.Error(), "permission deny") {
		t.Fatalf("CONTROL: the fake takes no command (Tuya's permission deny): %v", err)
	}
	r.want("CONTROL: a refusal of one request")

	c.set(func(c *cloud) { c.revoked = true }) // the sign-in ended (signed in elsewhere, the account's password changed)
	r.after(6 * time.Minute)
	hs := r.want("a refused sign-in", "unsigned")
	if hs[0].Why != "Tuya refused its sign-in: token invalid (code 1010)" || hs[0].Fix != "sign in again on her Settings, Tuya" {
		t.Errorf("its words: %+v", hs[0])
	}
	var st map[string]any
	json.Unmarshal(r.p.State(), &st)
	if st["link"] != "unsigned" || st["link_fix"] != "sign in again on her Settings, Tuya" {
		t.Errorf("its card: link %v, fix %v", st["link"], st["link_fix"])
	}
	r.after(6 * time.Minute)
	r.want("CONTROL: the same refusal at the next reading")

	c.set(func(c *cloud) { c.revoked = false })
	r.after(6 * time.Minute)
	r.want("Tuya takes its sign-in again", "well")
	json.Unmarshal(r.p.State(), &st)
	if strings.Contains(string(r.p.State()), `"link"`) {
		t.Errorf("CONTROL: its card still says a link: %s", r.p.State())
	}
}

// A renewal Tuya refuses (the access token is past its time and the refresh token is no longer taken) is unsigned.
// CONTROL: the same sign-in past its time with a renewal Tuya takes is well.
func TestAFailedRenewalIsToldUnsigned(t *testing.T) {
	c := newCloud()
	defer c.srv.Close()
	r := signedIn(t, c, -time.Minute)
	r.after(6 * time.Second)
	r.want("CONTROL: a renewal Tuya takes", "well")
	if c.renewals != 1 {
		t.Fatalf("renewals: %d", c.renewals)
	}

	d := newCloud()
	defer d.srv.Close()
	d.set(func(c *cloud) { c.refresh = "another" }) // its refresh token is not this account's any more
	q := signedIn(t, d, -time.Minute)
	q.after(6 * time.Second)
	hs := q.want("a renewal Tuya refuses", "unsigned")
	if !strings.Contains(hs[0].Why, "sign invalid") || hs[0].Fix != fixSignIn {
		t.Errorf("its words: %+v", hs[0])
	}
	if d.renewals != 0 {
		t.Errorf("CONTROL: the fake renewed a token it should refuse: %d", d.renewals)
	}
}

// Tuya's cloud giving no answer twice in a row is told as unreachable (the reading asked again twenty seconds after
// the first), and well when it answers again. Its words never carry the request's URL (a renewal's has the refresh
// token). CONTROLS: one reading without an answer, answered at the next, tells nothing; a server error (503) counts
// as no answer, not as a sign-in refused.
func TestACloudOutOfReachIsToldUnreachableAndBackWell(t *testing.T) {
	c := newCloud()
	defer c.srv.Close()
	r := signedIn(t, c, 2*time.Hour)
	r.after(6 * time.Second)
	r.want("its first reading", "well")

	c.set(func(c *cloud) { c.down = true })
	r.after(6 * time.Minute)
	r.want("CONTROL: one reading without an answer")
	c.set(func(c *cloud) { c.down = false })
	r.after(again + time.Second)
	r.want("CONTROL: answered at the reading asked again")
	if c.readings != 2 {
		t.Fatalf("the reading was not asked again %v on: %d readings", again, c.readings)
	}

	c.set(func(c *cloud) { c.down = true })
	r.after(6 * time.Minute)
	r.want("CONTROL: the first of two")
	r.after(again + time.Second)
	hs := r.want("no answer twice in a row", "unreachable")
	if !strings.HasPrefix(hs[0].Why, "Tuya's cloud could not be reached (") || hs[0].Fix != fixNetwork {
		t.Errorf("its words: %+v", hs[0])
	}
	r.after(6 * time.Minute)
	if hs, _ := healthTold(r.h); len(hs) > 1 || len(hs) == 1 && hs[0].Link != "unreachable" {
		t.Errorf("CONTROL: still out of reach: told %+v", hs) // its words may differ (another cause): never another link
	}
	c.set(func(c *cloud) { c.down = false })
	r.after(6 * time.Minute)
	r.want("Tuya answers again", "well")

	// a past sign-in, so that the request without an answer is its renewal: the URL with the refresh token
	c2 := newCloud()
	defer c2.srv.Close()
	c2.set(func(c *cloud) { c.down = true })
	q := signedIn(t, c2, -time.Minute)
	q.after(6 * time.Second)
	q.after(again + time.Second)
	hs = q.want("a renewal without an answer", "unreachable")
	if !strings.HasPrefix(hs[0].Why, "its sign-in could not be renewed: Tuya's cloud could not be reached (") {
		t.Errorf("its words: %+v", hs[0])
	}
	for _, l := range q.h.Logged {
		if strings.Contains(l, "r1") || strings.Contains(l, "://") {
			t.Errorf("her log carries the renewal's URL: %s", l)
		}
	}

	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "busy", 503) }))
	defer bad.Close()
	c3 := &cloud{srv: bad}
	s := signedIn(t, c3, 2*time.Hour)
	s.after(6 * time.Second)
	s.after(again + time.Second)
	s.want("CONTROL: a server error is no answer", "unreachable")
}

// starting is a Nina that does not take its word yet (her home's plugin is started before her): refused, "tell again".
// With other set she is a Nina from before plugin_health; with older, one from before the link value unset (her
// main's words at 44a9279), who takes the other values.
type starting struct {
	*native.Host
	refuse int
	other  bool
	older  bool
	asked  []string // the link of every plugin_health she was asked to take
}

func (s *starting) Tell(action string, arg []byte) error {
	if action == "plugin_health" {
		var a said
		json.Unmarshal(arg, &a)
		s.asked = append(s.asked, a.Link)
		if s.older && a.Link == "unset" {
			return errors.New(`plugin_health: link "unset": well, unsigned, unreachable or refused`)
		}
		if s.refuse > 0 {
			s.refuse--
			if s.other {
				return errors.New("no action plugin_health")
			}
			return errors.New("plugin_health: she is not taking it yet (she is starting): tell again")
		}
	}
	return s.Host.Tell(action, arg)
}

// With no sign-in it says so at its start: unset (not set up: no news to the person), and where to sign in. A Nina
// who is starting refuses its word ("tell again"): it tells her at its next ticks until she takes it, once. Signing
// out on its card is unset too: the account is gone, nothing was refused. Its card's state says the same.
func TestNoSignInIsUnsetToldAtItsStartAndAgainUntilSheTakesIt(t *testing.T) {
	h := &starting{Host: &native.Host{Clock: time.Now()}, refuse: 2}
	p := &Plugin{H: h}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	if hs, _ := healthTold(h.Host); len(hs) != 0 {
		t.Fatalf("CONTROL: she took what she refused: %+v", hs)
	}
	for i := 0; i < 4; i++ {
		h.Clock = h.Clock.Add(time.Second)
		p.Tick(h.Clock)
	}
	hs, _ := healthTold(h.Host)
	if len(hs) != 1 || hs[0].Link != "unset" || hs[0].Why != "not signed in to Smart Life yet" || !strings.HasPrefix(hs[0].Fix, "sign in on her Settings, Tuya") {
		t.Fatalf("no sign-in at its start: %+v", hs)
	}
	var st map[string]any
	json.Unmarshal(p.State(), &st)
	if st["signed_in"] != false || st["link"] != "unset" || st["link_why"] != hs[0].Why || st["link_fix"] != hs[0].Fix {
		t.Errorf("its card's state with no sign-in: %s", p.State())
	}

	c := newCloud()
	defer c.srv.Close()
	r := signedIn(t, c, 2*time.Hour)
	r.after(6 * time.Second)
	r.want("its first reading", "well")
	if body := string(r.p.State()); strings.Contains(body, `"link"`) {
		t.Errorf("CONTROL: its card's state when all is well names a link: %s", body)
	}
	if code, _ := call(r.p, "/ui/logout", nil); code != 200 {
		t.Fatal("sign out")
	}
	hs = r.want("signed out on its card", "unset")
	if hs[0].Why != "signed out of Smart Life on her Settings" {
		t.Errorf("its words: %+v", hs[0])
	}
}

// A Nina from before the link value unset refuses it (400), and one from before plugin_health refuses the action:
// she is told nothing of a plugin not set up, once asked and not again, her log gets one line, and "unsigned" is
// never told in its place (she would tell the person the plugin is no longer signed in, of one never signed in).
// The other values go to her as before. CONTROLS: a refusal of another value is asked again a minute on (a sign-in
// Tuya refuses, to a Nina from before plugin_health); a Nina who knows the value is told it (the test above).
func TestAnOlderNinaIsNotToldUnsetAndNeverUnsignedInItsPlace(t *testing.T) {
	for _, old := range []*starting{
		{Host: &native.Host{Clock: time.Now()}, older: true},
		{Host: &native.Host{Clock: time.Now()}, refuse: 1 << 30, other: true},
	} {
		q := &Plugin{H: old}
		if err := q.Start(); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 600; i++ { // ten minutes of her ticks
			old.Clock = old.Clock.Add(time.Second)
			q.Tick(old.Clock)
		}
		if strings.Join(old.asked, ",") != "unset" || len(old.Logged) != 1 {
			t.Errorf("an older Nina (before plugin_health: %v) was asked %v in ten minutes, her log %q", old.other, old.asked, old.Logged)
		}
		if hs, raw := healthTold(old.Host); len(hs) != 0 {
			t.Errorf("an older Nina took %+v\n%s", hs, raw)
		}
	}

	// signed in on a Nina from before the value: well and unsigned reach her; signing out (unset) does not, and
	// signing out is not told as unsigned
	c := newCloud()
	defer c.srv.Close()
	r := signedIn(t, c, 2*time.Hour)
	old := &starting{Host: r.h, older: true}
	r.p.H = old
	r.after(6 * time.Second)
	r.want("its first reading, to an older Nina", "well")
	c.revoked = true
	r.after(5 * time.Minute)
	r.want("a sign-in Tuya refuses, to an older Nina", "unsigned")
	if code, _ := call(r.p, "/ui/logout", nil); code != 200 {
		t.Fatal("sign out")
	}
	for i := 0; i < 5; i++ {
		r.after(time.Minute)
	}
	r.want("signed out on its card, to an older Nina")
	if got := strings.Join(old.asked, ","); got != "well,unsigned,unset" {
		t.Errorf("an older Nina was asked %s, want well,unsigned,unset (unset once, nothing after it)", got)
	}

	// CONTROL: another value refused by a Nina from before plugin_health is asked again a minute on, not every second
	c2 := newCloud()
	defer c2.srv.Close()
	c2.revoked = true
	notTold := func(h *native.Host) (n int) {
		for _, l := range h.Logged {
			if strings.HasPrefix(l, "its state not told") {
				n++
			}
		}
		return
	}
	r2 := signedIn(t, c2, 2*time.Hour)
	before := &starting{Host: r2.h, refuse: 1 << 30, other: true}
	r2.p.H = before
	r2.after(6 * time.Second)
	for i := 0; i < 50; i++ {
		r2.after(time.Second)
	}
	if got := strings.Join(before.asked, ","); got != "unsigned" || notTold(r2.h) != 1 {
		t.Fatalf("CONTROL: a Nina from before plugin_health was asked %s in 50 s, her log %q", got, r2.h.Logged)
	}
	r2.after(15 * time.Second)
	if got := strings.Join(before.asked, ","); got != "unsigned,unsigned" || notTold(r2.h) != 1 {
		t.Errorf("CONTROL: a minute on she was asked %s, her log %q", got, r2.h.Logged)
	}
}
