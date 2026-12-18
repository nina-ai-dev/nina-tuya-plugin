// Package tuya reads the person's Tuya devices through Tuya's Device Sharing API: the person's Smart Life account,
// signed in once by its user code and a QR code scanned in the Smart Life app, with no Tuya developer project (the
// way Home Assistant's Tuya integration signs in; Tuya's MIT-licensed tuya-device-sharing-sdk, ported here: the
// sign-in, the signed and encrypted requests, the token's renewal, a device's details and specifications). A battery
// sensor sleeps and talks only to Tuya's cloud, which keeps its last reading (pero, 2026-12-03: the TH01Y said
// nothing on the LAN in three captures).
//
// On Nina's plugin contract (nina-live wasmplug/ABI.md): its HTTP, JSON and crypto are hers (Host), so the module
// carries none of Go's frameworks; what is here is Tuya's protocol, in strings.
//
// The app identity is Home Assistant's (ClientID, Schema): the person's own account through it. A Nina published to
// others needs an identity of her own from Tuya.
package tuya

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"
)

const (
	ClientID = "HA_3y9q4ak7g4ephrvke" // Home Assistant's Tuya app identity (its tuya integration's const.py)
	Schema   = "haauthorize"
	LoginURL = "https://apigw.iotbing.com"
)

// Token is a signed-in account: what the sign-in gives, kept (its settings) and renewed.
type Token struct {
	UserCode     string
	Endpoint     string // the account's API (https://apigw.tuyaeu.com)
	TerminalID   string // this sign-in's
	UID          string
	AccessToken  string
	RefreshToken string
	ExpireMS     int64 // when the access token expires (unix ms)
	Username     string
}

// AppendJSON writes the token as JSON (its settings).
func (t Token) AppendJSON(b []byte) []byte {
	b = append(b, `{"user_code":`...)
	b = Quote(b, t.UserCode)
	b = append(b, `,"endpoint":`...)
	b = Quote(b, t.Endpoint)
	b = append(b, `,"terminal_id":`...)
	b = Quote(b, t.TerminalID)
	b = append(b, `,"uid":`...)
	b = Quote(b, t.UID)
	b = append(b, `,"access_token":`...)
	b = Quote(b, t.AccessToken)
	b = append(b, `,"refresh_token":`...)
	b = Quote(b, t.RefreshToken)
	b = append(b, `,"expire_ms":`...)
	b = strconv.AppendInt(b, t.ExpireMS, 10)
	b = append(b, `,"username":`...)
	b = Quote(b, t.Username)
	return append(b, '}')
}

// TokenAt reads a token written by AppendJSON at path in doc (nil: none).
func TokenAt(h Host, doc []byte, path string) *Token {
	if Str(h, doc, path+".access_token") == "" {
		return nil
	}
	s := func(k string) string { return Str(h, doc, path+"."+k) }
	return &Token{UserCode: s("user_code"), Endpoint: s("endpoint"), TerminalID: s("terminal_id"), UID: s("uid"),
		AccessToken: s("access_token"), RefreshToken: s("refresh_token"), ExpireMS: Int(h, doc, path+".expire_ms"),
		Username: s("username")}
}

// call is one HTTP request through Nina: the answer's status and body (in answerBuf, until the next call).
func call(h Host, method, url string, headers ...string) (int, []byte, error) {
	return callBody(h, method, url, "", headers...)
}

// callBody is call with a body.
func callBody(h Host, method, url, body string, headers ...string) (int, []byte, error) {
	req := make([]byte, 0, 512+len(body))
	req = append(append(append(req, method...), ' '), url...)
	req = append(req, '\n')
	for i := 0; i+1 < len(headers); i += 2 {
		req = append(append(append(append(req, headers[i]...), ": "...), headers[i+1]...), '\n')
	}
	req = append(append(req, '\n'), body...)
	status, n, err := h.HTTP(req, answerBuf[:])
	if err != nil {
		return 0, nil, err
	}
	return status, answerBuf[:n], nil
}

// QR starts a sign-in for a Smart Life user code (the app: Me → ⚙ → Account and Security → User Code): the code to
// show as a QR (QRContent) and to poll with Login.
func QR(h Host, base, userCode string) (string, error) {
	_, b, err := call(h, "POST", base+"/v1.0/m/life/home-assistant/qrcode/tokens?clientid="+ClientID+"&usercode="+
		Escape(userCode)+"&schema="+Schema)
	if err != nil {
		return "", err
	}
	qr := Str(h, b, "result.qrcode")
	if Str(h, b, "success") != "true" || qr == "" {
		msg := Str(h, b, "msg")
		if msg == "" {
			msg = "no QR code for that user code"
		}
		return "", &Error{Str(h, b, "code"), msg}
	}
	return qr, nil
}

