package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/pion/webrtc/v4"
)

/*
#include "native.h"
*/
import "C"

// State e' cio' che la finestra mostra; Engine gira nel programma o nel servizio.
type State struct {
	ID       string `json:"id"`
	Password string `json:"pw"`
	Enabled  bool   `json:"enabled"`
	Awake    bool   `json:"awake"`
	Online   bool   `json:"online"`
	Client   string `json:"client"`
	Clients  int    `json:"clients"`
	Via      string `json:"via"`
	Service  bool   `json:"service"`
	Confirm  bool   `json:"confirm"`
	Build    string `json:"build"`  // versione del motore
	Asking   string `json:"asking"` // telefono in attesa di conferma sul PC
}

type neg struct {
	pc    *webrtc.PeerConnection
	early []string
}

type Controller interface {
	State() (State, error)
	Do(cmd string) error
	Close()
}

type Engine struct {
	system bool
	dir    string
	mu     sync.Mutex
	cfg    Config
	keys   Keys
	sig    *Signaler
	cur    []*Session // dispositivi collegati, dal primo
	pend   map[string]time.Time
	tun    *Tunnel
	stop   chan struct{}
	once   sync.Once
	asking string
	answer chan bool
	negs   map[string]*neg      // collegamenti diretti in corso, per sid
	okd    map[string]time.Time // dispositivi gia' accettati: possono cambiare strada o riprendere
	nextID int
	router *Router
}

func newEngine(dir string, system bool) (*Engine, error) {
	cfg, err := loadConfig(dir, system)
	if err != nil {
		return nil, err
	}
	e := &Engine{system: system, dir: dir, cfg: cfg, pend: map[string]time.Time{}, negs: map[string]*neg{}, okd: map[string]time.Time{}, stop: make(chan struct{})}
	e.tun = &Tunnel{dir: dir, Warm: cfg.Warm, accept: func(t Transport) { go runSession(e, t, e.authKey()) }}
	e.restart()
	if testBuild {
		log.Print("PROVA ", cfg.ID, " ", cfg.Password)
	}
	go e.awakeLoop()
	go e.tunnelLoop()
	if cfg.UPnP {
		e.router = &Router{}
		go func() {
			for {
				e.router.Discover(context.Background())
				select {
				case <-e.stop:
					return
				case <-time.After(15 * time.Minute):
				}
			}
		}()
	}
	return e, nil
}

// tunnelLoop prepara il programma del tunnel e, se richiesto, lo tiene acceso e funzionante.
func (e *Engine) tunnelLoop() {
	wait, bad, last := 3*time.Second, 0, time.Now()
	for {
		select {
		case <-e.stop:
			return
		case <-time.After(wait):
		}
		slept := time.Since(last) > wait+30*time.Second // il PC era sospeso
		last = time.Now()
		e.mu.Lock()
		on, busy := e.cfg.Enabled, slices.ContainsFunc(e.cur, func(s *Session) bool { return s.tr.Kind() == "riserva" })
		e.mu.Unlock()
		if !on || busy {
			wait = 10 * time.Second
			continue
		}
		if e.tun.Warm && e.tun.URL() != "" {
			wait = 3 * time.Minute
			if e.tun.Alive() {
				bad = 0
				continue
			}
			if bad++; bad < 2 && !slept {
				wait = 15 * time.Second
				continue
			}
			log.Print("tunnel non piu' raggiungibile, lo riapro")
			e.tun.Close()
		}
		ctx, c := context.WithTimeout(context.Background(), 8*time.Minute)
		err := e.tun.Prepare(ctx)
		if err == nil && e.tun.Warm {
			_, err = e.tun.Open(ctx)
		}
		c()
		if err == nil {
			bad, wait = 0, 3*time.Minute
			if !e.tun.Warm {
				return
			}
			continue
		}
		log.Print("tunnel di riserva non pronto: ", err)
		bad++
		wait = min(time.Duration(bad)*30*time.Second, 10*time.Minute)
	}
}

