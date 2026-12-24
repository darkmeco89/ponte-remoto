package main

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/pion/webrtc/v4"
)

// Transport trasporta messaggi binari ordinati e affidabili.
type Transport interface {
	Send([]byte) error
	Recv() <-chan []byte
	Buffered() int
	Done() <-chan struct{}
	Close()
	Kind() string
}

var errClosed = errors.New("collegamento chiuso")

type base struct {
	in   chan []byte
	done chan struct{}
	once sync.Once
}

func newBase() base { return base{in: make(chan []byte, 512), done: make(chan struct{})} }

func (b *base) Recv() <-chan []byte   { return b.in }
func (b *base) Done() <-chan struct{} { return b.done }
func (b *base) push(m []byte) {
	select {
	case b.in <- m:
	case <-b.done:
	}
}

// ---- WebRTC: collegamento diretto ----

type rtcTransport struct {
	base
	pc *webrtc.PeerConnection
	dc *webrtc.DataChannel
}

func (t *rtcTransport) Kind() string { return "diretto" }
func (t *rtcTransport) Send(b []byte) error {
	select {
	case <-t.done:
		return errClosed
	default:
		return t.dc.Send(b)
	}
}
func (t *rtcTransport) Buffered() int { return int(t.dc.BufferedAmount()) }
func (t *rtcTransport) Close()        { t.once.Do(func() { close(t.done); go t.pc.Close() }) }

// answerOffer risponde appena conosce l'indirizzo pubblico; quelli che arrivano dopo passano da more.
func answerOffer(ice []webrtc.ICEServer, offer string, ready func(Transport), more func([]string), router *Router) (string, *webrtc.PeerConnection, error) {
	pc, err := rtcAPI().NewPeerConnection(webrtc.Configuration{ICEServers: ice})
	if err != nil {
		return "", nil, err
	}
	pc.OnDataChannel(func(dc *webrtc.DataChannel) {
		if dc.Label() != "ponte" {
			return
		}
		t := &rtcTransport{base: newBase(), pc: pc, dc: dc}
		dc.OnMessage(func(m webrtc.DataChannelMessage) { t.push(m.Data) })
		dc.OnClose(t.Close)
		pc.OnConnectionStateChange(func(s webrtc.PeerConnectionState) {
			if s == webrtc.PeerConnectionStateFailed || s == webrtc.PeerConnectionStateClosed {
				t.Close()
			}
		})
		dc.OnOpen(func() { ready(t) })
	})
	fail := func(err error) (string, *webrtc.PeerConnection, error) { pc.Close(); return "", nil, err }
	if err = pc.SetRemoteDescription(webrtc.SessionDescription{Type: webrtc.SDPTypeOffer, SDP: offer}); err != nil {
		return fail(err)
	}
	ans, err := pc.CreateAnswer(nil)
	if err != nil {
		return fail(err)
	}
	gathered := webrtc.GatheringCompletePromise(pc)
	hostReady := make(chan struct{}, 1)
	public := make(chan struct{}, 1)
	var mu sync.Mutex
	var all []string
	pc.OnICECandidate(func(c *webrtc.ICECandidate) {
		if c == nil {
			return
		}
		mu.Lock()
		all = append(all, c.ToJSON().Candidate)
		mu.Unlock()
		if c.Typ == webrtc.ICECandidateTypeHost {
			select {
			case hostReady <- struct{}{}:
			default:
			}
		} else {
			select {
			case public <- struct{}{}:
			default:
			}
		}
	})
	if err = pc.SetLocalDescription(ans); err != nil {
		return fail(err)
	}
	select {
	case <-gathered:
	case <-public:
	case <-time.After(600 * time.Millisecond):
	}
	sdp := slimSDP(pc.LocalDescription().SDP)
	if router != nil {
		go func() {
			select {
			case <-hostReady:
			case <-gathered:
			}
			time.Sleep(30 * time.Millisecond) // le schede di rete compaiono insieme
			mu.Lock()
			l := append([]string(nil), all...)
			mu.Unlock()
			pub, undo := router.Map(context.Background(), l)
			if len(pub) > 0 {
				more(pub)
			}
			for pc.ConnectionState() != webrtc.PeerConnectionStateClosed && pc.ConnectionState() != webrtc.PeerConnectionStateFailed {
				time.Sleep(time.Second)
			}
			undo()
		}()
	}
	go func() {
		select {
		case <-gathered:
		case <-time.After(6 * time.Second):
		}
		mu.Lock()
		defer mu.Unlock()
		var late []string
		for _, c := range all {
			if !strings.Contains(sdp, strings.TrimPrefix(c, "candidate:")) && len(late) < 12 {
				late = append(late, c)
			}
		}
		if len(late) > 0 {
			more(late)
		}
	}()
	return sdp, pc, nil
}

func rtcAPI() *webrtc.API {
	se := webrtc.SettingEngine{}
	testNet(&se)
	// Rete mobile: attese brevi prima di rimandare, prima immagine senza frazionamenti inutili.
	se.SetSCTPRTOMin(200 * time.Millisecond)
	se.SetSCTPRTOMax(2 * time.Second)
	se.SetSCTPMinCwnd(64 << 10)
	se.SetICETimeouts(6*time.Second, 20*time.Second, 2*time.Second)
	return webrtc.NewAPI(webrtc.WithSettingEngine(se))
}

// slimSDP limita i candidati: il messaggio cifrato deve stare in 4 KB.
func slimSDP(sdp string) string {
	var out, relayed []string
	n := 0
	for _, l := range strings.Split(strings.ReplaceAll(sdp, "\r\n", "\n"), "\n") {
		if strings.HasPrefix(l, "a=candidate:") {
			if strings.Contains(l, " typ host") {
				if n++; n > 10 {
					continue
				}
			} else {
				if len(relayed) >= 6 {
					continue
				}
				relayed = append(relayed, l)
			}
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}

// ---- WebSocket: collegamento di riserva attraverso il tunnel ----

type wsTransport struct {
	base
	c  *websocket.Conn
	mu sync.Mutex
}

func newWS(c *websocket.Conn) *wsTransport {
	t := &wsTransport{base: newBase(), c: c}
	c.SetReadLimit(128 << 10)
	go func() {
		defer t.Close()
		for {
			mt, b, err := c.ReadMessage()
			if err != nil {
				return
			}
			if mt == websocket.BinaryMessage {
				t.push(b)
			}
		}
	}()
	return t
}

func (t *wsTransport) Kind() string  { return "riserva" }
func (t *wsTransport) Buffered() int { return 0 } // Send blocca da sola
func (t *wsTransport) Send(b []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.c.SetWriteDeadline(time.Now().Add(15 * time.Second))
	err := t.c.WriteMessage(websocket.BinaryMessage, b)
	if err != nil {
		t.Close()
	}
	return err
}
func (t *wsTransport) Close() { t.once.Do(func() { close(t.done); t.c.Close() }) }
