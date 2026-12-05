// Package native is Nina's facilities in Go for tests outside a module (the module's are her imports): HTTP, JSON by
// path, crypto, its settings in memory, what it tells her recorded, QR codes as a marker, a clock that can be set.
// Imported by tests only, so none of it is in the module.
package native

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Host is a test's Nina.
type Host struct {
	mu     sync.Mutex
	Config []byte
	Told   []string // "action arg"
	Logged []string
	Clock  time.Time // zero: time.Now
	Rooms  string    // her home's rooms, as the home facility answers "rooms" ("": she says none)
}

func (h *Host) HTTP(req, out []byte) (int, int, error) {
	head, body, _ := bytes.Cut(req, []byte("\n\n"))
	lines := strings.Split(string(head), "\n")
	method, url, _ := strings.Cut(lines[0], " ")
	r, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		return 0, 0, err
	}
	for _, l := range lines[1:] {
		if k, v, ok := strings.Cut(l, ":"); ok {
			r.Header.Set(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if len(b) > len(out) {
		return 0, 0, errors.New("needs " + strconv.Itoa(len(b)) + " bytes")
	}
	return resp.StatusCode, copy(out, b), nil
}

// JSON: the value at path (a string unquoted, else its JSON; path# a count), as Nina's facility.
func (h *Host) JSON(doc []byte, path string, out []byte) (int, error) {
	d := json.NewDecoder(bytes.NewReader(doc))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return 0, err
	}
	count := strings.HasSuffix(path, "#")
	path = strings.TrimSuffix(strings.TrimSuffix(path, "#"), ".")
	if path != "" {
		for _, seg := range strings.Split(path, ".") {
			switch x := v.(type) {
			case map[string]any:
				var ok bool
				if v, ok = x[seg]; !ok {
					return 0, errors.New("json: no such value")
				}
			case []any:
				i, err := strconv.Atoi(seg)
				if err != nil || i < 0 || i >= len(x) {
					return 0, errors.New("json: no such value")
				}
				v = x[i]
			default:
				return 0, errors.New("json: no such value")
			}
		}
	}
	var b []byte
	switch x := v.(type) {
	case string:
		if count {
			return 0, errors.New("json: not an array or object")
		}
		b = []byte(x)
	case map[string]any:
		if count {
			b = []byte(strconv.Itoa(len(x)))
		}
	case []any:
		if count {
			b = []byte(strconv.Itoa(len(x)))
		}
	}
	if b == nil {
		if count {
			return 0, errors.New("json: not an array or object")
		}
		b, _ = json.Marshal(v)
	}
	if len(b) > len(out) {
		return 0, errors.New("json: its buffer is too small")
	}
	return copy(out, b), nil
}

func (h *Host) MD5(in []byte) [16]byte { return md5.Sum(in) }

func (h *Host) HMAC(key, in []byte) [32]byte {
	m := hmac.New(sha256.New, key)
	m.Write(in)
	var s [32]byte
	copy(s[:], m.Sum(nil))
	return s
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func (h *Host) Seal(key, nonce, plain, out []byte) (int, error) {
	g, err := gcm(key)
	if err != nil {
		return 0, err
	}
	return copy(out, g.Seal(nil, nonce, plain, nil)), nil
}

func (h *Host) Open(key, nonce, sealed, out []byte) (int, error) {
	g, err := gcm(key)
	if err != nil {
		return 0, err
	}
	b, err := g.Open(nil, nonce, sealed, nil)
	if err != nil {
		return 0, err
	}
	return copy(out, b), nil
}

func (h *Host) Random(out []byte) { rand.Read(out) }

func (h *Host) Tell(action string, arg []byte) error {
	if !json.Valid(arg) {
		return errors.New(action + ": its arg is not JSON")
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.Told = append(h.Told, action+" "+string(arg))
	return nil
}

// Told returns what it told her, and forgets it.
func (h *Host) TakeTold() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	t := h.Told
	h.Told = nil
	return t
}

func (h *Host) ConfigGet(out []byte) (int, error) { return copy(out, h.Config), nil }

func (h *Host) ConfigSet(b []byte) error {
	if !json.Valid(b) {
		return errors.New("its settings are not JSON")
	}
	h.Config = append([]byte(nil), b...)
	return nil
}

func (h *Host) QR(text string, out []byte) (int, error) {
	return copy(out, "data:image/png;base64,QR("+text+")"), nil
}

func (h *Host) Home(q string, out []byte) (int, error) {
	if q != "rooms" || h.Rooms == "" {
		return 0, errors.New("home: nobody to ask")
	}
	return copy(out, h.Rooms), nil
}

func (h *Host) Log(line string) { h.Logged = append(h.Logged, line) }

func (h *Host) Now() time.Time {
	if h.Clock.IsZero() {
		return time.Now()
	}
	return h.Clock
}