func (e *Engine) authKey() []byte { e.mu.Lock(); defer e.mu.Unlock(); return e.keys.Auth }

func (e *Engine) restart() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sig != nil {
		e.sig.Stop()
		e.sig = nil
	}
	e.keys = deriveKeys(e.cfg.ID, e.cfg.Password)
	if !e.cfg.Enabled {
		return
	}
	br := e.cfg.Brokers
	if len(br) == 0 {
		br = defaultBrokers
	}
	e.sig = startSignaler(e.keys, br, e.onSignal, func() {})
}

type sigMsg struct {
	T   string `json:"t"`
	SID string `json:"sid"`
	SDP string `json:"sdp,omitempty"`
	URL string `json:"url,omitempty"`
	Err string `json:"err,omitempty"`
	// Indirizzi trovati dopo l'invio di offerta o risposta.
	Cands []string `json:"cands,omitempty"`
}

func addCands(pc *webrtc.PeerConnection, l []string) {
	mid, line := "0", uint16(0)
	for _, c := range l[:min(len(l), 16)] {
		pc.AddICECandidate(webrtc.ICECandidateInit{Candidate: c, SDPMid: &mid, SDPMLineIndex: &line})
	}
}

func (e *Engine) onSignal(b []byte) {
	var m sigMsg
	if json.Unmarshal(b, &m) != nil || len(m.SID) < 8 || len(m.SID) > 64 {
		return
	}
	// Lo stesso messaggio arriva da piu' servizi: vale solo il primo.
	k := m.T + m.SID
	e.mu.Lock()
	sig := e.sig
	if _, dup := e.pend[k]; dup || sig == nil || len(e.pend) > 200 {
		for s, t := range e.pend {
			if time.Since(t) > 2*time.Minute {
				delete(e.pend, s)
			}
		}
		e.mu.Unlock()
		return
	}
	e.pend[k] = time.Now()
	ice := e.cfg.ICE
	auth := e.keys.Auth
	e.mu.Unlock()
	if ice == nil {
		ice = []webrtc.ICEServer{{URLs: []string{"stun:stun.l.google.com:19302"}}, {URLs: []string{"stun:stun.cloudflare.com:3478"}}}
	}
	switch m.T {
	case "hi": // il telefono chiede se il PC c'e' e quale tunnel e' pronto
		sig.Publish(sigMsg{T: "here", SID: m.SID, URL: e.tun.URL()})
	case "cand":
		e.mu.Lock()
		n := e.neg(m.SID)
		n.early = append(n.early, m.Cands...)
		if n.pc != nil {
			go addCands(n.pc, m.Cands)
		}
		e.mu.Unlock()
	case "offer":
		go func() {
			opened := make(chan struct{})
			sdp, pc, err := answerOffer(ice, m.SDP, func(t Transport) { close(opened); runSession(e, t, auth) },
				func(l []string) { sig.Publish(sigMsg{T: "cand", SID: m.SID, Cands: l}) }, e.router)
			if err != nil {
				log.Print("collegamento diretto non disponibile: ", err)
				sig.Publish(sigMsg{T: "answer", SID: m.SID, Err: "diretto", URL: e.tun.URL()})
				return
			}
			sig.Publish(sigMsg{T: "answer", SID: m.SID, SDP: sdp, URL: e.tun.URL()})
			e.mu.Lock()
			n := e.neg(m.SID)
			n.pc = pc
			early := n.early
			e.mu.Unlock()
			addCands(pc, early)
			select {
			case <-opened:
			case <-time.After(45 * time.Second):
				pc.Close()
			}
			e.mu.Lock()
			delete(e.negs, m.SID)
			e.mu.Unlock()
		}()
	case "relay":
		go func() {
			sig.Publish(sigMsg{T: "wait", SID: m.SID})
			ctx, c := context.WithTimeout(context.Background(), 90*time.Second)
			defer c()
			url, err := e.tun.Open(ctx)
			r := sigMsg{T: "relay", SID: m.SID, URL: url}
			if err != nil {
				log.Print("tunnel: ", err)
				r.Err = err.Error()
			}
			sig.Publish(r)
		}()
	}
}

