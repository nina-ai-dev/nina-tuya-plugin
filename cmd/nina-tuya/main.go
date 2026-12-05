//go:build wasip1

// nina-tuya: the tuya plugin as a WASM module on Nina's contract (nina-live wasmplug/ABI.md), loaded into her own
// process (GOOS=wasip1 GOARCH=wasm go build -buildmode=c-shared). This file is the edge: her facilities (imports,
// module "nina") as the plugin's Host, and its exports over buffers made once, so a call between them allocates
// nothing here. The plugin itself is package plugin, the protocol package tuya.
package main

import (
	"errors"
	"runtime"
	"strconv"
	"time"
	"unsafe"

	"github.com/nina-ai-dev/nina-tuya-plugin/plugin"
)

func main() {} // a reactor: Nina calls its exports

var (
	in  [256 << 10]byte // Nina writes a request here (nina_in)
	out [512 << 10]byte // an answer
	why [4 << 10]byte   // a facility's reason
	p   = &plugin.Plugin{H: host{}}
)

func ptr(b []byte) uint32 {
	if cap(b) == 0 {
		return 0
	}
	return uint32(uintptr(unsafe.Pointer(unsafe.SliceData(b[:1]))))
}

func sptr(s string) uint32 { return uint32(uintptr(unsafe.Pointer(unsafe.StringData(s)))) }

func answer(b []byte) uint64 { return uint64(ptr(out[:]))<<32 | uint64(copy(out[:], b)) }

func fail(reason string) uint64 {
	return 1<<63 | uint64(ptr(out[:]))<<32 | uint64(copy(out[:], reason))
}

//go:wasmexport nina_in
func ninaIn(n uint32) uint32 {
	if int(n) > len(in) {
		return 0
	}
	return ptr(in[:])
}

//go:wasmexport nina_start
func ninaStart() uint64 {
	if err := p.Start(); err != nil {
		return fail("its settings: " + err.Error())
	}
	return answer(nil)
}

//go:wasmexport nina_tick
func ninaTick(now int64) { p.Tick(time.UnixMilli(now)) }

//go:wasmexport nina_tool
func ninaTool(nlen, alen uint32) uint64 {
	s, err := p.Tool(string(in[:nlen]), in[nlen:nlen+alen])
	if err != nil {
		return fail(err.Error())
	}
	return answer(unsafe.Slice(unsafe.StringData(s), len(s)))
}

//go:wasmexport nina_ui
func ninaUI(n uint32) uint64 {
	req := in[:n]
	line := req
	for i, c := range req {
		if c == '\n' {
			line, req = req[:i], req[i+1:]
			break
		}
	}
	method, path := line, line[:0]
	for i, c := range line {
		if c == ' ' {
			method, path = line[:i], line[i+1:]
			break
		}
	}
	code, body := p.UI(string(method), string(path), req)
	o := strconv.AppendInt(out[:0], int64(code), 10)
	o = append(o, '\n')
	if len(o)+len(body) > len(out) {
		return fail("its answer is larger than its buffer")
	}
	o = append(o, body...)
	return uint64(ptr(out[:]))<<32 | uint64(len(o))
}

// Nina's facilities.

//go:wasmimport nina http
func hostHTTP(reqP, reqN, outP, outCap uint32) int64

//go:wasmimport nina json
func hostJSON(docP, docN, pathP, pathN, outP, outCap uint32) int32

//go:wasmimport nina config_get
func hostConfigGet(outP, outCap uint32) int32

//go:wasmimport nina config_set
func hostConfigSet(p, n uint32) int32

//go:wasmimport nina tell
func hostTell(actP, actN, argP, argN, outP, outCap uint32) int32

//go:wasmimport nina md5
func hostMD5(inP, inN, outP uint32)

//go:wasmimport nina hmac_sha256
func hostHMAC(keyP, keyN, inP, inN, outP uint32)

//go:wasmimport nina aes_gcm_seal
func hostSeal(keyP, keyN, nonceP, nonceN, inP, inN, outP, outCap uint32) int32

//go:wasmimport nina aes_gcm_open
func hostOpen(keyP, keyN, nonceP, nonceN, inP, inN, outP, outCap uint32) int32

//go:wasmimport nina random
func hostRandom(outP, n uint32)

//go:wasmimport nina qr
func hostQR(p, n, outP, outCap uint32) int32

//go:wasmimport nina log
func hostLog(p, n uint32)

//go:wasmimport nina home
func hostHome(qP, qN, outP, outCap uint32) int32

type host struct{}

func n32(b []byte) uint32 { return uint32(len(b)) }

// result is a facility's length, or its reason (in the buffer it wrote into) as an error.
func result(n int32, buf []byte) (int, error) {
	if n < 0 {
		return 0, errors.New(string(buf[:min(int(-n), len(buf))]))
	}
	return int(n), nil
}

func (host) HTTP(req, o []byte) (int, int, error) {
	r := hostHTTP(ptr(req), n32(req), ptr(o), n32(o))
	runtime.KeepAlive(req)
	if r < 0 {
		_, err := result(int32(r), o)
		return 0, 0, err
	}
	return int(r >> 32), int(uint32(r)), nil
}

func (host) JSON(doc []byte, path string, o []byte) (int, error) {
	n := hostJSON(ptr(doc), n32(doc), sptr(path), uint32(len(path)), ptr(o), n32(o))
	runtime.KeepAlive(doc)
	runtime.KeepAlive(path)
	return result(n, o)
}

func (host) MD5(b []byte) (s [16]byte) {
	hostMD5(ptr(b), n32(b), ptr(s[:]))
	return
}

func (host) HMAC(key, b []byte) (s [32]byte) {
	hostHMAC(ptr(key), n32(key), ptr(b), n32(b), ptr(s[:]))
	return
}

func (host) Seal(key, nonce, plain, o []byte) (int, error) {
	return result(hostSeal(ptr(key), n32(key), ptr(nonce), n32(nonce), ptr(plain), n32(plain), ptr(o), n32(o)), o)
}

func (host) Open(key, nonce, sealed, o []byte) (int, error) {
	return result(hostOpen(ptr(key), n32(key), ptr(nonce), n32(nonce), ptr(sealed), n32(sealed), ptr(o), n32(o)), o)
}

func (host) Random(o []byte) { hostRandom(ptr(o), n32(o)) }

func (host) Tell(action string, arg []byte) error {
	_, err := result(hostTell(sptr(action), uint32(len(action)), ptr(arg), n32(arg), ptr(why[:]), n32(why[:])), why[:])
	return err
}

func (host) ConfigGet(o []byte) (int, error) { return result(hostConfigGet(ptr(o), n32(o)), o) }

func (host) ConfigSet(b []byte) error {
	if hostConfigSet(ptr(b), n32(b)) != 0 {
		return errors.New("its settings were not kept (her log says why)")
	}
	return nil
}

func (host) QR(text string, o []byte) (int, error) {
	return result(hostQR(sptr(text), uint32(len(text)), ptr(o), n32(o)), o)
}

func (host) Log(line string) { hostLog(sptr(line), uint32(len(line))) }

func (host) Now() time.Time { return time.Now() }

func (host) Home(q string, o []byte) (int, error) {
	return result(hostHome(sptr(q), uint32(len(q)), ptr(o), n32(o)), o)
}
