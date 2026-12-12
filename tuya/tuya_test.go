package tuya

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nina-ai-dev/nina-tuya-plugin/internal/native"
)

var nh = &native.Host{}

// ordered is the signed headers in their order, from a map.
func ordered(h map[string]string) []string {
	var o []string
	for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
		o = append(o, k, h[k])
	}
	return o
}

// Vectors made by Tuya's own Python SDK (tuya-device-sharing-sdk 0.2.15: _secret_generating, _aes_gcm_encrypt,
// _restful_sign) for one request: the Go port derives the same keys, signs the same, and opens what Python sealed.
// CONTROL: another refresh token gives other keys, and the sealed query does not open with them.
func TestThePortMatchesTuyasSDK(t *testing.T) {
	const rid, refresh = "0b9d3c1e-6a4f-4c2b-9e1d-7f3a2b5c8d90", "refresh-token-example"
	const query = "U0RaWXAzeHIyTjVTHNgsXV84F0LXzjNteM7VTivIO9vfzN8Yoee64DEQBXj2zY94cLFehdlyKcI6+elTkEfE"
	secret, hk := RequestSecret(nh, rid, refresh)
	if hk != "180fd7a0f2c576127c279dcbd898f989" || secret != "92e01d0ccbdef601" {
		t.Fatalf("keys %s %s", hk, secret)
	}
	h := map[string]string{"X-appKey": ClientID, "X-requestId": rid, "X-sid": "", "X-time": "1796330000000", "X-token": "acc"}
	if s := SignRequest(nh, hk, ordered(h), query, ""); s != "4f38382afacae8b602075e1389a121a69a43863742c06906e5eda570606b261b" {
		t.Errorf("sign %s", s)
	}
	p, err := Decrypt(nh, query, secret)
	if err != nil || string(p) != `{"devIds":"bfa75f76ed436d0166bjen"}` {
		t.Errorf("opened %q %v", p, err)
	}
	other, _ := RequestSecret(nh, rid, "another-refresh-token")
	if other == secret {
		t.Fatal("CONTROL: the same secret for another refresh token")
	}
	if _, err := Decrypt(nh, query, other); err == nil {
		t.Error("CONTROL: the sealed query opened with another's key")
	}
	enc, _ := Encrypt(nh, []byte(`{"a":1}`), secret)
	if back, err := Decrypt(nh, enc, secret); err != nil || string(back) != `{"a":1}` {
		t.Errorf("round trip %q %v", back, err)
	}
}

// sharing is Tuya's sharing API for one account: it opens each request with the key the request's id and the refresh
// token give, checks its signature, and seals its answer; one TH sensor; the token renewed once asked.
func sharing(t *testing.T, renewals *int32) *httptest.Server {
	refresh := "r1"
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v1.0/m/life/home-assistant/qrcode/tokens") { // the sign-in (no signature)
			switch {
			case r.Method == "POST" && r.URL.Query().Get("usercode") == "UC1" && r.URL.Query().Get("schema") == Schema:
				fmt.Fprint(w, `{"success":true,"result":{"qrcode":"qr123"}}`)
			case r.Method == "POST":
				fmt.Fprint(w, `{"success":false,"code":1004,"msg":"user code invalid"}`)
			case strings.HasSuffix(r.URL.Path, "/qr123"):
				fmt.Fprintf(w, `{"success":true,"t":1796330000000,"result":{"access_token":"a1","refresh_token":"r1","expire_time":7200,
				  "uid":"u1","endpoint":%q,"terminal_id":"term1","username":"ana"}}`, "http://"+r.Host)
			}
			return
		}
		rid := r.Header.Get("X-requestId")
		secret, hk := RequestSecret(nh, rid, refresh)
		h := map[string]string{}
		for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
			h[k] = r.Header.Get(k)
		}
		if r.Header.Get("X-sign") != SignRequest(nh, hk, ordered(h), r.URL.Query().Get("encdata"), "") || h["X-appKey"] != ClientID {
			fmt.Fprint(w, `{"success":false,"code":1004,"msg":"sign invalid"}`)
			return
		}
		var params map[string]any
		if e := r.URL.Query().Get("encdata"); e != "" {
			p, err := Decrypt(nh, e, secret)
			if err != nil {
				fmt.Fprint(w, `{"success":false,"code":1,"msg":"not opened"}`)
				return
			}
			json.Unmarshal(p, &params)
		}
		answer := func(v string) {
			enc, _ := Encrypt(nh, []byte(v), secret)
			fmt.Fprintf(w, `{"success":true,"t":1796330000000,"result":%q}`, enc)
		}
		switch {
		case r.URL.Path == "/v1.0/m/token/r1":
			atomic.AddInt32(renewals, 1)
			enc, _ := Encrypt(nh, []byte(`{"expireTime":7200,"uid":"u1","accessToken":"a2","refreshToken":"r1"}`), secret)
			fmt.Fprintf(w, `{"success":true,"t":1796337170000,"result":%q}`, enc) // its own time: the token's last 30 s
		case h["X-token"] != "a1" && h["X-token"] != "a2":
			fmt.Fprint(w, `{"success":false,"code":1010,"msg":"token invalid"}`)
		case r.URL.Path == "/v1.0/m/life/ha/devices/detail" && params["devIds"] == "bfa75f76ed436d0166bjen":
			answer(`[{"id":"bfa75f76ed436d0166bjen","name":"TH sensor","online":true,"category":"wsdcg","update_time":1796330000,
			  "status":[{"code":"va_temperature","value":214},{"code":"va_humidity","value":48},{"code":"battery_state","value":"high"}]}]`)
		case r.URL.Path == "/v1.0/m/life/ha/devices/detail":
			answer(`[]`)
		case r.URL.Path == "/v1.1/m/life/bfa75f76ed436d0166bjen/specifications":
			answer(`{"functions":[],"status":[{"code":"va_temperature","values":"{\"unit\":\"℃\",\"scale\":1}"},{"code":"va_humidity","values":"{\"scale\":0}"}]}`)
		default:
			fmt.Fprint(w, `{"success":false,"code":1106,"msg":"permission deny"}`)
		}
	}))
}

