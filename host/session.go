package main

/*
#cgo CXXFLAGS: -O3 -std=c++17
#cgo LDFLAGS: -L${SRCDIR}/third_party/openh264 -lopenh264 -lgdiplus -lgdi32 -lole32 -loleaut32 -loleacc -luuid -luser32 -lshell32 -ladvapi32 -static
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"image"
	"image/jpeg"
	"log"
	"os/exec"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf16"
	"unsafe"
)

const chunkSize = 32000

type Monitor struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	W       int  `json:"w"`
	H       int  `json:"h"`
	Primary bool `json:"primary"`
}

type viewSettings struct {
	Codec  string `json:"codec"` // "h264" oppure "jpeg"
	MaxW   int    `json:"maxw"`
	MaxH   int    `json:"maxh"`
	FPS    int    `json:"fps"`
	Kbps   int    `json:"kbps"`
	Audio  bool   `json:"audio"`
	Mon    int    `json:"mon"` // -1 = tutti
	Device string `json:"device"`
	Cursor bool   `json:"cursor"` // il puntatore lo disegna il telefono
	Dev    string `json:"dev"`    // sempre lo stesso per ogni telefono
	Up     string `json:"up"`     // identifica la sessione quando cambia strada
}

type inMsg struct {
	T    string        `json:"t"`
	View *viewSettings `json:"view"`
	X    float64       `json:"x"`
	Y    float64       `json:"y"`
	B    int           `json:"b"`
	D    int           `json:"d"`
	VK   int           `json:"vk"`
	Ch   string        `json:"ch"`
	Mods []int         `json:"mods"`
	Text string        `json:"text"`
	Name string        `json:"name"`
	Path string        `json:"path"`
	ID   uint32        `json:"id"`
	Size int64         `json:"size"`
	N    float64       `json:"n"`
}

type Session struct {
	eng    *Engine
	tr     Transport
	sec    *SecureConn
	txMu   sync.Mutex
	done   chan struct{}
	once   sync.Once
	Device string // modello
	Name   string // nome mostrato, senza doppioni
	Dev    string // identificativo del telefono, dalla 1.3
	Up     string
	id     int
	Since  time.Time

	mu       sync.Mutex
	view     viewSettings
	viewGen  int
	mons     []Monitor
	inflight map[uint32]time.Time
	minRTT   time.Duration
	kbps     int
	lastDrop time.Time
	lastAck  time.Time
	needKey  atomic.Bool
	nudging  atomic.Bool
	wake     chan struct{} // un comando e' arrivato: guarda subito lo schermo
	hotUntil atomic.Int64  // fino a quando guardare senza pause
	grabMs   atomic.Int64  // tempi medi in centesimi di ms, mostrati nelle Opzioni
	encMs    atomic.Int64
	typed    chan struct{} // un tasto e' stato premuto: serve la posizione del testo
	typedAt  atomic.Int64
	ptrY     int
	hooked   bool
	farN     int
	farKey   int64
	lineY    int          // riga in cui si scrive; usato solo da videoLoop
	caretAt  atomic.Int64 // ultima posizione data da Windows
	paused   atomic.Bool  // app in secondo piano: niente video
	lastPing atomic.Int64
	input    chan inMsg
	clipSeq  atomic.Uint32
	files    *fileHub
}

// runSession esegue handshake e sessione; ritorna quando il collegamento finisce.
func runSession(e *Engine, tr Transport, auth []byte) {
	defer tr.Close()
	var first []byte
	select {
	case first = <-tr.Recv():
	case <-time.After(15 * time.Second):
		return
	case <-tr.Done():
		return
	}
	sec, reply, err := serverHandshake(auth, first)
	if err != nil {
		log.Print("accesso rifiutato: ", err)
		time.Sleep(time.Second)
		return
	}
	if tr.Send(reply) != nil {
		return
	}
	s := &Session{eng: e, tr: tr, sec: sec, done: make(chan struct{}), Since: time.Now(), kbps: 3000,
		inflight: map[uint32]time.Time{}, minRTT: time.Second, input: make(chan inMsg, 1024), typed: make(chan struct{}, 1), wake: make(chan struct{}, 1),
		view: viewSettings{Codec: "jpeg", MaxW: 1920, MaxH: 1920, FPS: 30, Kbps: 6000}}
	s.files = newFileHub(s)
	s.lastPing.Store(time.Now().UnixMilli())
	started := false
	defer s.Close()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case b := <-tr.Recv():
			m, ok, err := sec.open(b)
			if err != nil {
				log.Print("dati non validi: ", err)
				return
			}
			if !ok || len(m) == 0 {
				continue
			}
			// Il primo messaggio decifrato prova che chi parla conosce la password.
			if !started {
				var h inMsg
				if m[0] != 'J' || json.Unmarshal(m[1:], &h) != nil || h.T != "view" || h.View == nil {
					return
				}
				started = true
				s.Device = clip(h.View.Device, 40)
				if s.Device == "" {
					s.Device = "Telefono"
				}
				s.Name, s.Up, s.Dev = s.Device, clip(h.View.Up, 64), clip(h.View.Dev, 64)
				s.setView(*h.View)
				if !e.confirm(s) {
					return
				}
				s.lastPing.Store(time.Now().UnixMilli())
				if !e.adopt(s) {
					return
				}
				defer e.release(s)
				s.start()
				e.sharePeers()
				continue
			}
			s.handle(m)
		case <-tr.Done():
			return
		case <-s.done:
			return
		case <-tick.C:
			if time.Now().UnixMilli()-s.lastPing.Load() > 30000 {
				log.Print("telefono non raggiungibile")
				return
			}
		}
	}
}

func clip(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		r = r[:n]
	}
	return string(r)
}

// bye saluta e chiude; se la linea e' ferma non aspetta oltre.
func (s *Session) bye(why string) {
	go s.json(map[string]any{"t": "bye", "text": why})
	time.Sleep(120 * time.Millisecond)
	s.Close()
}

func (s *Session) Close() { s.once.Do(func() { close(s.done); s.tr.Close() }) }

func (s *Session) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *Session) send(kind byte, parts ...[]byte) error {
	m := append([]byte{kind}, bytes.Join(parts, nil)...)
	s.txMu.Lock()
	defer s.txMu.Unlock()
	for {
		n := min(len(m), chunkSize)
		if err := s.tr.Send(s.sec.seal(n == len(m), m[:n])); err != nil {
			return err
		}
		if m = m[n:]; len(m) == 0 {
			return nil
		}
	}
}

// nudge manda pochi byte subito dopo un messaggio importante: se quello si perde per strada,
// chi riceve se ne accorge dai successivi e lo rimanda in meta' del tempo.
func (s *Session) nudge() {
	if s.tr.Kind() != "diretto" || !s.nudging.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.nudging.Store(false)
		for range 3 {
			time.Sleep(12 * time.Millisecond)
			if s.send('N') != nil {
				return
			}
		}
	}()
}

func (s *Session) json(v any) {
	b, _ := json.Marshal(v)
	s.send('J', b)
}

func (s *Session) setView(v viewSettings) {
	v.MaxW, v.MaxH = min(max(v.MaxW, 320), 4096), min(max(v.MaxH, 320), 4096)
	v.FPS, v.Kbps = min(max(v.FPS, 5), 60), min(max(v.Kbps, 300), 30000)
	s.mu.Lock()
	s.view = v
	s.viewGen++
	s.kbps = min(max(s.kbps, 800), v.Kbps)
	s.mu.Unlock()
	s.needKey.Store(true)
}

func (s *Session) handle(m []byte) {
	switch m[0] {
	case 'A':
		if len(m) == 5 {
			s.ack(binary.BigEndian.Uint32(m[1:]))
		}
	case 'F':
		if len(m) >= 5 {
			s.files.chunk(binary.BigEndian.Uint32(m[1:]), m[5:])
		}
	case 'J':
		var j inMsg
		if json.Unmarshal(m[1:], &j) != nil {
			return
		}
		switch j.T {
		case "ping":
			s.lastPing.Store(time.Now().UnixMilli())
			s.json(map[string]any{"t": "pong", "n": j.N, "g": float64(s.grabMs.Load()) / 100, "e": float64(s.encMs.Load()) / 100})
		case "view":
			if j.View != nil {
				s.setView(*j.View)
			}
		case "pause":
			s.paused.Store(j.D != 0)
			s.mu.Lock()
			s.inflight = map[uint32]time.Time{}
			s.mu.Unlock()
			s.needKey.Store(true)
		case "kf":
			s.needKey.Store(true)
		case "drop":
			go s.eng.drop(int(j.ID), s)
		case "cmd":
			go s.command(j.Name)
		case "ls", "get", "put", "cancel":
			s.files.handle(j)
		default:
			select {
			case s.input <- j:
			case <-s.done:
			}
		}
	}
}

func (s *Session) start() {
	go s.inputLoop()
	go s.videoLoop()
	go s.audioLoop()
	go s.caretLoop()
	s.json(map[string]any{"t": "welcome", "service": s.eng.system, "host": hostName(), "via": s.tr.Kind(), "v": 2, "ver": appVer})
}

func (s *Session) command(name string) {
	run := func(a ...string) {
		c := exec.Command(a[0], a[1:]...)
		hideWindow(c)
		if err := c.Start(); err == nil {
			go c.Wait()
		}
	}
	switch name {
	case "lock":
		if s.eng.system {
			lockAsUser()
		} else {
			C.lock_pc()
		}
	case "sas":
		if !requestSAS() {
			s.json(map[string]any{"t": "toast", "text": "Ctrl+Alt+Canc richiede l'accesso completo, da attivare sul PC"})
		}
	case "restart":
		run(sysExe("shutdown.exe"), "/r", "/t", "3")
	case "shutdown":
		run(sysExe("shutdown.exe"), "/s", "/t", "3")
	}
}

// ---------------------------------------------------------------- video

func (s *Session) ack(seq uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.inflight[seq]
	if !ok {
		return
	}
	delete(s.inflight, seq)
	now := time.Now()
	s.lastAck = now
	rtt := now.Sub(t)
	if rtt < s.minRTT {
		s.minRTT = rtt
	} else {
		s.minRTT += (rtt - s.minRTT) / 400
	}
	if rtt > s.minRTT+150*time.Millisecond {
		if now.Sub(s.lastDrop) > 500*time.Millisecond {
			s.kbps = max(300, s.kbps*3/4)
			s.lastDrop = now
		}
	} else if now.Sub(s.lastDrop) > 1500*time.Millisecond && s.kbps < s.view.Kbps {
		s.kbps = min(s.view.Kbps, s.kbps+max(10, s.kbps/80))
	}
}

func listMonitors() []Monitor {
	var a [16]C.Mon
	n := int(C.mon_list(&a[0], 16))
	out := make([]Monitor, 0, n)
	for _, m := range a[:n] {
		out = append(out, Monitor{int(m.x), int(m.y), int(m.w), int(m.h), m.primary != 0})
	}
	return out
}

func pickArea(mons []Monitor, i int) image.Rectangle {
	if i >= 0 && i < len(mons) {
		m := mons[i]
		return image.Rect(m.X, m.Y, m.X+m.W, m.Y+m.H)
	}
	var r image.Rectangle
	for k, m := range mons {
		if k == 0 || i < 0 {
			r = r.Union(image.Rect(m.X, m.Y, m.X+m.W, m.Y+m.H))
		}
	}
	return r
}

func sameMons(a, b []Monitor) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func (s *Session) area() (image.Rectangle, viewSettings, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return pickArea(s.mons, s.view.Mon), s.view, s.viewGen
}

func (s *Session) refreshMonitors() {
	m := listMonitors()
	s.mu.Lock()
	changed := !sameMons(m, s.mons)
	s.mons = m
	s.mu.Unlock()
	if changed {
		s.needKey.Store(true)
		s.json(map[string]any{"t": "mons", "list": m})
	}
}

func (s *Session) videoLoop() {
	runtime.LockOSThread()
	defer s.Close()
	cap := C.cap_new()
	defer C.cap_free(cap)
	C.desk_sync()
	pause := time.NewTimer(0)
	defer pause.Stop()
	avg := func(a *atomic.Int64, d time.Duration) {
		a.Store((a.Load()*7 + int64(d/(10*time.Microsecond))) / 8)
	}
	var (
		seq      uint32
		lastMon  time.Time
		lastSend time.Time
		refine   int
		gen      = -1
		codec    string
		tiles    tileCoder
		lcx, lcy C.int
		lkind    C.int
		fails    int
	)
	for !s.closed() {
		if time.Since(lastMon) > 1500*time.Millisecond {
			s.refreshMonitors()
			lastMon = time.Now()
		}
		if C.desk_sync() == 1 {
			s.needKey.Store(true)
		}
		area, view, g := s.area()
		interval := time.Second / time.Duration(view.FPS)
		hot := time.Now().UnixMilli() < s.hotUntil.Load()
		if hot {
			interval = 3 * time.Millisecond
		}
		if d := interval - time.Since(lastSend); d > 0 {
			pause.Reset(d)
			select {
			case <-pause.C:
			case <-s.wake:
				time.Sleep(2 * time.Millisecond) // il tempo di applicare il comando
			}
		}
		// Finestra: mai piu' fotogrammi in volo di quanti la linea ne smaltisca.
		s.mu.Lock()
		window := min(16, max(3, int(s.minRTT/(time.Second/time.Duration(view.FPS)))+3))
		if hot {
			window += 6 // la risposta a un comando non fa la fila
		}
		busy := len(s.inflight) >= window
		if busy && time.Since(s.lastAck) > 8*time.Second && time.Since(lastSend) > 8*time.Second {
			s.inflight = map[uint32]time.Time{}
			s.needKey.Store(true)
		}
		kbps := s.kbps
		s.mu.Unlock()
		if busy || s.paused.Load() || s.tr.Buffered() > 1<<20 || area.Empty() {
			time.Sleep(4 * time.Millisecond)
			continue
		}
		start := time.Now()
		key := s.needKey.Swap(false)
		if g != gen {
			gen, key = g, true
		}
		if view.Codec != codec {
			codec, key = view.Codec, true
		}
		var ow, oh, cx, cy C.int
		force := C.int(0)
		if key {
			force = 1
		}
		hide := C.int(0)
		if view.Cursor {
			hide = 1
		}
		C.cap_hide_cursor(cap, hide)
		t0 := time.Now()
		rc := C.cap_grab(cap, C.int(area.Min.X), C.int(area.Min.Y), C.int(area.Dx()), C.int(area.Dy()),
			C.int(view.MaxW), C.int(view.MaxH), force, &ow, &oh, &cx, &cy)
		avg(&s.grabMs, time.Since(t0))
		if rc < 0 {
			if fails++; fails%50 == 1 {
				log.Print("cattura non riuscita: ", int(rc))
			}
			if key {
				s.needKey.Store(true)
			}
			time.Sleep(100 * time.Millisecond)
			continue
		}
		if rc == 1 && !key {
			py := int(oh) / 2
			if cy != 65535 {
				py = int(cy) * int(oh) / 65534
			}
			s.caretFromDiff(cap, int(ow), int(oh), py)
		}
		if rc == 1 {
			refine = 12 // dopo l'ultimo cambiamento affina ancora la qualita'
		} else if hot && refine > 0 && cx == lcx && cy == lcy {
			lastSend = start // la rifinitura aspetta: adesso conta vedere subito il prossimo cambiamento
			continue
		} else if refine > 0 && codec == "h264" {
			refine--
		} else if kind := C.cap_cursor(cap); cx == lcx && cy == lcy && kind == lkind {
			lastSend = start
			continue
		} else if view.Cursor { // si e' mosso solo il puntatore: bastano 5 byte
			lcx, lcy, lkind, lastSend = cx, cy, kind, start
			if s.send('C', []byte{byte(cx >> 8), byte(cx), byte(cy >> 8), byte(cy), byte(kind)}) != nil {
				return
			}
			continue
		}
		lcx, lcy, lkind = cx, cy, C.cap_cursor(cap)
		var payload []byte
		cid := byte(0)
		if codec == "h264" {
			var p *C.uint8_t
			var isKey C.int
			k := C.int(0)
			if key {
				k = 1
			}
			t1 := time.Now()
			n := C.cap_encode(cap, C.int(kbps), C.int(view.FPS), k, &p, &isKey)
			avg(&s.encMs, time.Since(t1))
			if n < 0 {
				log.Print("codifica H.264 non riuscita, passo a JPEG: ", int(n))
				s.mu.Lock()
				s.view.Codec = "jpeg"
				s.mu.Unlock()
				continue
			}
			if n == 0 {
				lastSend = start
				continue
			}
			key = isKey != 0
			payload = C.GoBytes(unsafe.Pointer(p), n)
		} else {
			cid = 1
			px := unsafe.Slice((*byte)(unsafe.Pointer(C.cap_pixels(cap))), int(ow)*int(oh)*4)
			q := 45 + min(40, kbps/150)
			if payload = tiles.encode(px, int(ow), int(oh), key, q); payload == nil {
				lastSend = start
				continue
			}
		}
		seq++
		h := make([]byte, 14)
		h[0] = cid
		if key {
			h[1] = 1
		}
		if view.Cursor {
			h[1] |= byte(lkind) << 1
		}
		binary.BigEndian.PutUint32(h[2:], seq)
		binary.BigEndian.PutUint16(h[6:], uint16(ow))
		binary.BigEndian.PutUint16(h[8:], uint16(oh))
		binary.BigEndian.PutUint16(h[10:], uint16(cx))
		binary.BigEndian.PutUint16(h[12:], uint16(cy))
		s.mu.Lock()
		s.inflight[seq] = time.Now()
		s.mu.Unlock()
		if s.send('V', h, payload) != nil {
			return
		}
		if hot {
			s.nudge()
		}
		lastSend = start
	}
}

// tileCoder: modalita' compatibile per telefoni senza decoder H.264.
type tileCoder struct {
	prev []byte
	w, h int
}

const tile = 128

func (t *tileCoder) encode(px []byte, w, h int, key bool, q int) []byte {
	if key || t.w != w || t.h != h {
		t.prev, t.w, t.h, key = make([]byte, len(px)), w, h, true
	}
	type job struct {
		r    image.Rectangle
		data []byte
	}
	var jobs []*job
	for y := 0; y < h; y += tile {
		for x := 0; x < w; x += tile {
			r := image.Rect(x, y, min(x+tile, w), min(y+tile, h))
			diff := key
			for yy := r.Min.Y; yy < r.Max.Y && !diff; yy++ {
				a, b := (yy*w+r.Min.X)*4, (yy*w+r.Max.X)*4
				diff = !bytes.Equal(px[a:b], t.prev[a:b])
			}
			if diff {
				jobs = append(jobs, &job{r: r})
			}
		}
	}
	if len(jobs) == 0 {
		return nil
	}
	copy(t.prev, px)
	var wg sync.WaitGroup
	sem := make(chan struct{}, max(1, runtime.NumCPU()/2))
	for _, j := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer func() { <-sem; wg.Done() }()
			im := image.NewRGBA(image.Rect(0, 0, j.r.Dx(), j.r.Dy()))
			for y := range j.r.Dy() {
				src := px[((j.r.Min.Y+y)*w+j.r.Min.X)*4:]
				dst := im.Pix[y*im.Stride:]
				for x := range j.r.Dx() {
					dst[x*4], dst[x*4+1], dst[x*4+2], dst[x*4+3] = src[x*4+2], src[x*4+1], src[x*4], 255
				}
			}
			var b bytes.Buffer
			jpeg.Encode(&b, im, &jpeg.Options{Quality: q})
			j.data = b.Bytes()
		}()
	}
	wg.Wait()
	out := binary.BigEndian.AppendUint16(nil, uint16(len(jobs)))
	for _, j := range jobs {
		for _, v := range []int{j.r.Min.X, j.r.Min.Y, j.r.Dx(), j.r.Dy()} {
			out = binary.BigEndian.AppendUint16(out, uint16(v))
		}
		out = binary.BigEndian.AppendUint32(out, uint32(len(j.data)))
		out = append(out, j.data...)
	}
	return out
}

// ---------------------------------------------------------------- input e appunti

func (s *Session) inputLoop() {
	runtime.LockOSThread() // il thread segue il desktop attivo; non si restituisce al pool
	C.desk_sync()
	keys, btns := map[int]bool{}, map[int]bool{}
	defer func() {
		for k := range keys {
			C.in_vk(C.int(k), 0)
		}
		for b := range btns {
			C.in_button(C.int(b), 0)
		}
	}()
	key := func(vk int, down bool) {
		if vk < 1 || vk > 254 {
			return
		}
		d := C.int(0)
		if down {
			keys[vk], d = true, 1
		} else {
			delete(keys, vk)
		}
		C.in_vk(C.int(vk), d)
	}
	s.clipSeq.Store(uint32(C.clip_seq()))
	tick := time.NewTicker(400 * time.Millisecond)
	defer tick.Stop()
	lastSync := time.Now()
	for {
		select {
		case <-s.done:
			return
		case <-tick.C:
			C.desk_sync()
			lastSync = time.Now()
			if q := uint32(C.clip_seq()); q != s.clipSeq.Load() {
				s.clipSeq.Store(q)
				var p *C.char
				if n := C.clip_get(&p); n > 0 && n <= 256<<10 {
					s.json(map[string]any{"t": "clip", "text": C.GoStringN(p, n)})
				}
				C.free(unsafe.Pointer(p))
			}
		case m := <-s.input:
			if time.Since(lastSync) > 200*time.Millisecond {
				C.desk_sync()
				lastSync = time.Now()
			}
			area, _, _ := s.area()
			// La risposta del programma si vede entro pochi ms: per un attimo si guarda di continuo.
			if m.T != "mm" && m.T != "mr" && m.T != "caret" && m.T != "clip" {
				s.hotUntil.Store(time.Now().UnixMilli() + 180)
				select {
				case s.wake <- struct{}{}:
				default:
				}
			}
			switch m.T {
			case "vk", "tap", "text", "caret":
				s.wantCaret(m.T != "caret")
			}
			switch m.T {
			case "mm": // posizione assoluta 0..1 nell'area mostrata
				x := area.Min.X + min(max(int(m.X*float64(area.Dx())), 0), area.Dx()-1)
				y := area.Min.Y + min(max(int(m.Y*float64(area.Dy())), 0), area.Dy()-1)
				C.in_move(C.int(x), C.int(y))
			case "mr":
				C.in_rel(C.int(m.X), C.int(m.Y), C.int(area.Min.X), C.int(area.Min.Y), C.int(area.Max.X), C.int(area.Max.Y))
			case "mb":
				if m.B < 0 || m.B > 2 {
					continue
				}
				if m.D != 0 {
					btns[m.B] = true
				} else {
					delete(btns, m.B)
				}
				C.in_button(C.int(m.B), C.int(m.D))
			case "wh":
				C.in_wheel(C.int(m.X), C.int(m.Y))
			case "vk":
				key(m.VK, m.D != 0)
			case "tap": // combinazione: modificatori + tasto
				vk, mods := m.VK, m.Mods
				if u := utf16.Encode([]rune(m.Ch)); vk == 0 && len(u) == 1 {
					r := int(C.in_char_vk(C.int(u[0])))
					if r&0xffff == 0xffff || r < 0 {
						C.in_unicode(C.int(u[0]))
						continue
					}
					vk = r & 0xff
					for bit, mod := range []int{0x10, 0x11, 0x12} {
						if r>>(8+bit)&1 == 1 {
							mods = append(mods, mod)
						}
					}
				}
				for _, k := range mods {
					key(k, true)
				}
				if vk != 0 {
					key(vk, true)
					time.Sleep(8 * time.Millisecond)
					key(vk, false)
				}
				for i := len(mods) - 1; i >= 0; i-- {
					key(mods[i], false)
				}
			case "text":
				for _, r := range m.Text {
					switch r {
					case '\n':
						key(0x0D, true)
						key(0x0D, false)
					case '\t':
						key(0x09, true)
						key(0x09, false)
					case '\r':
					default:
						for _, u := range utf16.Encode([]rune{r}) {
							C.in_unicode(C.int(u))
						}
					}
				}
			case "clip":
				p := C.CString(m.Text)
				if C.clip_set(p) == 0 {
					s.clipSeq.Store(uint32(C.clip_seq()))
					s.json(map[string]any{"t": "clipok"})
				}
				C.free(unsafe.Pointer(p))
			}
		}
	}
}

// ---------------------------------------------------------------- posizione del testo

// Il telefono tiene inquadrato il punto in cui si scrive. La posizione arriva da Windows
// (caretLoop) oppure, se il programma non la dichiara, da cio' che cambia sullo schermo.

func (s *Session) wantCaret(key bool) {
	if key {
		s.typedAt.Store(time.Now().UnixMilli())
	}
	select {
	case s.typed <- struct{}{}:
	default:
	}
}

func (s *Session) sendCaret(x, y, h float64) {
	if x < 0 || y < 0 || x > 1 || y > 1 {
		return
	}
	s.json(map[string]any{"t": "caret", "x": x, "y": y, "h": h})
}

func (s *Session) caretLoop() {
	runtime.LockOSThread() // un programma bloccato puo' far attendere questo thread, non i comandi
	var px, py C.int
	for {
		select {
		case <-s.done:
			return
		case <-s.typed:
		}
		first := true
		for i := 0; i < 8 && !s.closed(); i++ {
			time.Sleep(time.Duration(40+30*i) * time.Millisecond)
			C.desk_sync()
			var x, y, h C.int
			if testNoCaret() || C.caret_get(&x, &y, &h) == 0 {
				continue
			}
			moved := x != px || y != py
			if moved { // se resta ferma mentre si scrive non e' affidabile: decide caretFromDiff
				s.caretAt.Store(time.Now().UnixMilli())
			}
			if !first && !moved {
				continue
			}
			first, px, py = false, x, y
			a, _, _ := s.area()
			if w, ht := float64(a.Dx()), float64(a.Dy()); w > 0 && ht > 0 {
				s.sendCaret(float64(int(x)-a.Min.X)/w, float64(int(y)-a.Min.Y)/ht, float64(h)/ht)
			}
		}
	}
}

func (s *Session) caretFromDiff(cap *C.Cap, w, h, pointerY int) {
	now := time.Now().UnixMilli()
	if d := pointerY - s.ptrY; d > 2 || d < -2 { // puntatore spostato: forse si scrive altrove
		s.ptrY, s.lineY, s.hooked, s.farN = pointerY, pointerY, false, 0
	}
	if now-s.typedAt.Load() > 500 || now-s.caretAt.Load() < 3000 {
		return
	}
	var z [16 * 4]C.int
	n := int(C.cap_bands(cap, &z[0], 16))
	// Vale la fascia alta come una riga di testo e accanto a dove si stava scrivendo (all'inizio,
	// al puntatore); se nessuna e' vicina, la piu' in alto: le barre di stato stanno in basso.
	best, near, close := -1, 0, false
	for i := range n {
		t, b := int(z[i*4+1]), int(z[i*4+3])
		if b-t < 4 || b-t > max(24, h/14) {
			continue
		}
		d := max((t+b)/2-s.lineY, s.lineY-(t+b)/2)
		if c := d < 3*max(b-t, 14); best < 0 || (c && (!close || d < near)) {
			best, near, close = i, d, c
		}
	}
	if best < 0 || n == 16 {
		return
	}
	// Agganciata una riga, un cambiamento lontano (orologi, animazioni) deve ripetersi per 4 tasti.
	if close {
		s.farN = 0
	} else if s.hooked {
		if k := s.typedAt.Load(); k != s.farKey {
			s.farKey = k
			s.farN++
		}
		if s.farN < 4 {
			return
		}
		s.farN = 0
	}
	s.hooked = true
	t, r, b := int(z[best*4+1]), int(z[best*4+2]), int(z[best*4+3])
	s.lineY = (t + b) / 2
	s.sendCaret(float64(r)/float64(w), float64(t)/float64(h), float64(b-t)/float64(h))
}

// ---------------------------------------------------------------- audio

func (s *Session) audioLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var a *C.Aud
	var enc adpcm
	defer func() { C.aud_close(a) }()
	buf := make([]int16, 960)
	var acc []int16
	for !s.closed() {
		_, v, _ := s.area()
		if !v.Audio || s.paused.Load() {
			C.aud_close(a)
			a, acc = nil, nil
			time.Sleep(300 * time.Millisecond)
			continue
		}
		if a == nil {
			if a = C.aud_open(); a == nil {
				time.Sleep(2 * time.Second)
				continue
			}
		}
		n := int(C.aud_read(a, (*C.int16_t)(&buf[0]), C.int(len(buf))))
		if n < 0 {
			C.aud_close(a)
			a = nil
			continue
		}
		acc = append(acc, buf[:n]...)
		for len(acc) >= 960 { // 40 ms
			if s.send('S', enc.encode(acc[:960])) != nil {
				return
			}
			acc = acc[960:]
		}
		if n < len(buf) {
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// adpcm: IMA ADPCM, 4 bit per campione (96 kbit/s a 24 kHz).
type adpcm struct{ pred, idx int }

var imaStep = [89]int{7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31, 34, 37, 41, 45, 50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130, 143, 157, 173, 190, 209, 230, 253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658, 724, 796, 876, 963, 1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327, 3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487, 12635, 13899, 15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767}
var imaIdx = [8]int{-1, -1, -1, -1, 2, 4, 6, 8}

func (a *adpcm) encode(in []int16) []byte {
	out := make([]byte, 3, 3+len(in)/2)
	binary.BigEndian.PutUint16(out, uint16(int16(a.pred)))
	out[2] = byte(a.idx)
	var hold byte
	for i, v := range in {
		step := imaStep[a.idx]
		d := int(v) - a.pred
		c := 0
		if d < 0 {
			c, d = 8, -d
		}
		diff := step >> 3
		for k, st := 4, step; k > 0; k, st = k>>1, st>>1 {
			if d >= st {
				c |= k
				d -= st
				diff += st
			}
		}
		if c&8 != 0 {
			diff = -diff
		}
		a.pred = min(max(a.pred+diff, -32768), 32767)
		a.idx = min(max(a.idx+imaIdx[c&7], 0), 88)
		if i&1 == 0 {
			hold = byte(c)
		} else {
			out = append(out, hold|byte(c)<<4)
		}
	}
	return out
}

var errCancelled = errors.New("annullato")
