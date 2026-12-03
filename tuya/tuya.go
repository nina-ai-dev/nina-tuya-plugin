// Package tuya reads Tuya devices through Tuya's cloud API (the OpenAPI of a Tuya IoT cloud project linked to the
// person's Smart Life account): a battery sensor sleeps and talks only to Tuya's cloud, which keeps its last reading
// (pero, 2026-12-03: the TH01Y on its stock firmware said nothing on the LAN in three captures). Requests are signed
// (HMAC-SHA256 over the client id, the token, the time, a nonce and the request); the access token is kept until it
// expires.
package tuya

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Regions are Tuya's data centers by the names the person sees in the IoT platform.
var Regions = map[string]string{
	"eu":  "https://openapi.tuyaeu.com",      // Central Europe
	"weu": "https://openapi-weaz.tuyaeu.com", // Western Europe
	"us":  "https://openapi.tuyaus.com",      // Western America
	"eus": "https://openapi-ueaz.tuyaus.com", // Eastern America
	"cn":  "https://openapi.tuyacn.com",      // China
	"in":  "https://openapi.tuyain.com",      // India
}

// Client is one cloud project's access.
type Client struct {
	ID, Secret string
	Base       string // a Regions value (tests: an httptest server)
	HTTP       *http.Client
	Now        func() time.Time

	mu    sync.Mutex
	token string
	until time.Time
	specs map[string]map[string]int // device → code → its scale (cached)
}

// New is a client for a project in a region (a Regions key, or a URL).
func New(id, secret, region string) (*Client, error) {
	base := Regions[region]
	if base == "" && (strings.HasPrefix(region, "https://") || strings.HasPrefix(region, "http://127.0.0.1:")) { // a URL (tests: a local server)
		base = region
	}
	if base == "" {
		return nil, fmt.Errorf("region %q: one of eu, weu, us, eus, cn, in", region)
	}
	if id == "" || secret == "" {
		return nil, errors.New("the project's Access ID and Access Secret")
	}
	return &Client{ID: id, Secret: secret, Base: base, HTTP: &http.Client{Timeout: 20 * time.Second}, Now: time.Now}, nil
}

// Sign is Tuya's signature: HMAC-SHA256 with the secret over id, token, t, nonce and the request's string to sign
// (method, the body's SHA-256, no signed headers, the path with its query sorted), upper-case hex.
func Sign(id, secret, token, t, nonce, method, pathQuery string, body []byte) string {
	h := sha256.Sum256(body)
	toSign := method + "\n" + hex.EncodeToString(h[:]) + "\n\n" + pathQuery
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(id + token + t + nonce + toSign))
	return strings.ToUpper(hex.EncodeToString(m.Sum(nil)))
}

// sortedQuery: the path with its query keys sorted, as Tuya signs it.
func sortedQuery(p string, q url.Values) string {
	if len(q) == 0 {
		return p
	}
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		for _, v := range q[k] {
			parts = append(parts, k+"="+v)
		}
	}
	return p + "?" + strings.Join(parts, "&")
}

// Error is Tuya's refusal (its code and message).
type Error struct {
	Code int
	Msg  string
}

func (e *Error) Error() string { return fmt.Sprintf("Tuya: %s (code %d)", e.Msg, e.Code) }

func (c *Client) do(ctx context.Context, method, path string, q url.Values, token string, out any) error {
	pq := sortedQuery(path, q)
	t := strconv.FormatInt(c.Now().UnixMilli(), 10)
	nb := make([]byte, 8)
	rand.Read(nb)
	nonce := hex.EncodeToString(nb)
	req, err := http.NewRequestWithContext(ctx, method, c.Base+pq, nil)
	if err != nil {
		return err
	}
	req.Header.Set("client_id", c.ID)
	req.Header.Set("t", t)
	req.Header.Set("nonce", nonce)
	req.Header.Set("sign_method", "HMAC-SHA256")
	req.Header.Set("sign", Sign(c.ID, c.Secret, token, t, nonce, method, pq, nil))
	if token != "" {
		req.Header.Set("access_token", token)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	var r struct {
		Success bool            `json:"success"`
		Code    int             `json:"code"`
		Msg     string          `json:"msg"`
		Result  json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(b, &r); err != nil {
		return fmt.Errorf("Tuya answered %s: %.120s", resp.Status, b)
	}
	if !r.Success {
		return &Error{Code: r.Code, Msg: r.Msg}
	}
	if out != nil {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// accessToken: the project's token, fetched again a minute before it expires, or when Tuya says it is not valid.
func (c *Client) accessToken(ctx context.Context, fresh bool) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !fresh && c.token != "" && c.Now().Before(c.until) {
		return c.token, nil
	}
	var r struct {
		AccessToken string `json:"access_token"`
		ExpireTime  int    `json:"expire_time"`
	}
	if err := c.do(ctx, "GET", "/v1.0/token", url.Values{"grant_type": {"1"}}, "", &r); err != nil {
		return "", err
	}
	c.token, c.until = r.AccessToken, c.Now().Add(time.Duration(max(r.ExpireTime-60, 30))*time.Second)
	return c.token, nil
}

// Check: the project's credentials are taken (a token).
func (c *Client) Check(ctx context.Context) error { _, err := c.accessToken(ctx, true); return err }

func (c *Client) get(ctx context.Context, path string, out any) error {
	tok, err := c.accessToken(ctx, false)
	if err != nil {
		return err
	}
	err = c.do(ctx, "GET", path, nil, tok, out)
	var te *Error
	if errors.As(err, &te) && te.Code == 1010 { // token invalid: once again with a new one
		if tok, err = c.accessToken(ctx, true); err != nil {
			return err
		}
		err = c.do(ctx, "GET", path, nil, tok, out)
	}
	return err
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

// scales: each status code's scale (its value / 10^scale), from the device's specifications (cached).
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
	out := map[string]int{}
	if err := c.get(ctx, "/v1.0/devices/"+url.PathEscape(id)+"/specifications", &r); err != nil {
		return nil // not cached: asked again next time
	}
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

// Read is one device's reading: its online state, its last report, and its temperature, humidity and battery
// whatever codes its category uses (va_temperature or temp_current, va_humidity or humidity_value, battery_state or
// battery_percentage), scaled by its specifications.
func (c *Client) Read(ctx context.Context, id string) (Reading, error) {
	var d struct {
		Name       string   `json:"name"`
		Online     bool     `json:"online"`
		Category   string   `json:"category"`
		UpdateTime int64    `json:"update_time"`
		Status     []status `json:"status"`
	}
	if err := c.get(ctx, "/v1.0/devices/"+url.PathEscape(id), &d); err != nil {
		return Reading{ID: id}, err
	}
	r := Reading{ID: id, Name: d.Name, Online: d.Online, Category: d.Category, Updated: d.UpdateTime}
	sc := c.scales(ctx, id)
	num := func(s status) (float64, bool) {
		f, err := strconv.ParseFloat(strings.Trim(string(s.Value), `"`), 64)
		if err != nil {
			return 0, false
		}
		scale, known := sc[s.Code]
		if !known && strings.Contains(s.Code, "temp") && math.Abs(f) > 100 { // no specifications: tenths, as these sensors send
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