// A user code gives a QR code; once scanned, the sign-in; the account's sensor is read through signed, sealed
// requests: 21.4 °C (tenths, by its specifications), 48 %, battery high; an expiring token is renewed and kept.
// CONTROLS: a wrong user code gives no QR code; a device not in the account is said so.
func TestASensorIsReadThroughTheSmartLifeAccount(t *testing.T) {
	var renewals int32
	srv := sharing(t, &renewals)
	defer srv.Close()
	if _, err := QR(nh, srv.URL, "wrong"); err == nil {
		t.Error("CONTROL: a wrong user code gave a QR code")
	}
	qr, err := QR(nh, srv.URL, "UC1")
	if err != nil || QRContent(qr) != "tuyaSmart--qrLogin?token=qr123" {
		t.Fatalf("%q %v", qr, err)
	}
	tok, err := Login(nh, srv.URL, qr, "UC1")
	if err != nil || tok == nil || tok.Endpoint != srv.URL || tok.ExpireMS != 1796330000000+7200*1000 {
		t.Fatalf("%+v %v", tok, err)
	}
	c := New(nh, *tok)
	nh.Clock = time.UnixMilli(tok.ExpireMS - 30_000) // within its last minute: renewed first
	defer func() { nh.Clock = time.Time{} }()
	var kept Token
	c.Saved = func(t Token) { kept = t }
	r, err := c.Read("bfa75f76ed436d0166bjen")
	if err != nil || r.Temperature == nil || *r.Temperature != 21.4 || *r.Humidity != 48 || r.Battery != "high" || !r.Online {
		b, _ := json.Marshal(r)
		t.Fatalf("%s %v", b, err)
	}
	if renewals != 1 || kept.AccessToken != "a2" {
		t.Errorf("renewed %d times, kept %+v", renewals, kept)
	}
	if _, err := c.Read("notmine0000000000000"); err == nil || !strings.Contains(err.Error(), "no device") {
		t.Errorf("CONTROL: another's device: %v", err)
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

// A network failure's words lose the request's URL (a renewal's carries the refresh token) and keep the cause.
// CONTROL: words with no URL stay as they are.
func TestNoURL(t *testing.T) {
	for in, want := range map[string]string{
		`http: Get "https://apigw.tuyaeu.com/v1.0/m/token/REFRESH?x=1": dial tcp: lookup apigw.tuyaeu.com: no such host`: "dial tcp: lookup apigw.tuyaeu.com: no such host",
		`Get "http://127.0.0.1:1/v1.0/m/token/REFRESH": EOF`:                                                             "EOF",
		`Get "https://apigw.tuyaeu.com/v1.0/m/token/REFRESH"`:                                                            "no answer",
		`no answer from https://apigw.tuyaeu.com/v1.0/m/token/REFRESH`:                                                   "no answer",
		"needs 2000000 bytes": "needs 2000000 bytes",
	} {
		if got := NoURL(in); got != want {
			t.Errorf("NoURL(%q) = %q, want %q", in, got, want)
		}
	}
}
