// Package tuya reads the person's Tuya devices through Tuya's Device Sharing API: the person's Smart Life account,
// signed in once by its user code and a QR code scanned in the Smart Life app, with no Tuya developer project (the
// way Home Assistant's Tuya integration signs in; Tuya's MIT-licensed tuya-device-sharing-sdk, ported here: the
// sign-in, the signed and encrypted requests, the token's renewal, a device's details and specifications). A battery
// sensor sleeps and talks only to Tuya's cloud, which keeps its last reading (pero, 2026-12-03: the TH01Y said
// nothing on the LAN in three captures).
//
// The app identity is Home Assistant's (ClientID, Schema): the person's own account through it. A Nina published to
// others needs an identity of her own from Tuya.
package tuya

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ClientID = "HA_3y9q4ak7g4ephrvke" // Home Assistant's Tuya app identity (its tuya integration's const.py)
	Schema   = "haauthorize"
	LoginURL = "https://apigw.iotbing.com"
)

// Token is a signed-in account: what the sign-in gives, kept (tuya.json) and renewed.
type Token struct {
	UserCode     string `json:"user_code"`
	Endpoint     string `json:"endpoint"`    // the account's API (https://apigw.tuyaeu.com)
	TerminalID   string `json:"terminal_id"` // this sign-in's
	UID          string `json:"uid"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpireMS     int64  `json:"expire_ms"` // when the access token expires (unix ms)
	Username     string `json:"username,omitempty"`
}

// Error is Tuya's refusal.
type Error struct {
	Code any
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("Tuya: %s (code %v)", e.Msg, e.Code) }

func httpc(c *http.Client) *http.Client {
	if c != nil {
		return c
	}
	return &http.Client{Timeout: 30 * time.Second}
}

// QR starts a sign-in for a Smart Life user code (the app: Me → ⚙ → Account and Security → User Code): the code to
// show as a QR (QRContent) and to poll with Login.
func QR(ctx context.Context, hc *http.Client, base, userCode string) (string, error) {
	q := url.Values{"clientid": {ClientID}, "usercode": {userCode}, "schema": {Schema}}
	var r struct {
		Success bool   `json:"success"`
		Code    any    `json:"code"`
		Msg     string `json:"msg"`
		Result  struct {
			QRCode string `json:"qrcode"`
		} `json:"result"`
	}
	if err := plain(ctx, hc, "POST", base+"/v1.0/m/life/home-assistant/qrcode/tokens?"+q.Encode(), &r); err != nil {
		return "", err
	}
	if !r.Success || r.Result.QRCode == "" {
		return "", &Error{r.Code, firstOf(r.Msg, "no QR code for that user code")}
	}
	return r.Result.QRCode, nil
}

// QRContent is what the QR code says: the Smart Life app's sign-in.
func QRContent(qrcode string) string { return "tuyaSmart--qrLogin?token=" + qrcode }

// Login asks whether the QR code was scanned and the sign-in confirmed in the app: the token when it was, nil while not.
func Login(ctx context.Context, hc *http.Client, base, qrcode, userCode string) (*Token, error) {
	q := url.Values{"clientid": {ClientID}, "usercode": {userCode}}
	var r struct {
		Success bool  `json:"success"`
		T       int64 `json:"t"`
		Result  struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpireTime   int64  `json:"expire_time"`
			UID          string `json:"uid"`
			Endpoint     string `json:"endpoint"`
			TerminalID   string `json:"terminal_id"`
			Username     string `json:"username"`
		} `json:"result"`
	}
	if err := plain(ctx, hc, "GET", base+"/v1.0/m/life/home-assistant/qrcode/tokens/"+url.PathEscape(qrcode)+"?"+q.Encode(), &r); err != nil {
		return nil, err
	}
	if !r.Success || r.Result.AccessToken == "" {
		return nil, nil // not scanned yet (Tuya says so as a failure)
	}
	x := r.Result
	return &Token{UserCode: userCode, Endpoint: x.Endpoint, TerminalID: x.TerminalID, UID: x.UID, AccessToken: x.AccessToken,
		RefreshToken: x.RefreshToken, ExpireMS: r.T + x.ExpireTime*1000, Username: x.Username}, nil
}

func plain(ctx context.Context, hc *http.Client, method, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return err
	}
	resp, err := httpc(hc).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("Tuya answered %s: %.120s", resp.Status, b)
	}
	return nil
}

// Client is a signed-in account's API.
type Client struct {
	HTTP  *http.Client
	Now   func() time.Time
	Saved func(Token) // a renewed token, to keep

	mu    sync.Mutex
	tok   Token
	specs map[string]map[string]int // device → status code → its scale
}

// New is a client for a signed-in account.
func New(t Token) *Client { return &Client{tok: t, Now: time.Now} }

// Token is the account's token now.
func (c *Client) Token() Token { c.mu.Lock(); defer c.mu.Unlock(); return c.tok }

// RequestSecret is a request's AES key and signing key: hashKey = md5hex(rid + refresh token); secret = the first 16
// hex characters of HMAC-SHA256(rid, hashKey) (no session id).
func RequestSecret(rid, refresh string) (secret, hashKey string) {
	h := md5.Sum([]byte(rid + refresh))
	hashKey = hex.EncodeToString(h[:])
	m := hmac.New(sha256.New, []byte(rid))
	m.Write([]byte(hashKey))
	return hex.EncodeToString(m.Sum(nil))[:16], hashKey
}

// SignRequest: HMAC-SHA256(hashKey) over the headers that are set ("X-appKey=…||X-requestId=…||X-time=…||X-token=…"),
// then the encrypted query and body.
func SignRequest(hashKey string, h map[string]string, query, body string) string {
	var parts []string
	for _, k := range []string{"X-appKey", "X-requestId", "X-sid", "X-time", "X-token"} {
		if v := h[k]; v != "" {
			parts = append(parts, k+"="+v)
		}
	}
	m := hmac.New(sha256.New, []byte(hashKey))
	m.Write([]byte(strings.Join(parts, "||") + query + body))
	return hex.EncodeToString(m.Sum(nil))
}

const nonceChars = "ABCDEFGHJKMNPQRSTWXYZabcdefhijkmnprstwxyz2345678"

// Encrypt: AES-GCM with the request's secret and a 12-character nonce; base64(nonce) + base64(ciphertext and tag).
func Encrypt(plain []byte, secret string) (string, error) {
	nonce := make([]byte, 12)
	for i := range nonce {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(nonceChars))))
		if err != nil {
			return "", err
		}
		nonce[i] = nonceChars[n.Int64()]
	}
	g, err := gcm(secret)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(nonce) + base64.StdEncoding.EncodeToString(g.Seal(nil, nonce, plain, nil)), nil
}

// Decrypt is a result: base64 of the nonce (12 bytes) and the ciphertext with its tag.
func Decrypt(data, secret string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(b) < 12+16 {
		return nil, fmt.Errorf("Tuya's result is not what it encrypts (%v)", err)
	}
	g, err := gcm(secret)
	if err != nil {
		return nil, err
	}
	return g.Open(nil, b[:12], b[12:], nil)
}

func gcm(secret string) (cipher.AEAD, error) {
	blk, err := aes.NewCipher([]byte(secret))
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

func uuid4() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// request is one signed, encrypted call; its result decrypted into out (t: the answer's time, ms).
func (c *Client) request(ctx context.Context, method, path string, params map[string]any, out any, renewing bool) (t int64, err error) {
	if !renewing {
		if err := c.renew(ctx); err != nil {
			return 0, err
		}
	}
	tok := c.Token()
	rid := uuid4()
	secret, hashKey := RequestSecret(rid, tok.RefreshToken)
	u := strings.TrimRight(tok.Endpoint, "/") + path
	query := ""
	if len(params) > 0 {
		p, _ := json.Marshal(params)
		enc, err := Encrypt(p, secret)
		if err != nil {
			return 0, err
		}
		query = enc
		u += "?" + url.Values{"encdata": {enc}}.Encode()
	}
	h := map[string]string{"X-appKey": ClientID, "X-requestId": rid, "X-sid": "", "X-time": strconv.FormatInt(c.Now().UnixMilli(), 10)}
	if tok.AccessToken != "" {
		h["X-token"] = tok.AccessToken
	}
	h["X-sign"] = SignRequest(hashKey, h, query, "")
	req, err := http.NewRequestWithContext(ctx, method, u, nil)
	if err != nil {
		return 0, err
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, err := httpc(c.HTTP).Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("Tuya: %s %.120s", resp.Status, b)
	}
	var r struct {
		Success bool            `json:"success"`
		T       int64           `json:"t"`
		Code    any             `json:"code"`
		Msg     string          `json:"msg"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return 0, fmt.Errorf("Tuya answered %.120s", b)
	}
	if !r.Success {
		return r.T, &Error{r.Code, r.Msg}
	}
	if out == nil || len(r.Result) == 0 || string(r.Result) == "null" {
		return r.T, nil
	}
	var enc string
	if json.Unmarshal(r.Result, &enc) != nil {
		return r.T, json.Unmarshal(r.Result, out) // not encrypted
	}
	p, err := Decrypt(enc, secret)
	if err != nil {
		return r.T, err
	}
	return r.T, json.Unmarshal(p, out)
}

