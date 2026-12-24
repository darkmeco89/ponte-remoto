package main

import (
	"bufio"
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	mqtt "github.com/eclipse/paho.mqtt.golang"
)

// La segnalazione usa piu' servizi pubblici insieme: ne basta uno raggiungibile.
var defaultBrokers = []string{
	"https://ntfy.sh",
	"wss://broker.emqx.io:8084/mqtt",
	"wss://broker.hivemq.com:8884/mqtt",
	"wss://test.mosquitto.org:8081/mqtt",
}

type Signaler struct {
	ctx    context.Context
	cancel context.CancelFunc
	keys   Keys
	pubs   []func(string)
	online atomic.Int32
	onMsg  func([]byte)
	notify func()
}

func startSignaler(keys Keys, brokers []string, onMsg func([]byte), notify func()) *Signaler {
	ctx, cancel := context.WithCancel(context.Background())
	s := &Signaler{ctx: ctx, cancel: cancel, keys: keys, onMsg: onMsg, notify: notify}
	for _, b := range brokers {
		if strings.HasPrefix(b, "http") {
			s.addNtfy(strings.TrimRight(b, "/"))
		} else {
			s.addMQTT(b)
		}
	}
	return s
}

func (s *Signaler) Online() bool { return s.online.Load() > 0 }
func (s *Signaler) Stop()        { s.cancel() }

func (s *Signaler) Publish(v any) {
	b, _ := json.Marshal(v)
	env := sealSignal(s.keys.Sig, "v", b)
	for _, p := range s.pubs {
		go p(env)
	}
}

func (s *Signaler) got(env string) {
	if len(env) > 16384 {
		return
	}
	if b, err := openSignal(s.keys.Sig, "h", env); err == nil {
		s.onMsg(b)
	}
}

func (s *Signaler) setOnline(was *atomic.Bool, now bool) {
	if was.Swap(now) != now {
		if now {
			s.online.Add(1)
		} else {
			s.online.Add(-1)
		}
		s.notify()
	}
}

func (s *Signaler) addMQTT(url string) {
	var up atomic.Bool
	o := mqtt.NewClientOptions().AddBroker(url).SetClientID("pr" + newPassword()).
		SetCleanSession(true).SetAutoReconnect(true).SetConnectRetry(true).
		SetConnectRetryInterval(15 * time.Second).SetMaxReconnectInterval(60 * time.Second).
		SetKeepAlive(45 * time.Second).SetConnectTimeout(12 * time.Second)
	o.OnConnect = func(c mqtt.Client) {
		t := c.Subscribe(s.keys.Topic+"h", 0, func(_ mqtt.Client, m mqtt.Message) { s.got(string(m.Payload())) })
		if t.WaitTimeout(10*time.Second) && t.Error() == nil {
			s.setOnline(&up, true)
		}
	}
	o.OnConnectionLost = func(_ mqtt.Client, err error) { s.setOnline(&up, false) }
	c := mqtt.NewClient(o)
	c.Connect()
	s.pubs = append(s.pubs, func(m string) {
		if c.IsConnectionOpen() {
			c.Publish(s.keys.Topic+"v", 0, false, m).WaitTimeout(8 * time.Second)
		}
	})
	go func() { <-s.ctx.Done(); c.Disconnect(100); s.setOnline(&up, false) }()
}

func (s *Signaler) addNtfy(base string) {
	pub := &http.Client{Timeout: 12 * time.Second}
	s.pubs = append(s.pubs, func(m string) {
		req, _ := http.NewRequestWithContext(s.ctx, "POST", base+"/"+s.keys.Topic+"v", strings.NewReader(m))
		req.Header.Set("Cache", "no")
		req.Header.Set("Firebase", "no")
		if r, err := pub.Do(req); err == nil {
			r.Body.Close()
		} else {
			log.Print("ntfy: ", err)
		}
	})
	go func() {
		var up atomic.Bool
		wait := 2 * time.Second
		for s.ctx.Err() == nil {
			ctx, cancel := context.WithCancel(s.ctx)
			// ntfy manda un keepalive ogni 45 s: se tace piu' a lungo la linea e' morta.
			idle := time.AfterFunc(100*time.Second, cancel)
			req, _ := http.NewRequestWithContext(ctx, "GET", base+"/"+s.keys.Topic+"h/json", nil)
			r, err := http.DefaultClient.Do(req)
			if err == nil && r.StatusCode == 200 {
				sc := bufio.NewScanner(r.Body)
				sc.Buffer(nil, 64<<10)
				for sc.Scan() {
					idle.Reset(100 * time.Second)
					var m struct{ Event, Message string }
					if json.Unmarshal(sc.Bytes(), &m) != nil {
						continue
					}
					if m.Event == "open" {
						s.setOnline(&up, true)
						wait = 2 * time.Second
					} else if m.Event == "message" {
						s.got(m.Message)
					}
				}
			} else if err != nil {
				log.Print("ntfy: ", err)
			}
			if err == nil {
				r.Body.Close()
			}
			idle.Stop()
			cancel()
			s.setOnline(&up, false)
			select {
			case <-s.ctx.Done():
			case <-time.After(wait):
			}
			if wait < time.Minute {
				wait *= 2
			}
		}
	}()
}
