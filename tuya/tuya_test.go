package tuya

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// cloud is a fake Tuya cloud: it checks each request's signature as Tuya's documentation defines it (written out
// here, not with Sign), gives a token, and one TH sensor (va_temperature in tenths, its specifications saying so).
func cloud(t *testing.T, secret string, tokens *int32) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := r.Header
		pq := r.URL.Path
		if r.URL.RawQuery != "" {
			pq += "?" + r.URL.RawQuery
		}
		empty := "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" // SHA-256 of no body
		str := h.Get("client_id") + h.Get("access_token") + h.Get("t") + h.Get("nonce") + r.Method + "\n" + empty + "\n\n" + pq
		m := hmac.New(sha256.New, []byte(secret))
		m.Write([]byte(str))
		if want := strings.ToUpper(hex.EncodeToString(m.Sum(nil))); h.Get("sign") != want || h.Get("sign_method") != "HMAC-SHA256" {
			fmt.Fprint(w, `{"success":false,"code":1004,"msg":"sign invalid"}`)
			return
		}
		switch {
		case r.URL.Path == "/v1.0/token":
			atomic.AddInt32(tokens, 1)
			fmt.Fprint(w, `{"success":true,"result":{"access_token":"tok1","expire_time":7200}}`)
		case h.Get("access_token") != "tok1":
			fmt.Fprint(w, `{"success":false,"code":1010,"msg":"token invalid"}`)
		case r.URL.Path == "/v1.0/devices/bfa75f76ed436d0166bjen":
			fmt.Fprint(w, `{"success":true,"result":{"name":"TH sensor","online":true,"category":"wsdcg","update_time":1796330000,
			  "status":[{"code":"va_temperature","value":214},{"code":"va_humidity","value":48},{"code":"battery_state","value":"high"}]}}`)
		case r.URL.Path == "/v1.0/devices/bfa75f76ed436d0166bjen/specifications":
			fmt.Fprint(w, `{"success":true,"result":{"status":[{"code":"va_temperature","values":"{\"unit\":\"℃\",\"scale\":1}"},
			  {"code":"va_humidity","values":"{\"unit\":\"%\",\"scale\":0}"}]}}`)
		default:
			fmt.Fprint(w, `{"success":false,"code":1106,"msg":"permission deny"}`)
		}
	}))
}

// A sensor is read through signed requests and one token: 21.4 °C (its tenths scaled by its specifications), 48 %,
// battery high. CONTROLS: a wrong secret is refused at the token; a device the project does not have is Tuya's refusal.
func TestASensorIsReadFromTuyasCloud(t *testing.T) {
	var tokens int32
	srv := cloud(t, "s3cret", &tokens)
	defer srv.Close()
	c, err := New("id1", "s3cret", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		r, err := c.Read(context.Background(), "bfa75f76ed436d0166bjen")
		if err != nil {
			t.Fatal(err)
		}
		if r.Temperature == nil || *r.Temperature != 21.4 || r.Humidity == nil || *r.Humidity != 48 || r.Battery != "high" || !r.Online {
			b, _ := json.Marshal(r)
			t.Fatalf("reading %s", b)
		}
	}
	if tokens != 1 {
		t.Errorf("tokens fetched %d, want 1 (kept until it expires)", tokens)
	}
	if _, err := c.Read(context.Background(), "someoneelses0000000"); err == nil || !strings.Contains(err.Error(), "permission deny") {
		t.Errorf("CONTROL: another's device: %v", err)
	}
	bad, _ := New("id1", "wrong", srv.URL)
	if err := bad.Check(context.Background()); err == nil || !strings.Contains(err.Error(), "sign invalid") {
		t.Errorf("CONTROL: a wrong secret: %v", err)
	}
}

// Her world's line for a reading. CONTROL: nothing read yet says so.
func TestALineSaysTheReading(t *testing.T) {
	f, h := 21.4, 48.0
	now := time.Unix(1796330000+12*60, 0)
	if got := Line("office", Reading{Temperature: &f, Humidity: &h, Battery: "high", Updated: 1796330000}, now); got != "office: 21.4 °C, 48 % humidity, battery high (12 min ago)" {
		t.Errorf("%q", got)
	}
	if got := Line("office", Reading{}, now); got != "office: no reading yet" {
		t.Errorf("CONTROL: %q", got)
	}
}