// neg va chiamata con il lucchetto preso.
func (e *Engine) neg(sid string) *neg {
	n := e.negs[sid]
	if n == nil {
		if len(e.negs) > 20 {
			clear(e.negs)
		}
		n = &neg{}
		e.negs[sid] = n
	}
	return n
}

// confirm chiede "Accetta / Rifiuta" sul PC, se l'opzione e' attiva.
func (e *Engine) confirm(s *Session) bool {
	e.mu.Lock()
	// Cambio di strada o ripresa della stessa sessione, gia' accettata: non si chiede di nuovo.
	at, known := e.okd[s.Up]
	same := s.Up != "" && known && (time.Since(at) < 2*time.Minute || slices.ContainsFunc(e.cur, s.sameDevice))
	if !e.cfg.Confirm || same {
		e.mu.Unlock()
		return true
	}
	if e.asking != "" {
		e.mu.Unlock()
		s.json(map[string]any{"t": "bye", "text": "Sul PC c'e' gia' un'altra richiesta in attesa. Riprova fra poco."})
		time.Sleep(200 * time.Millisecond)
		return false
	}
	ch := make(chan bool, 1)
	e.asking, e.answer = s.Device, ch
	e.mu.Unlock()
	defer func() { e.mu.Lock(); e.asking, e.answer = "", nil; e.mu.Unlock() }()
	s.json(map[string]any{"t": "confirm"})
	ok := false
	select {
	case ok = <-ch:
	case <-time.After(40 * time.Second):
	case <-s.tr.Done():
		return false
	}
	if !ok {
		s.json(map[string]any{"t": "bye", "text": "Richiesta non accettata sul PC"})
		time.Sleep(200 * time.Millisecond)
	}
	return ok
}

// sameDevice: stesso telefono che rientra o cambia strada. Le vecchie app non hanno un
// identificativo, per loro vale il nome del modello.
func (s *Session) sameDevice(o *Session) bool {
	return s.Up != "" && s.Up == o.Up || s.Dev != "" && s.Dev == o.Dev || s.Dev == "" && o.Dev == "" && s.Device == o.Device
}

// adopt aggiunge il dispositivo a quelli collegati; se c'era gia', prende il posto di prima.
func (e *Engine) adopt(s *Session) bool {
	e.mu.Lock()
	if !e.cfg.Enabled {
		e.mu.Unlock()
		return false
	}
	var old []*Session
	e.cur = slices.DeleteFunc(e.cur, func(o *Session) bool {
		if s.sameDevice(o) {
			old = append(old, o)
			return true
		}
		return false
	})
	if limit := max(1, e.cfg.Devices); len(e.cur) >= limit {
		e.mu.Unlock()
		s.json(map[string]any{"t": "bye", "text": fmt.Sprintf("Sono gia' collegati %d dispositivi, il massimo consentito", limit)})
		time.Sleep(200 * time.Millisecond)
		return false
	}
	e.nextID++
	s.id = e.nextID
	// Due telefoni dello stesso modello si distinguono con un numero.
	name := s.Device
	for n := 2; slices.ContainsFunc(e.cur, func(o *Session) bool { return o.Name == name }); n++ {
		name = fmt.Sprintf("%s (%d)", s.Device, n)
	}
	s.Name = name
	e.cur = append(e.cur, s)
	if s.Up != "" {
		if len(e.okd) > 50 {
			clear(e.okd)
		}
		e.okd[s.Up] = time.Now()
	}
	e.mu.Unlock()
	for _, o := range old {
		o.Close()
	}
	log.Printf("connesso: %s (%s)", s.Name, s.tr.Kind())
	return true
}

func (e *Engine) release(s *Session) {
	e.mu.Lock()
	n := len(e.cur)
	e.cur = slices.DeleteFunc(e.cur, func(o *Session) bool { return o == s })
	gone := len(e.cur) != n
	if _, ok := e.okd[s.Up]; ok {
		e.okd[s.Up] = time.Now()
	}
	e.mu.Unlock()
	log.Printf("disconnesso: %s", s.Name)
	if gone {
		e.sharePeers()
	}
}

