package tuya

import (
	"strconv"
	"strings"
	"time"
)

// Host is what Nina gives a plugin (nina-live wasmplug/ABI.md): her HTTP, JSON, crypto, its settings, telling her, QR
// codes, her log. The module's is her imports (cmd/nina-tuya); a test's is internal/native.
type Host interface {
	HTTP(req, out []byte) (status, n int, err error)
	JSON(doc []byte, path string, out []byte) (int, error)
	MD5(in []byte) [16]byte
	HMAC(key, in []byte) [32]byte
	Seal(key, nonce, plain, out []byte) (int, error)
	Open(key, nonce, sealed, out []byte) (int, error)
	Random(out []byte)
	Tell(action string, arg []byte) error
	ConfigGet(out []byte) (int, error)
	ConfigSet(b []byte) error
	QR(text string, out []byte) (int, error)
	Log(line string)
	Now() time.Time
	// Home: a question about her home (rooms, entry ID), its answer's JSON.
	Home(query string, out []byte) (int, error)
}

// buffers made once: an answer from Tuya, a value read from it
var (
	answerBuf [1 << 20]byte
	valueBuf  [256 << 10]byte
	openBuf   [1 << 20]byte
)

// Str is the value at path in doc ("" when missing): a string unquoted, else its JSON.
func Str(h Host, doc []byte, path string) string {
	n, err := h.JSON(doc, path, valueBuf[:])
	if err != nil {
		return ""
	}
	return string(valueBuf[:n])
}

// Count is how many members the array or object at path has (0 when missing).
func Count(h Host, doc []byte, path string) int {
	n, _ := strconv.Atoi(Str(h, doc, path+"#"))
	return n
}

// Int is the number at path (0 when missing).
func Int(h Host, doc []byte, path string) int64 {
	n, _ := strconv.ParseInt(Str(h, doc, path), 10, 64)
	return n
}

// Raw is the value at path as bytes of its own (nil when missing).
func Raw(h Host, doc []byte, path string) []byte {
	n, err := h.JSON(doc, path, valueBuf[:])
	if err != nil {
		return nil
	}
	return append([]byte(nil), valueBuf[:n]...)
}

// Quote appends s as a JSON string.
func Quote(b []byte, s string) []byte {
	const hexd = "0123456789abcdef"
	b = append(b, '"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"' || c == '\\':
			b = append(b, '\\', c)
		case c == '\n':
			b = append(b, '\\', 'n')
		case c == '\t':
			b = append(b, '\\', 't')
		case c == '\r':
			b = append(b, '\\', 'r')
		case c < 0x20:
			b = append(b, '\\', 'u', '0', '0', hexd[c>>4], hexd[c&15])
		default:
			b = append(b, c)
		}
	}
	return append(b, '"')
}

// Escape is s percent-encoded for a URL's query or path (all but RFC 3986's unreserved).
func Escape(s string) string {
	const hexd = "0123456789ABCDEF"
	var b []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~' {
			b = append(b, c)
		} else {
			b = append(b, '%', hexd[c>>4], hexd[c&15])
		}
	}
	return string(b)
}

// Error is Tuya's refusal.
type Error struct {
	Code string
	Msg  string
}

func (e *Error) Error() string { return "Tuya: " + e.Msg + " (code " + e.Code + ")" }

// signIn: the refusal is of the sign-in itself, not of this request: its signature (signed with the refresh token:
// 1004 "sign invalid" is what a sign-in ended elsewhere answers, as Home Assistant's integration reads it) or its
// token (1010 expired, 1011 invalid, 1012 its status).
func (e *Error) signIn() bool {
	return e.Code == "1004" || e.Code == "1010" || e.Code == "1011" || e.Code == "1012"
}

// Unsigned: the account's sign-in no longer works: Tuya refuses its token, or will not renew it. The person signs in
// again (her Settings, Tuya); nothing here cures it.
type Unsigned struct{ Why string }

func (e *Unsigned) Error() string { return e.Why }

// Unreachable: Tuya's cloud gave no answer (the network, or its servers failing). The sign-in may be as good as it
// was; the next reading tries again.
type Unreachable struct{ Why string }

func (e *Unreachable) Error() string { return e.Why }

// NoURL is a network failure's words without the request's URL: Go's and Nina's name it (http: Get "https://…": dial
// tcp …), and a renewal's URL carries the refresh token. What is left is the cause (dial tcp …: no such host).
func NoURL(s string) string {
	if i := strings.LastIndexByte(s, '"'); i >= 0 {
		s = s[i+1:]
	}
	s = strings.TrimSpace(strings.TrimLeft(s, ": "))
	if s == "" || strings.Contains(s, "://") {
		return "no answer"
	}
	return s
}