// renew: the access token renewed a minute before it expires (its refresh token: GET /v1.0/m/token/<refresh>).
func (c *Client) renew(ctx context.Context) error {
	tok := c.Token()
	if tok.ExpireMS-60_000 > c.Now().UnixMilli() {
		return nil
	}
	var r struct {
		ExpireTime   int64  `json:"expireTime"`
		UID          string `json:"uid"`
		AccessToken  string `json:"accessToken"`
		RefreshToken string `json:"refreshToken"`
	}
	t, err := c.request(ctx, "GET", "/v1.0/m/token/"+url.PathEscape(tok.RefreshToken), nil, &r, true)
	if err != nil {
		return fmt.Errorf("the sign-in could not be renewed (sign in again): %w", err)
	}
	if r.AccessToken == "" {
		return errors.New("the sign-in could not be renewed (sign in again)")
	}
	if t == 0 {
		t = c.Now().UnixMilli()
	}
	c.mu.Lock()
	c.tok.AccessToken, c.tok.RefreshToken, c.tok.ExpireMS = r.AccessToken, r.RefreshToken, t+r.ExpireTime*1000
	if r.UID != "" {
		c.tok.UID = r.UID
	}
	nt := c.tok
	c.mu.Unlock()
	if c.Saved != nil {
		c.Saved(nt)
	}
	return nil
}

