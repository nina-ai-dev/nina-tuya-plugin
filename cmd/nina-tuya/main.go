// nina-tuya: the tuya plugin as its own process (nina-live app/processes.go: started by Nina from her plugin store,
// its binary in its release). The person's Tuya sensors (a temperature and humidity sensor like the TH01Y), read from
// Tuya's cloud: battery sensors sleep and talk only to it (pero, 2026-12-03).
//
//   - her settings' Tuya card (web/tuya-card.js) calls it through her panel (plugin_call: /ui/state, /ui/credentials,
//     /ui/sensors/add, /ui/sensors/remove, /ui/refresh); what it answers is its "tuya_state" event on her screens'
//     stream: the project (never its secret), the sensors and their readings, the last error;
//   - every few minutes each sensor's reading goes into her world (observe: "office: 21.4 °C, 48 % humidity, battery
//     high (12 min ago)") and to her screens (tuya_state);
//   - her tasks get tuya_sensors (MCP): the readings now.
//
// Its settings are its data folder's tuya.json (chmod 600): the cloud project's Access ID and Secret, its region, and
// the sensors by device ID (as Smart Life shows it: the device's Virtual ID) with the person's name for each.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/tuya"
)

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	log.SetFlags(log.Ltime)
	every, _ := time.ParseDuration(env("NINA_TUYA_EVERY", "5m"))
	p := &Plugin{Path: filepath.Join(env("NINA_PLUGIN_DATA", "."), "tuya.json"),
		Nina: &Nina{URL: strings.TrimRight(env("NINA_URL", "http://127.0.0.1:8770"), "/"), Token: os.Getenv("NINA_PLUGIN_TOKEN")},
		Now:  time.Now}
	if err := p.Load(); err != nil {
		log.Printf("its settings: %v", err)
	}
	go func() {
		time.Sleep(5 * time.Second) // her panel first
		for {
			p.Refresh(context.Background())
			time.Sleep(max(every, time.Minute))
		}
	}()
	mux := http.NewServeMux()
	p.Routes(mux)
	addr := env("NINA_PLUGIN_LISTEN", "127.0.0.1:8793")
	log.Printf("nina-tuya: MCP and its card's calls at http://%s; her panel %s; every %v", addr, p.Nina.URL, every)
	log.Fatal(http.ListenAndServe(addr, mux))
}

// Sensor is one of the person's sensors.
type Sensor struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// Settings are tuya.json.
type Settings struct {
	AccessID     string   `json:"access_id"`
	AccessSecret string   `json:"access_secret"`
	Region       string   `json:"region"`
	Sensors      []Sensor `json:"sensors"`
}

// Plugin is the process's state.
type Plugin struct {
	Path string
	Nina *Nina
	Now  func() time.Time
	// Base: Tuya's API for every region (tests: an httptest server); "" the region's own
	Base string

	mu       sync.Mutex
	s        Settings
	cli      *tuya.Client
	readings map[string]tuya.Reading
	errs     map[string]string // sensor → its last error
	err      string            // the project's last error
}

