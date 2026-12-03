package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// tuyaCloud: Tuya's cloud with one sensor, signatures not checked here (the tuya package's test does).
func tuyaCloud() *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/v1.0/token" && r.Header.Get("client_id") == "id1":
			fmt.Fprint(w, `{"success":true,"result":{"access_token":"tok","expire_time":7200}}`)
		case r.URL.Path == "/v1.0/token":
			fmt.Fprint(w, `{"success":false,"code":1004,"msg":"sign invalid"}`)
		case r.URL.Path == "/v1.0/devices/bfa75f76ed436d0166bjen":
			fmt.Fprint(w, `{"success":true,"result":{"name":"TH sensor","online":true,"update_time":1796330000,
			  "status":[{"code":"va_temperature","value":214},{"code":"va_humidity","value":48},{"code":"battery_state","value":"high"}]}}`)
		case strings.HasSuffix(r.URL.Path, "/specifications"):
			fmt.Fprint(w, `{"success":true,"result":{"status":[{"code":"va_temperature","values":"{\"scale\":1}"}]}}`)
		default:
			fmt.Fprint(w, `{"success":false,"code":1106,"msg":"permission deny"}`)
		}
	}))
}

// her panel: what the plugin posts (its token checked)
type panel struct {
	mu     sync.Mutex
	lines  map[string]string
	states []map[string]any
}

func (pn *panel) server(t *testing.T) *httptest.Server {
	pn.lines = map[string]string{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a struct{ Action, Arg string }
		json.NewDecoder(r.Body).Decode(&a)
		var arg struct {
			Token, Key, Line, Kind string
			Data                   map[string]any
		}
		json.Unmarshal([]byte(a.Arg), &arg)
		if arg.Token != "tok" {
			t.Errorf("posted without its token: %s", a.Arg)
		}
		pn.mu.Lock()
		defer pn.mu.Unlock()
		switch a.Action {
		case "observe":
			pn.lines[arg.Key] = arg.Line
		case "plugin_event":
			pn.states = append(pn.states, arg.Data)
		}
	}))
}

func (pn *panel) last() map[string]any {
	pn.mu.Lock()
	defer pn.mu.Unlock()
	if len(pn.states) == 0 {
		return nil
	}
	return pn.states[len(pn.states)-1]
}

// Her settings card sets the project, adds a sensor by its ID and her world gets its line; its state never carries
// the secret, and tuya.json is the process's alone. CONTROLS: a wrong secret is not saved; an ID that is not a Tuya
// device ID, and one the project does not have, are not added.
func TestHerCardAddsASensorByItsID(t *testing.T) {
	cloud := tuyaCloud()
	defer cloud.Close()
	pn := &panel{}
	nina := pn.server(t)
	defer nina.Close()
	dir := t.TempDir()
	p := &Plugin{Path: filepath.Join(dir, "tuya.json"), Nina: &Nina{URL: nina.URL, Token: "tok"}, Base: cloud.URL,
		Now: func() time.Time { return time.Unix(1796330000+60, 0) }}
	mux := http.NewServeMux()
	p.Routes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	call := func(path string, body any) int {
		b, _ := json.Marshal(body)
		resp, err := http.Post(srv.URL+path, "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := call("/ui/credentials", map[string]string{"access_id": "wrong", "access_secret": "s3cret-value", "region": "eu"}); c == 200 {
		t.Error("CONTROL: credentials Tuya refuses were taken")
	}
	if _, err := os.Stat(p.Path); err == nil {
		t.Error("CONTROL: a refused project was saved")
	}
	if c := call("/ui/credentials", map[string]string{"access_id": "id1", "access_secret": "s3cret-value", "region": "eu"}); c != 200 {
		t.Fatalf("credentials: %d (%v)", c, pn.last())
	}
	if c := call("/ui/sensors/add", map[string]string{"id": "not an id!", "name": "x"}); c == 200 {
		t.Error("CONTROL: a malformed ID was added")
	}
	if c := call("/ui/sensors/add", map[string]string{"id": "someoneelses0000000", "name": "x"}); c == 200 {
		t.Error("CONTROL: a device the project does not have was added")
	}
	if c := call("/ui/sensors/add", map[string]string{"id": "bfa75f76ed436d0166bjen", "name": "office"}); c != 200 {
		t.Fatalf("add: %d (%v)", c, pn.last())
	}
	for i := 0; i < 50; i++ {
		pn.mu.Lock()
		l := pn.lines["tuya_bfa75f76ed436d0166bjen"]
		pn.mu.Unlock()
		if l != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	pn.mu.Lock()
	line := pn.lines["tuya_bfa75f76ed436d0166bjen"]
	pn.mu.Unlock()
	if line != "sensor office: 21.4 °C, 48 % humidity, battery high (just now)" {
		t.Errorf("her world: %q", line)
	}
	st, _ := json.Marshal(p.State())
	if strings.Contains(string(st), "s3cret") || !strings.Contains(string(st), `"name":"office"`) {
		t.Errorf("state %s", st)
	}
	fi, err := os.Stat(p.Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("tuya.json: %v %v", fi, err)
	}
	b, _ := os.ReadFile(p.Path)
	var saved Settings
	json.Unmarshal(b, &saved)
	if len(saved.Sensors) != 1 || saved.Sensors[0].Name != "office" || saved.AccessSecret != "s3cret-value" {
		t.Errorf("saved %+v", saved)
	}
	if c := call("/ui/sensors/remove", map[string]string{"id": "bfa75f76ed436d0166bjen"}); c != 200 || len(p.State()["sensors"].([]map[string]any)) != 0 {
		t.Errorf("remove: %d %v", c, p.State())
	}
}