// Device is one of the account's devices, as its homes list them.
type Device struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Category string `json:"category"`
	Online   bool   `json:"online"`
}

// Devices are the account's devices, in all its homes (the card offers the sensors among them).
func (c *Client) Devices(ctx context.Context) ([]Device, error) {
	var homes []struct {
		OwnerID any    `json:"ownerId"`
		Name    string `json:"name"`
	}
	if _, err := c.request(ctx, "GET", "/v1.0/m/life/users/homes", nil, &homes, false); err != nil {
		return nil, err
	}
	var out []Device
	for _, h := range homes {
		var ds []Device
		if _, err := c.request(ctx, "GET", "/v1.0/m/life/ha/home/devices", map[string]any{"homeId": fmt.Sprint(h.OwnerID)}, &ds, false); err != nil {
			return out, err
		}
		out = append(out, ds...)
	}
	return out, nil
}

// Reading is a sensor now, as Tuya's cloud last heard it.
type Reading struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"` // Tuya's name for it (the person's own name is the config's)
	Online      bool     `json:"online"`
	Category    string   `json:"category"`
	Temperature *float64 `json:"temperature,omitempty"` // °C
	Humidity    *float64 `json:"humidity,omitempty"`    // %
	Battery     string   `json:"battery,omitempty"`     // high | middle | low, or "NN %"
	Updated     int64    `json:"updated,omitempty"`     // unix seconds: its last report
}

type status struct {
	Code  string          `json:"code"`
	Value json.RawMessage `json:"value"`
}