// Load reads tuya.json (none yet: nothing set).
func (p *Plugin) Load() error {
	b, err := os.ReadFile(p.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var s Settings
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("%s: %w", p.Path, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.s = s
	p.cli = nil
	if s.AccessID != "" {
		p.cli, err = p.client(s)
	}
	return err
}

func (p *Plugin) client(s Settings) (*tuya.Client, error) {
	c, err := tuya.New(s.AccessID, s.AccessSecret, firstOf(s.Region, "eu"))
	if err == nil && p.Base != "" {
		c.Base = p.Base
	}
	if err == nil && p.Now != nil {
		c.Now = p.Now
	}
	return c, err
}

// save writes tuya.json (0600: its secret).
func (p *Plugin) save(s Settings) error {
	b, _ := json.MarshalIndent(s, "", "  ")
	if err := os.MkdirAll(filepath.Dir(p.Path), 0o700); err != nil {
		return err
	}
	tmp := p.Path + ".new"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p.Path)
}

// Refresh reads every sensor, tells her world each one's line and her screens the state.
func (p *Plugin) Refresh(ctx context.Context) {
	p.mu.Lock()
	cli, sensors := p.cli, append([]Sensor(nil), p.s.Sensors...)
	p.mu.Unlock()
	if cli != nil {
		ctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		got, errs := map[string]tuya.Reading{}, map[string]string{}
		for _, s := range sensors {
			r, err := cli.Read(ctx, s.ID)
			if err != nil {
				errs[s.ID] = err.Error()
				log.Printf("%s (%s): %v", s.Name, s.ID, err)
				continue
			}
			got[s.ID] = r
			p.Nina.Observe("tuya_"+s.ID, "sensor "+tuya.Line(s.Name, r, p.Now()))
		}
		p.mu.Lock()
		p.readings, p.errs = got, errs
		p.mu.Unlock()
	}
	p.Nina.Event("tuya_state", p.State())
}

// State is what her card shows (never the secret).
func (p *Plugin) State() map[string]any {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ss []map[string]any
	for _, s := range p.s.Sensors {
		e := map[string]any{"id": s.ID, "name": s.Name}
		if r, ok := p.readings[s.ID]; ok {
			e["reading"] = r
			e["line"] = tuya.Line(s.Name, r, p.Now())
		}
		if err := p.errs[s.ID]; err != "" {
			e["error"] = err
		}
		ss = append(ss, e)
	}
	tail := p.s.AccessID
	if len(tail) > 4 {
		tail = "…" + tail[len(tail)-4:]
	}
	return map[string]any{"configured": p.cli != nil, "access_id": tail, "secret_set": p.s.AccessSecret != "",
		"region": firstOf(p.s.Region, "eu"), "sensors": ss, "error": p.err}
}

var deviceID = regexp.MustCompile(`^[A-Za-z0-9]{10,40}$`)

// Routes: its MCP server and its card's calls (under /ui/, through her panel's plugin_call).
func (p *Plugin) Routes(mux *http.ServeMux) {
	ok := func(w http.ResponseWriter) { w.Header().Set("Content-Type", "application/json"); w.Write([]byte("{}")) }
	fail := func(w http.ResponseWriter, code int, err error) {
		p.mu.Lock()
		p.err = err.Error()
		p.mu.Unlock()
		p.Nina.Event("tuya_state", p.State())
		http.Error(w, err.Error(), code)
	}
	read := func(r *http.Request, v any) error {
		return json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<16)).Decode(v)
	}
	mux.HandleFunc("POST /ui/state", func(w http.ResponseWriter, r *http.Request) {
		p.Nina.Event("tuya_state", p.State())
		ok(w)
	})
	mux.HandleFunc("POST /ui/refresh", func(w http.ResponseWriter, r *http.Request) {
		go p.Refresh(context.Background())
		ok(w)
	})
	mux.HandleFunc("POST /ui/credentials", func(w http.ResponseWriter, r *http.Request) {
		var a struct{ AccessID, AccessSecret, Region string }
		var raw map[string]string
		if err := read(r, &raw); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		a.AccessID, a.AccessSecret, a.Region = strings.TrimSpace(raw["access_id"]), strings.TrimSpace(raw["access_secret"]), strings.TrimSpace(raw["region"])
		p.mu.Lock()
		s := p.s
		p.mu.Unlock()
		s.AccessID, s.Region = a.AccessID, firstOf(a.Region, firstOf(s.Region, "eu"))
		if a.AccessSecret != "" { // empty: the one it has
			s.AccessSecret = a.AccessSecret
		}
		cli, err := p.client(s)
		if err == nil {
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			err = cli.Check(ctx)
			cancel()
		}
		if err != nil {
			fail(w, http.StatusBadGateway, fmt.Errorf("not saved: %w", err))
			return
		}
		if err := p.save(s); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		p.mu.Lock()
		p.s, p.cli, p.err = s, cli, ""
		p.mu.Unlock()
		go p.Refresh(context.Background())
		ok(w)
	})
	mux.HandleFunc("POST /ui/sensors/add", func(w http.ResponseWriter, r *http.Request) {
		var a Sensor
		if err := read(r, &a); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		a.ID, a.Name = strings.TrimSpace(a.ID), strings.TrimSpace(a.Name)
		if !deviceID.MatchString(a.ID) {
			fail(w, http.StatusBadRequest, fmt.Errorf("%q is not a Tuya device ID (Smart Life: the device → ✎ → Device information → Virtual ID)", a.ID))
			return
		}
		p.mu.Lock()
		cli, s := p.cli, p.s
		p.mu.Unlock()
		if cli == nil {
			fail(w, http.StatusConflict, errors.New("first the Tuya project's Access ID and Secret"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		rd, err := cli.Read(ctx, a.ID)
		cancel()
		if err != nil {
			fail(w, http.StatusBadGateway, fmt.Errorf("Tuya does not give %s to this project (is the Smart Life account linked to it?): %w", a.ID, err))
			return
		}
		if a.Name == "" {
			a.Name = firstOf(rd.Name, a.ID)
		}
		var out []Sensor
		for _, x := range s.Sensors {
			if x.ID != a.ID {
				out = append(out, x)
			}
		}
		s.Sensors = append(out, a)
		sort.SliceStable(s.Sensors, func(i, j int) bool { return s.Sensors[i].Name < s.Sensors[j].Name })
		if err := p.save(s); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		p.mu.Lock()
		p.s, p.err = s, ""
		p.mu.Unlock()
		go p.Refresh(context.Background())
		ok(w)
	})
	mux.HandleFunc("POST /ui/sensors/remove", func(w http.ResponseWriter, r *http.Request) {
		var a Sensor
		if err := read(r, &a); err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		p.mu.Lock()
		s := p.s
		var out []Sensor
		for _, x := range s.Sensors {
			if x.ID != a.ID {
				out = append(out, x)
			}
		}
		s.Sensors = out
		p.mu.Unlock()
		if err := p.save(s); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		p.mu.Lock()
		p.s = s
		delete(p.readings, a.ID)
		p.mu.Unlock()
		p.Nina.Observe("tuya_"+a.ID, "")
		p.Nina.Event("tuya_state", p.State())
		ok(w)
	})
	mux.Handle("/mcp", &MCP{Tools: []Tool{{Name: "tuya_sensors",
		Description: "The person's Tuya sensors now: each one's temperature, humidity and battery, as Tuya's cloud last heard " +
			"it (a battery sensor reports every few minutes). Read only.",
		Schema: map[string]any{"type": "object", "properties": map[string]any{}},
		Call: func(ctx context.Context, _ map[string]any) (string, bool) {
			p.Refresh(ctx)
			st := p.State()
			ss, _ := st["sensors"].([]map[string]any)
			if !st["configured"].(bool) {
				return "no Tuya project set in her settings yet", true
			}
			if len(ss) == 0 {
				return "no Tuya sensor added in her settings yet", false
			}
			var lines []string
			for _, s := range ss {
				if l, ok := s["line"].(string); ok {
					lines = append(lines, l)
				} else {
					lines = append(lines, fmt.Sprintf("%s: not read (%v)", s["name"], s["error"]))
				}
			}
			return strings.Join(lines, "\n"), false
		}}}})
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// Nina is her panel, as this plugin calls it (its token on every call).
type Nina struct {
	URL, Token string
	HTTP       *http.Client
}

func (n *Nina) do(action string, arg map[string]any) error {
	if n == nil || n.URL == "" {
		return nil
	}
	arg["token"] = n.Token
	a, _ := json.Marshal(arg)
	body, _ := json.Marshal(map[string]string{"action": action, "arg": string(a)})
	hc := n.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Post(n.URL+"/api/do", "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", action, resp.Status)
	}
	return nil
}

// Observe: a line into her world ("" takes it away).
func (n *Nina) Observe(key, line string) {
	if err := n.do("observe", map[string]any{"key": key, "line": line}); err != nil {
		log.Printf("her world: %v", err)
	}
}

// Event: on her screens' stream (its card's).
func (n *Nina) Event(kind string, d map[string]any) {
	if err := n.do("plugin_event", map[string]any{"kind": kind, "data": d}); err != nil {
		log.Printf("her screens: %v", err)
	}
}

// Tool is one MCP tool.
type Tool struct {
	Name, Description string
	Schema            map[string]any
	Call              func(ctx context.Context, args map[string]any) (string, bool)
}

// MCP is its MCP server (streamable HTTP, JSON answers).
type MCP struct{ Tools []Tool }

func (s *MCP) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST JSON-RPC", http.StatusMethodNotAllowed)
		return
	}
	var q struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&q); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if len(q.ID) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	out := map[string]any{"jsonrpc": "2.0", "id": q.ID}
	switch q.Method {
	case "initialize":
		b := make([]byte, 8)
		rand.Read(b)
		w.Header().Set("Mcp-Session-Id", hex.EncodeToString(b))
		out["result"] = map[string]any{"protocolVersion": "2025-03-26", "capabilities": map[string]any{"tools": map[string]any{}},
			"serverInfo": map[string]any{"name": "nina-tuya", "version": "0.1.0"}}
	case "ping":
		out["result"] = map[string]any{}
	case "tools/list":
		ts := []map[string]any{}
		for _, t := range s.Tools {
			ts = append(ts, map[string]any{"name": t.Name, "description": t.Description, "inputSchema": t.Schema})
		}
		out["result"] = map[string]any{"tools": ts}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		json.Unmarshal(q.Params, &p)
		text, isErr := "no tool "+p.Name, true
		for _, t := range s.Tools {
			if t.Name == p.Name {
				text, isErr = t.Call(r.Context(), p.Arguments)
			}
		}
		out["result"] = map[string]any{"content": []map[string]any{{"type": "text", "text": text}}, "isError": isErr}
	default:
		out["error"] = map[string]any{"code": -32601, "message": "no method " + q.Method}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(out)
}
