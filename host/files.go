package main

import (
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type fileHub struct {
	s    *Session
	mu   sync.Mutex
	ups  map[uint32]*upload
	down map[uint32]chan struct{}
}

type upload struct {
	f     *os.File
	final string
	left  int64
}

func newFileHub(s *Session) *fileHub {
	h := &fileHub{s: s, ups: map[uint32]*upload{}, down: map[uint32]chan struct{}{}}
	go func() { // a sessione finita non restano file a meta'
		<-s.done
		h.mu.Lock()
		defer h.mu.Unlock()
		for id, u := range h.ups {
			u.abort()
			delete(h.ups, id)
		}
	}()
	return h
}

func (u *upload) abort() { u.f.Close(); os.Remove(u.f.Name()) }

type entry struct {
	Name string `json:"n"`
	Path string `json:"p"`
	Dir  bool   `json:"d"`
	Size int64  `json:"s"`
	Mod  int64  `json:"m"`
}

func (h *fileHub) fail(id uint32, err error) {
	h.s.json(map[string]any{"t": "ferr", "id": id, "text": err.Error()})
}

func (h *fileHub) handle(m inMsg) {
	switch m.T {
	case "ls":
		go h.list(m.Path)
	case "get":
		stop := make(chan struct{})
		h.mu.Lock()
		h.down[m.ID] = stop
		h.mu.Unlock()
		go func() {
			if err := h.sendFile(m.ID, m.Path, stop); err != nil {
				h.fail(m.ID, err)
			}
			h.mu.Lock()
			delete(h.down, m.ID)
			h.mu.Unlock()
		}()
	case "put":
		if err := h.begin(m); err != nil {
			h.fail(m.ID, err)
		}
	case "cancel":
		h.mu.Lock()
		if c := h.down[m.ID]; c != nil {
			close(c)
			delete(h.down, m.ID)
		}
		if u := h.ups[m.ID]; u != nil {
			u.abort()
			delete(h.ups, m.ID)
		}
		h.mu.Unlock()
	}
}

func (h *fileHub) list(path string) {
	var out []entry
	if path == "" {
		for _, k := range userFolders() {
			out = append(out, entry{Name: k[0], Path: k[1], Dir: true})
		}
		for c := 'A'; c <= 'Z'; c++ {
			p := string(c) + `:\`
			if _, err := os.Stat(p); err == nil {
				out = append(out, entry{Name: "Disco " + string(c) + ":", Path: p, Dir: true})
			}
		}
		h.s.json(map[string]any{"t": "ls", "path": "", "list": out})
		return
	}
	path = filepath.Clean(path)
	es, err := os.ReadDir(path)
	if err != nil {
		h.s.json(map[string]any{"t": "ls", "path": path, "up": parentOf(path), "error": "Cartella non accessibile"})
		return
	}
	for _, e := range es {
		i, err := e.Info()
		if err != nil || strings.HasPrefix(e.Name(), "$") {
			continue
		}
		out = append(out, entry{e.Name(), filepath.Join(path, e.Name()), e.IsDir(), i.Size(), i.ModTime().UnixMilli()})
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Dir != out[b].Dir {
			return out[a].Dir
		}
		return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name)
	})
	more := len(out) > 3000
	if more {
		out = out[:3000]
	}
	h.s.json(map[string]any{"t": "ls", "path": path, "up": parentOf(path), "list": out, "more": more})
}

func parentOf(p string) string {
	if d := filepath.Dir(p); d != p {
		return d
	}
	return ""
}

func (h *fileHub) sendFile(id uint32, path string, stop chan struct{}) error {
	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("file non accessibile")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("non e' un file")
	}
	h.s.json(map[string]any{"t": "fbegin", "id": id, "name": filepath.Base(path), "size": st.Size()})
	hd := binary.BigEndian.AppendUint32(nil, id)
	buf := make([]byte, 24000)
	for {
		select {
		case <-stop:
			return errCancelled
		case <-h.s.done:
			return errClosed
		default:
		}
		if h.s.tr.Buffered() > 256<<10 { // lascia spazio al video
			time.Sleep(4 * time.Millisecond)
			continue
		}
		n, err := f.Read(buf)
		if n > 0 {
			if e := h.s.send('F', hd, buf[:n]); e != nil {
				return e
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("lettura interrotta")
		}
	}
	h.s.json(map[string]any{"t": "fend", "id": id})
	return nil
}

func safeName(n string) string {
	n = filepath.Base(strings.ReplaceAll(n, "/", `\`))
	n = strings.TrimRight(strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`<>:"/\|?*`, r) {
			return '_'
		}
		return r
	}, n), " .")
	if n == "" {
		n = "file"
	}
	return clip(n, 180)
}

func freePath(dir, name string) string {
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	p := filepath.Join(dir, name)
	for i := 2; ; i++ {
		if _, err := os.Lstat(p); os.IsNotExist(err) {
			return p
		}
		p = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", stem, i, ext))
	}
}

func (h *fileHub) begin(m inMsg) error {
	dir := m.Path
	if dir == "" {
		dir = downloadsDir()
	}
	if m.Size < 0 {
		return fmt.Errorf("dimensione non valida")
	}
	f, err := os.CreateTemp(dir, "ponte-*.parziale")
	if err != nil {
		return fmt.Errorf("non posso scrivere in questa cartella")
	}
	u := &upload{f: f, final: filepath.Join(dir, safeName(m.Name)), left: m.Size}
	h.mu.Lock()
	h.ups[m.ID] = u
	h.mu.Unlock()
	h.s.json(map[string]any{"t": "putok", "id": m.ID})
	if m.Size == 0 {
		h.chunk(m.ID, nil)
	}
	return nil
}

func (h *fileHub) chunk(id uint32, b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	u := h.ups[id]
	if u == nil {
		return
	}
	if int64(len(b)) > u.left {
		u.abort()
		delete(h.ups, id)
		go h.fail(id, fmt.Errorf("dati in eccesso"))
		return
	}
	if _, err := u.f.Write(b); err != nil {
		u.abort()
		delete(h.ups, id)
		go h.fail(id, fmt.Errorf("disco pieno o non scrivibile"))
		return
	}
	u.left -= int64(len(b))
	if u.left > 0 {
		go h.s.json(map[string]any{"t": "putack", "id": id, "left": u.left})
		return
	}
	delete(h.ups, id)
	u.f.Close()
	p := freePath(filepath.Dir(u.final), filepath.Base(u.final))
	if err := os.Rename(u.f.Name(), p); err != nil {
		os.Remove(u.f.Name())
		go h.fail(id, fmt.Errorf("salvataggio non riuscito"))
		return
	}
	go h.s.json(map[string]any{"t": "putend", "id": id, "path": p})
}