// QRContent is what the QR code says: the Smart Life app's sign-in.
func QRContent(qrcode string) string { return "tuyaSmart--qrLogin?token=" + qrcode }

// Login asks whether the QR code was scanned and the sign-in confirmed in the app: the token when it was, nil while not.
func Login(h Host, base, qrcode, userCode string) (*Token, error) {
	_, b, err := call(h, "GET", base+"/v1.0/m/life/home-assistant/qrcode/tokens/"+Escape(qrcode)+"?clientid="+
		ClientID+"&usercode="+Escape(userCode))
	if err != nil {
		return nil, err
	}
	if Str(h, b, "success") != "true" || Str(h, b, "result.access_token") == "" {
		return nil, nil // not scanned yet (Tuya says so as a failure)
	}
	r := func(k string) string { return Str(h, b, "result."+k) }
	return &Token{UserCode: userCode, Endpoint: r("endpoint"), TerminalID: r("terminal_id"), UID: r("uid"),
		AccessToken: r("access_token"), RefreshToken: r("refresh_token"),
		ExpireMS: Int(h, b, "t") + Int(h, b, "result.expire_time")*1000, Username: r("username")}, nil
}

// Client is a signed-in account's API.
type Client struct {
	H     Host
	Saved func(Token) // a renewed token, to keep
	// Sent: a command the cloud took (its data points and values, as sent): the state kept follows it, so the next
	// command reads the light's mode as it is now, not as last read (2026-12-18: a white's colour temperature, then a
	// brightness, went to the colour's value: the mode kept was still colour, and the light went back to its colour)
	Sent func(id string, codeValues []string)

	tok   Token
	specs map[string]map[string]Spec // device → data point → its type and range (things.go)
}

// New is a client for a signed-in account.
func New(h Host, t Token) *Client { return &Client{H: h, tok: t} }

// Token is the account's token now.
func (c *Client) Token() Token { return c.tok }

// RequestSecret is a request's AES key and signing key: hashKey = md5hex(rid + refresh token); secret = the first 16
// hex characters of HMAC-SHA256(rid, hashKey) (no session id).
func RequestSecret(h Host, rid, refresh string) (secret, hashKey string) {
	m := h.MD5([]byte(rid + refresh))
	hashKey = hexs(m[:])
	s := h.HMAC([]byte(rid), []byte(hashKey))
	return hexs(s[:])[:16], hashKey
}

// SignRequest: HMAC-SHA256(hashKey) over the headers that are set ("X-appKey=…||X-requestId=…||X-time=…||X-token=…"),
// then the encrypted query and body. headers: name, value, … in that order.
func SignRequest(h Host, hashKey string, headers []string, query, body string) string {
	var parts []string
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i+1] != "" {
			parts = append(parts, headers[i]+"="+headers[i+1])
		}
	}
	s := h.HMAC([]byte(hashKey), []byte(strings.Join(parts, "||")+query+body))
	return hexs(s[:])
}

const nonceChars = "ABCDEFGHJKMNPQRSTWXYZabcdefhijkmnprstwxyz2345678"

// Encrypt: AES-GCM with the request's secret and a 12-character nonce; base64(nonce) + base64(ciphertext and tag).
func Encrypt(h Host, plain []byte, secret string) (string, error) {
	var nonce, r [12]byte
	for i := 0; i < len(nonce); {
		h.Random(r[:])
		for _, x := range r {
			if i < len(nonce) && int(x) < 256/len(nonceChars)*len(nonceChars) { // uniform: the rest is rejected
				nonce[i] = nonceChars[int(x)%len(nonceChars)]
				i++
			}
		}
	}
	n, err := h.Seal([]byte(secret), nonce[:], plain, openBuf[:])
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(nonce[:]) + base64.StdEncoding.EncodeToString(openBuf[:n]), nil
}

// Decrypt is a result: base64 of the nonce (12 bytes) and the ciphertext with its tag.
func Decrypt(h Host, data, secret string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil || len(b) < 12+16 {
		return nil, errors.New("Tuya's result is not what it encrypts")
	}
	n, err := h.Open([]byte(secret), b[:12], b[12:], openBuf[:])
	if err != nil {
		return nil, err
	}
	return append([]byte(nil), openBuf[:n]...), nil
}

// hexs is b in lowercase hex (encoding/hex would bring fmt, reflect and os into the module).
func hexs(b []byte) string {
	const d = "0123456789abcdef"
	o := make([]byte, 2*len(b))
	for i, c := range b {
		o[2*i], o[2*i+1] = d[c>>4], d[c&15]
	}
	return string(o)
}