// sharePeers dice a ogni dispositivo chi altro e' collegato.
func (e *Engine) sharePeers() {
	e.mu.Lock()
	l := slices.Clone(e.cur)
	e.mu.Unlock()
	for _, s := range l {
		out := make([]map[string]any, 0, len(l))
		for _, o := range l {
			out = append(out, map[string]any{"id": o.id, "name": o.Name, "me": o == s})
		}
		go s.json(map[string]any{"t": "peers", "list": out}) // una linea lenta non ferma le altre
	}
}

// drop scollega un dispositivo su richiesta di un altro.
func (e *Engine) drop(id int, by *Session) {
	e.mu.Lock()
	i := slices.IndexFunc(e.cur, func(o *Session) bool { return o.id == id && o != by })
	var c *Session
	if i >= 0 {
		c = e.cur[i]
	}
	e.mu.Unlock()
	if c != nil {
		c.bye("Disconnesso da " + by.Name)
	}
}

func (e *Engine) awakeLoop() {
	runtime.LockOSThread()
	for {
		e.mu.Lock()
		on, conn := e.cfg.Awake && e.cfg.Enabled, len(e.cur) > 0
		if conn {
			e.mu.Unlock()
			e.tun.Touch()
			e.mu.Lock()
		}
		e.mu.Unlock()
		sys, disp := C.int(0), C.int(0)
		if on || conn {
			sys = 1
		}
		if conn {
			disp = 1
		}
		C.awake(sys, disp)
		select {
		case <-e.stop:
			C.awake(0, 0)
			return
		case <-time.After(3 * time.Second):
		}
	}
}

func (e *Engine) State() (State, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := State{ID: e.cfg.ID, Password: e.cfg.Password, Enabled: e.cfg.Enabled, Awake: e.cfg.Awake, Service: e.system, Confirm: e.cfg.Confirm, Asking: e.asking, Build: buildNo}
	s.Online = e.sig != nil && e.sig.Online()
	for i, c := range e.cur {
		if i > 0 {
			s.Client += ", "
		}
		s.Client += c.Name
		s.Via = c.tr.Kind()
	}
	s.Clients = len(e.cur)
	return s, nil
}

func (e *Engine) kick(why string) {
	e.mu.Lock()
	l := slices.Clone(e.cur)
	e.mu.Unlock()
	var wg sync.WaitGroup
	for _, c := range l {
		wg.Go(func() { c.bye(why) })
	}
	wg.Wait()
}

func (e *Engine) Do(cmd string) error {
	e.mu.Lock()
	old := e.cfg
	switch cmd {
	case "kick":
		e.mu.Unlock()
		e.kick("Disconnesso dal PC")
		return nil
	case "accept", "reject":
		if e.answer != nil {
			select {
			case e.answer <- cmd == "accept":
			default:
			}
		}
		e.mu.Unlock()
		return nil
	case "confirm":
		e.cfg.Confirm = !e.cfg.Confirm
	case "newpass":
		e.cfg.Password = newPassword()
		clear(e.okd)
	case "enable":
		e.cfg.Enabled = !e.cfg.Enabled
	case "awake":
		e.cfg.Awake = !e.cfg.Awake
	}
	cfg := e.cfg
	err := saveConfig(e.dir, cfg, e.system)
	if err != nil {
		e.cfg = old
	}
	e.mu.Unlock()
	if err != nil {
		return err
	}
	if cmd == "newpass" || cmd == "enable" {
		e.kick("Accesso modificato dal PC")
		e.tun.Close()
		e.restart()
	}
	return nil
}

func (e *Engine) Close() {
	e.once.Do(func() {
		close(e.stop)
		e.kick("Programma chiuso sul PC")
		e.mu.Lock()
		if e.sig != nil {
			e.sig.Stop()
			e.sig = nil
		}
		e.mu.Unlock()
		e.tun.Close()
	})
}