// scales: each status code's scale (value / 10^scale), from the device's specifications (cached).
func (c *Client) scales(ctx context.Context, id string) map[string]int {
	c.mu.Lock()
	if s, ok := c.specs[id]; ok {
		c.mu.Unlock()
		return s
	}
	c.mu.Unlock()
	var r struct {
		Status []struct {
			Code   string `json:"code"`
			Values string `json:"values"`
		} `json:"status"`
	}
	if _, err := c.request(ctx, "GET", "/v1.1/m/life/"+url.PathEscape(id)+"/specifications", nil, &r, false); err != nil {
		return nil
	}
	out := map[string]int{}
	for _, s := range r.Status {
		var v struct {
			Scale int `json:"scale"`
		}
		if json.Unmarshal([]byte(s.Values), &v) == nil {
			out[s.Code] = v.Scale
		}
	}
	c.mu.Lock()
	if c.specs == nil {
		c.specs = map[string]map[string]int{}
	}
	c.specs[id] = out
	c.mu.Unlock()
	return out
}

// Read is one device's reading: online, its last report, and its temperature, humidity and battery, whatever codes its
// category uses (va_temperature or temp_current, va_humidity or humidity_value, battery_state or battery_percentage),
// scaled by its specifications.
func (c *Client) Read(ctx context.Context, id string) (Reading, error) {
	var ds []struct {
		ID         string   `json:"id"`
		Name       string   `json:"name"`
		Online     bool     `json:"online"`
		Category   string   `json:"category"`
		UpdateTime int64    `json:"update_time"`
		Status     []status `json:"status"`
	}
	if _, err := c.request(ctx, "GET", "/v1.0/m/life/ha/devices/detail", map[string]any{"devIds": id}, &ds, false); err != nil {
		return Reading{ID: id}, err
	}
	if len(ds) == 0 {
		return Reading{ID: id}, fmt.Errorf("no device %s in this Smart Life account", id)
	}
	d := ds[0]
	r := Reading{ID: id, Name: d.Name, Online: d.Online, Category: d.Category, Updated: d.UpdateTime}
	sc := c.scales(ctx, id)
	num := func(s status) (float64, bool) {
		f, err := strconv.ParseFloat(strings.Trim(string(s.Value), `"`), 64)
		if err != nil {
			return 0, false
		}
		scale, known := sc[s.Code]
		if !known && strings.Contains(s.Code, "temp") && math.Abs(f) > 100 { // no specifications: tenths, as these send
			scale = 1
		}
		return f / math.Pow(10, float64(scale)), true
	}
	for _, s := range d.Status {
		switch s.Code {
		case "va_temperature", "temp_current":
			if f, ok := num(s); ok {
				r.Temperature = &f
			}
		case "va_humidity", "humidity_value":
			if f, ok := num(s); ok {
				r.Humidity = &f
			}
		case "battery_state":
			r.Battery = strings.Trim(string(s.Value), `"`)
		case "battery_percentage":
			if f, ok := num(s); ok {
				r.Battery = fmt.Sprintf("%.0f %%", f)
			}
		}
	}
	return r, nil
}

// Line is a reading in words, for her world: "office: 21.4 °C, 48 % humidity, battery high (12 min ago)".
func Line(name string, r Reading, now time.Time) string {
	var parts []string
	if r.Temperature != nil {
		parts = append(parts, fmt.Sprintf("%.1f °C", *r.Temperature))
	}
	if r.Humidity != nil {
		parts = append(parts, fmt.Sprintf("%.0f %% humidity", *r.Humidity))
	}
	if r.Battery != "" {
		parts = append(parts, "battery "+r.Battery)
	}
	if len(parts) == 0 {
		parts = append(parts, "no reading yet")
	}
	s := name + ": " + strings.Join(parts, ", ")
	if r.Updated > 0 {
		s += " (" + ago(now.Sub(time.Unix(r.Updated, 0))) + ")"
	}
	return s
}

func ago(d time.Duration) string {
	switch {
	case d < 2*time.Minute:
		return "just now"
	case d < 2*time.Hour:
		return fmt.Sprintf("%d min ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%d h ago", int(d.Hours()))
	}
	return fmt.Sprintf("%d days ago", int(d.Hours()/24))
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
