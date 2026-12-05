//go:build wasip1

// The tuya plugin as a WASM module (GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared): loaded into Nina's own
// process by nina-live wasmplug (wazero), not run as a process of its own. The plugin is the same code as the
// process's (setup in main.go); only its edges differ:
//
//   - in: Nina hands it a request (nina_serve: its MCP, its card's /ui/* calls) as JSON, and its routes answer it;
//   - out: its HTTP (Tuya's cloud, her panel's /api/do) goes through Nina (the import nina.http), since a module has
//     no sockets; Nina answers a request to her own panel herself, in her process;
//   - time: a module runs only while Nina calls it, so Nina calls nina_tick every second, in which its goroutines
//     (the readings' loop, a sign-in being asked about) run;
//   - its data folder is Nina's mount of its plugin data at /data (WASI), its settings tuya.json as before.
//
// Memory: Nina writes a request into a buffer nina_alloc gave her (the module keeps it until it reads it); an answer
// is the module's last reply, (pointer << 32) | length, valid until Nina's next call.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"runtime"
	"time"
	"unsafe"
)

var (
	mux  http.Handler
	held = map[uint32][]byte{} // buffers given to Nina, until read
	last []byte                // the last reply, until Nina's next call
)

func main() {} // a reactor: Nina calls its exports

func ptr(b []byte) uint32 { return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(b)))) }

func reply(b []byte) uint64 {
	last = b
	if len(b) == 0 {
		return 0
	}
	return uint64(ptr(b))<<32 | uint64(len(b))
}

func take(p, n uint32) []byte {
	b := held[p]
	delete(held, p)
	return b[:n]
}

//go:wasmexport nina_alloc
func ninaAlloc(n uint32) uint32 {
	b := make([]byte, max(n, 1))
	held[ptr(b)] = b
	return ptr(b)
}

// nina_start: the plugin set up (its settings read, its routes, its loop started: it runs in Nina's ticks).
//
//go:wasmexport nina_start
func ninaStart() {
	http.DefaultTransport = hostTransport{}
	_, m, loop := setup()
	mux = m
	go loop()
}

// nina_tick: its goroutines run until none can (a reading under way finishes in this tick: Nina's HTTP is synchronous).
//
//go:wasmexport nina_tick
func ninaTick() {
	time.Sleep(time.Millisecond)
	runtime.Gosched()
}

// wire is a request or an answer as Nina and the module pass them (a body as base64, encoding/json's []byte).
type wire struct {
	Method string      `json:"method,omitempty"`
	URL    string      `json:"url,omitempty"`
	Status int         `json:"status,omitempty"`
	Header http.Header `json:"header,omitempty"`
	Body   []byte      `json:"body,omitempty"`
	Error  string      `json:"error,omitempty"`
}

// nina_serve: one request to its routes (Nina's MCP call, her card's /ui/*), its answer.
//
//go:wasmexport nina_serve
func ninaServe(p, n uint32) uint64 {
	var q wire
	if err := json.Unmarshal(take(p, n), &q); err != nil || mux == nil {
		b, _ := json.Marshal(wire{Status: http.StatusBadRequest, Error: "not a request, or not started"})
		return reply(b)
	}
	r, err := http.NewRequest(q.Method, q.URL, bytes.NewReader(q.Body))
	if err != nil {
		b, _ := json.Marshal(wire{Status: http.StatusBadRequest, Error: err.Error()})
		return reply(b)
	}
	r.Header = q.Header
	w := &recorder{h: http.Header{}, status: http.StatusOK}
	mux.ServeHTTP(w, r)
	b, _ := json.Marshal(wire{Status: w.status, Header: w.h, Body: w.body.Bytes()})
	return reply(b)
}

type recorder struct {
	h      http.Header
	status int
	body   bytes.Buffer
	wrote  bool
}

func (w *recorder) Header() http.Header { return w.h }
func (w *recorder) WriteHeader(s int) {
	if !w.wrote {
		w.status, w.wrote = s, true
	}
}
func (w *recorder) Write(b []byte) (int, error) { w.wrote = true; return w.body.Write(b) }

// Nina's HTTP for the module: the request, then its answer copied into a buffer the module made for it.
//
//go:wasmimport nina http
func hostHTTP(p, n uint32) uint64 // (an id << 32) | the answer's length; Nina keeps it until taken

//go:wasmimport nina take
func hostTake(id, p uint32)

type hostTransport struct{}

func (hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	q := wire{Method: r.Method, URL: r.URL.String(), Header: r.Header}
	if r.Body != nil {
		b, err := io.ReadAll(r.Body)
		r.Body.Close()
		if err != nil {
			return nil, err
		}
		q.Body = b
	}
	b, _ := json.Marshal(q)
	res := hostHTTP(ptr(b), uint32(len(b)))
	runtime.KeepAlive(b)
	id, n := uint32(res>>32), uint32(res)
	a := make([]byte, max(n, 1))
	hostTake(id, ptr(a))
	var w wire
	if err := json.Unmarshal(a[:n], &w); err != nil {
		return nil, err
	}
	if w.Error != "" {
		return nil, errors.New(w.Error)
	}
	return &http.Response{StatusCode: w.Status, Status: http.StatusText(w.Status), Header: w.Header,
		Body: io.NopCloser(bytes.NewReader(w.Body)), ContentLength: int64(len(w.Body)), Request: r,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1}, nil
}
