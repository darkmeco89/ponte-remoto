package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

// Tunnel di riserva: cloudflared "quick tunnel", senza account e senza porte aperte.
// Si accende solo quando il collegamento diretto non riesce. I dati restano cifrati
// end-to-end da SecureConn: Cloudflare inoltra soltanto byte illeggibili.

const (
	cfVersion = "2026.12.2"
	cfSHA256  = "6957105acaf646bd45a85f651057bde93738a7124dc41d6324f8abfe530a7264"
	cfURL     = "https://github.com/cloudflare/cloudflared/releases/download/" + cfVersion + "/cloudflared-windows-amd64.exe"
)

type Tunnel struct {
	dir    string
	accept func(Transport)

	mu   sync.Mutex
	url  string
	cmd  *exec.Cmd
	stop *time.Timer
	srv  *http.Server
	dlMu sync.Mutex
	now  atomic.Value // indirizzo pronto, leggibile senza attese
	Warm bool         // resta acceso: il telefono si collega subito
}

func (t *Tunnel) bin() string { return filepath.Join(t.dir, "cloudflared-"+cfVersion+".exe") }

func fileOK(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	io.Copy(h, f)
	return hex.EncodeToString(h.Sum(nil)) == cfSHA256
}

// Prepare scarica il programma una sola volta e ne verifica l'impronta.
func (t *Tunnel) Prepare(ctx context.Context) error {
	t.dlMu.Lock()
	defer t.dlMu.Unlock()
	if fileOK(t.bin()) {
		return nil
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", cfURL, nil)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return errors.New(r.Status)
	}
	tmp := t.bin() + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	_, err = io.Copy(f, io.LimitReader(r.Body, 200<<20))
	f.Close()
	if err == nil && !fileOK(tmp) {
		err = errors.New("impronta SHA-256 non corretta")
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, t.bin())
}

var cfRe = regexp.MustCompile(`https://[a-z0-9-]+\.trycloudflare\.com`)

// Open restituisce l'indirizzo wss del tunnel, accendendolo se serve.
func (t *Tunnel) Open(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.url != "" {
		t.keep()
		return t.url, nil
	}
	if o := testTunnel(); o != "" { // solo negli eseguibili di prova
		path := "/" + newPassword()
		if err := t.serve(o, path); err != nil {
			return "", err
		}
		t.url = "ws://" + o + path
		t.now.Store(t.url)
		return t.url, nil
	}
	if err := t.Prepare(ctx); err != nil {
		return "", fmt.Errorf("download del tunnel: %w", err)
	}
	path := "/" + newPassword() + newPassword()
	ln := "127.0.0.1:0"
	if err := t.serve(ln, path); err != nil {
		return "", err
	}
	cmd := exec.Command(t.bin(), "tunnel", "--no-autoupdate", "--url", "http://"+t.srv.Addr)
	hideWindow(cmd)
	pipe, err := cmd.StderrPipe()
	if err != nil {
		t.closeLocked()
		return "", err
	}
	if err = cmd.Start(); err != nil {
		t.closeLocked()
		return "", err
	}
	killWithParent(cmd)
	t.cmd = cmd
	found, registered := make(chan string, 1), make(chan struct{}, 1)
	go func() {
		buf, acc := make([]byte, 4096), ""
		var url string
		for {
			n, err := pipe.Read(buf)
			if acc += string(buf[:n]); len(acc) > 32768 {
				acc = acc[len(acc)-8192:]
			}
			if url == "" {
				for _, u := range cfRe.FindAllString(acc, -1) {
					if u != "https://api.trycloudflare.com" && url == "" { // compare nei messaggi d'errore
						url = u
						found <- u
					}
				}
			}
			if regexp.MustCompile(`Registered tunnel connection`).MatchString(acc) {
				select {
				case registered <- struct{}{}:
				default:
				}
			}
			if err != nil {
				cmd.Wait()
				t.mu.Lock()
				if t.cmd == cmd {
					t.closeLocked()
				}
				t.mu.Unlock()
				return
			}
		}
	}()
	var url string
	deadline := time.After(35 * time.Second)
	select {
	case url = <-found:
	case <-deadline:
		t.closeLocked()
		return "", errors.New("il tunnel non risponde")
	}
	select {
	case <-registered:
	case <-deadline:
		t.closeLocked()
		return "", errors.New("il tunnel non si collega")
	}
	waitDNS(ctx, url[len("https://"):])
	t.url = "wss://" + url[len("https://"):] + path
	t.now.Store(t.url)
	t.keep()
	return t.url, nil
}

// waitDNS aspetta che il nome esista, cosi' il telefono non memorizza un "non trovato".
func waitDNS(ctx context.Context, host string) {
	c := &http.Client{Timeout: 4 * time.Second}
	for i := 0; i < 12 && ctx.Err() == nil; i++ {
		req, _ := http.NewRequest("GET", "https://cloudflare-dns.com/dns-query?type=A&name="+host, nil)
		req.Header.Set("Accept", "application/dns-json")
		if r, err := c.Do(req); err == nil {
			var v struct{ Answer []any }
			json.NewDecoder(r.Body).Decode(&v)
			r.Body.Close()
			if len(v.Answer) > 0 {
				return
			}
		}
		time.Sleep(time.Second)
	}
}

func (t *Tunnel) serve(addr, path string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	up := websocket.Upgrader{ReadBufferSize: 32 << 10, WriteBufferSize: 64 << 10, CheckOrigin: func(*http.Request) bool { return true }}
	mux := http.NewServeMux()
	mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
		if !websocket.IsWebSocketUpgrade(r) {
			w.WriteHeader(http.StatusNoContent) // risposta al controllo di Alive
			return
		}
		if c, err := up.Upgrade(w, r, nil); err == nil {
			t.accept(newWS(c))
		}
	})
	t.srv = &http.Server{Addr: ln.Addr().String(), Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go t.srv.Serve(ln)
	return nil
}

// URL e' l'indirizzo gia' pronto, oppure vuoto.
func (t *Tunnel) URL() string { s, _ := t.now.Load().(string); return s }

// Alive controlla da fuori che il tunnel porti ancora qui (dopo una sospensione puo' essere perso).
func (t *Tunnel) Alive() bool {
	u := t.URL()
	if !strings.HasPrefix(u, "wss://") {
		return u != ""
	}
	c := &http.Client{Timeout: 10 * time.Second}
	r, err := c.Get("https://" + u[len("wss://"):])
	if err != nil {
		return false
	}
	r.Body.Close()
	return r.StatusCode == http.StatusNoContent
}

// keep spegne il tunnel dopo 10 minuti senza richieste; Touch lo rinnova.
func (t *Tunnel) keep() {
	if t.Warm {
		return
	}
	if t.stop != nil {
		t.stop.Stop()
	}
	t.stop = time.AfterFunc(10*time.Minute, t.Close)
}

func (t *Tunnel) Touch() {
	t.mu.Lock()
	if t.url != "" {
		t.keep()
	}
	t.mu.Unlock()
}

func (t *Tunnel) Close() { t.mu.Lock(); t.closeLocked(); t.mu.Unlock() }

func (t *Tunnel) closeLocked() {
	t.url = ""
	t.now.Store("")
	if t.cmd != nil && t.cmd.Process != nil {
		t.cmd.Process.Kill()
		log.Print("tunnel spento")
	}
	t.cmd = nil
	if t.srv != nil {
		t.srv.Close()
		t.srv = nil
	}
}