func uuid4(h Host) string {
	var b [16]byte
	h.Random(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	x := hexs(b[:])
	return x[:8] + "-" + x[8:12] + "-" + x[12:16] + "-" + x[16:20] + "-" + x[20:]
}

// request is one signed, encrypted call: its result (decrypted JSON) and the answer's time (ms). params: name, value,
// … (strings).
func (c *Client) request(method, path string, params []string, renewing bool) (result []byte, t int64, err error) {
	return c.send(method, path, params, nil, renewing)
}

// requestBody is a request with a JSON body (sealed as its query is: {"encdata": …}).
func (c *Client) requestBody(method, path string, params []string, body []byte) ([]byte, int64, error) {
	return c.send(method, path, params, body, false)
}

func (c *Client) send(method, path string, params []string, body []byte, renewing bool) (result []byte, t int64, err error) {
	if renewing {
		return c.once(method, path, params, body)
	}
	if err := c.renew(false); err != nil {
		return nil, 0, err
	}
	result, t, err = c.once(method, path, params, body)
	if _, refused := err.(*Unsigned); refused {
		// its access token refused before its time (her clock, or Tuya ended it early): renewed once and asked again.
		// A sign-in that is over fails its renewal too, and that is the answer
		if err := c.renew(true); err != nil {
			return nil, t, err
		}
		return c.once(method, path, params, body)
	}
	return result, t, err
}

// once is one signed, encrypted request with the token as it is.
func (c *Client) once(method, path string, params []string, body []byte) (result []byte, t int64, err error) {
	h, tok := c.H, c.tok
	rid := uuid4(h)
	secret, hashKey := RequestSecret(h, rid, tok.RefreshToken)
	u := strings.TrimRight(tok.Endpoint, "/") + path
	query := ""
	if len(params) > 0 {
		p := []byte{'{'}
		for i := 0; i+1 < len(params); i += 2 {
			if i > 0 {
				p = append(p, ',')
			}
			p = append(Quote(p, params[i]), ':')
			p = Quote(p, params[i+1])
		}
		enc, err := Encrypt(h, append(p, '}'), secret)
		if err != nil {
			return nil, 0, err
		}
		query = enc
		u += "?encdata=" + Escape(enc)
	}
	sealed, payload := "", ""
	if len(body) > 0 {
		enc, err := Encrypt(h, body, secret)
		if err != nil {
			return nil, 0, err
		}
		sealed, payload = enc, string(Quote([]byte(`{"encdata":`), enc))+"}"
	}
	hs := []string{"X-appKey", ClientID, "X-requestId", rid, "X-sid", "", "X-time",
		strconv.FormatInt(h.Now().UnixMilli(), 10), "X-token", tok.AccessToken}
	hs = append(hs, "X-sign", SignRequest(h, hashKey, hs, query, sealed))
	var set []string
	for i := 0; i+1 < len(hs); i += 2 {
		if hs[i+1] != "" {
			set = append(set, hs[i], hs[i+1])
		}
	}
	if payload != "" {
		set = append(set, "Content-Type", "application/json")
	}
	status, b, err := callBody(h, method, u, payload, set...)
	if err != nil {
		return nil, 0, &Unreachable{"Tuya's cloud could not be reached (" + NoURL(err.Error()) + ")"}
	}
	switch {
	case status == 401 || status == 403:
		return nil, 0, &Unsigned{"Tuya refused its sign-in (" + strconv.Itoa(status) + ")"}
	case status >= 500:
		return nil, 0, &Unreachable{"Tuya's cloud is failing (" + strconv.Itoa(status) + ")"}
	case status != 200:
		return nil, 0, errors.New("Tuya: " + strconv.Itoa(status) + " " + clip(string(b), 120))
	}
	if Str(h, b, "success") == "" {
		return nil, 0, errors.New("Tuya answered " + clip(string(b), 120))
	}
	t = Int(h, b, "t")
	if Str(h, b, "success") != "true" {
		e := &Error{Str(h, b, "code"), Str(h, b, "msg")}
		if e.signIn() {
			return nil, t, &Unsigned{"Tuya refused its sign-in: " + e.Msg + " (code " + e.Code + ")"}
		}
		return nil, t, e
	}
	res := Raw(h, b, "result")
	if len(res) == 0 || string(res) == "null" {
		return nil, t, nil
	}
	if res[0] == '{' || res[0] == '[' { // not encrypted
		return res, t, nil
	}
	p, err := Decrypt(h, string(res), secret)
	return p, t, err
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// renew: the access token renewed a minute before it expires (its refresh token: GET /v1.0/m/token/<refresh>), or
// now when forced. A renewal Tuya refuses is a sign-in that is over (Unsigned: the person signs in again); one that
// got no answer is Tuya's cloud out of reach (Unreachable: the sign-in may be as good as it was).
func (c *Client) renew(force bool) error {
	if !force && c.tok.ExpireMS-60_000 > c.H.Now().UnixMilli() {
		return nil
	}
	r, t, err := c.request("GET", "/v1.0/m/token/"+Escape(c.tok.RefreshToken), nil, true)
	switch e := err.(type) {
	case nil:
	case *Unreachable:
		return &Unreachable{"its sign-in could not be renewed: " + e.Why}
	case *Unsigned:
		return e // Tuya's own words for it
	default:
		return &Unsigned{"its sign-in could not be renewed (sign in again): " + err.Error()}
	}
	at := Str(c.H, r, "accessToken")
	if at == "" {
		return &Unsigned{"its sign-in could not be renewed (sign in again)"}
	}
	if t == 0 {
		t = c.H.Now().UnixMilli()
	}
	c.tok.AccessToken, c.tok.RefreshToken, c.tok.ExpireMS = at, Str(c.H, r, "refreshToken"), t+Int(c.H, r, "expireTime")*1000
	if uid := Str(c.H, r, "uid"); uid != "" {
		c.tok.UID = uid
	}
	if c.Saved != nil {
		c.Saved(c.tok)
	}
	return nil
}

// Device is one of the account's devices, as its homes list them.
type Device struct {
	ID       string
	Name     string
	Category string
	Online   bool
}

// Devices are the account's devices, in all its homes (the card offers the sensors among them).
func (c *Client) Devices() ([]Device, error) {
	homes, _, err := c.request("GET", "/v1.0/m/life/users/homes", nil, false)
	if err != nil {
		return nil, err
	}
	var owners []string
	for i, n := 0, Count(c.H, homes, ""); i < n; i++ {
		owners = append(owners, Str(c.H, homes, strconv.Itoa(i)+".ownerId"))
	}
	var out []Device
	for _, o := range owners {
		ds, _, err := c.request("GET", "/v1.0/m/life/ha/home/devices", []string{"homeId", o}, false)
		if err != nil {
			return out, err
		}
		for i, n := 0, Count(c.H, ds, ""); i < n; i++ {
			at := strconv.Itoa(i) + "."
			out = append(out, Device{ID: Str(c.H, ds, at+"id"), Name: Str(c.H, ds, at+"name"),
				Category: Str(c.H, ds, at+"category"), Online: Str(c.H, ds, at+"online") == "true"})
		}
	}
	return out, nil
}

// Reading is a sensor now, as Tuya's cloud last heard it.
type Reading struct {
	ID          string
	Name        string // Tuya's name for it (the person's own name is the config's)
	Online      bool
	Category    string
	Temperature *float64 // °C
	Humidity    *float64 // %
	Battery     string   // high | middle | low, or "NN %"
	Updated     int64    // unix seconds: its last report
}

// AppendJSON writes the reading as her card reads it.
func (r Reading) AppendJSON(b []byte) []byte {
	b = append(b, `{"id":`...)
	b = Quote(b, r.ID)
	b = append(b, `,"name":`...)
	b = Quote(b, r.Name)
	b = append(b, `,"online":`...)
	b = strconv.AppendBool(b, r.Online)
	b = append(b, `,"category":`...)
	b = Quote(b, r.Category)
	if r.Temperature != nil {
		b = strconv.AppendFloat(append(b, `,"temperature":`...), *r.Temperature, 'f', -1, 64)
	}
	if r.Humidity != nil {
		b = strconv.AppendFloat(append(b, `,"humidity":`...), *r.Humidity, 'f', -1, 64)
	}
	if r.Battery != "" {
		b = Quote(append(b, `,"battery":`...), r.Battery)
	}
	if r.Updated > 0 {
		b = strconv.AppendInt(append(b, `,"updated":`...), r.Updated, 10)
	}
	return append(b, '}')
}

// Read is one device's reading: online, and its temperature, humidity and battery (its entities by Home Assistant's
// table, scaled by its specifications).
func (c *Client) Read(id string) (Reading, error) {
	ts, err := c.Things([]string{id})
	if err != nil {
		return Reading{ID: id}, err
	}
	if len(ts) == 0 {
		return Reading{ID: id}, errors.New("no device " + id + " in this Smart Life account")
	}
	return ts[0].Reading(), nil
}

// Line is a reading in words, for her world: "office: 21.4 °C, 48 % humidity, battery high (12 min ago)".
func Line(name string, r Reading, now time.Time) string {
	var parts []string
	if r.Temperature != nil {
		parts = append(parts, strconv.FormatFloat(*r.Temperature, 'f', 1, 64)+" °C")
	}
	if r.Humidity != nil {
		parts = append(parts, strconv.FormatFloat(*r.Humidity, 'f', 0, 64)+" % humidity")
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
		return strconv.Itoa(int(d.Minutes())) + " min ago"
	case d < 48*time.Hour:
		return strconv.Itoa(int(d.Hours())) + " h ago"
	}
	return strconv.Itoa(int(d.Hours()/24)) + " days ago"
}
