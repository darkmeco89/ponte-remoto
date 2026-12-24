// Ponte Remoto: controlla il tuo PC dal tuo telefono.
package main

/*
#include <string.h>
#include <stdlib.h>
#include "native.h"
*/
import "C"

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

func init() { runtime.LockOSThread() }

func syscallToken(t windows.Token) syscall.Token { return syscall.Token(t) }

func userDir() string {
	if d := os.Getenv("PONTE_DATI"); d != "" {
		return d
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = "."
	}
	return filepath.Join(d, "PonteRemoto")
}

func logTo(dir string) {
	os.MkdirAll(dir, 0700)
	p := filepath.Join(dir, "registro.txt")
	if s, err := os.Stat(p); err == nil && s.Size() > 1<<20 {
		os.Rename(p, p+".vecchio")
	}
	if f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600); err == nil {
		log.SetOutput(f)
	}
}

func main() {
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "--service":
		logTo(serviceData())
		if err := svc.Run(svcName, service{}); err != nil {
			log.Print(err)
		}
	case "--agent":
		if !isSystem() && !testBuild {
			os.Exit(2)
		}
		logTo(serviceData())
		e, err := newEngine(serviceData(), true)
		if err != nil {
			log.Fatal(err)
		}
		log.Print("pipe: ", servePipe(e))
	case "--install":
		if len(os.Args) != 4 {
			os.Exit(2)
		}
		logTo(os.Args[3])
		if err := install(os.Args[2], os.Args[3]); err != nil {
			log.Print("installazione: ", err)
			os.Exit(1)
		}
	case "--uninstall":
		if err := uninstall(true); err != nil {
			os.Exit(1)
		}
	default:
		runGUI(mode == "--tray")
	}
}

// ---- finestra ----

// buildNo cresce a ogni versione: serve ad aggiornare il servizio installato.
var buildNo = "7"

const appVer = "1.4.0"

func olderBuild(b string) bool {
	mine, _ := strconv.Atoi(buildNo)
	n, _ := strconv.Atoi(b) // vuoto nelle prime versioni: vale 0
	return n < mine
}

type app struct {
	mu   sync.Mutex
	ctl  Controller
	busy bool
	upg  bool // aggiornamento del servizio gia' proposto
}

var ui app

func runGUI(hidden bool) {
	replaced := false
	n, _ := windows.UTF16PtrFromString(`Local\PonteRemotoFinestra`)
	for i := 0; ; i++ {
		h, err := windows.CreateMutex(nil, false, n)
		if err != windows.ERROR_ALREADY_EXISTS {
			break
		}
		windows.CloseHandle(h)
		// Se gira una versione piu' vecchia le si chiede di chiudersi e si prende il suo posto:
		// cosi' ci si aggiorna anche da lontano, e il telefono si ricollega da solo.
		b, _ := strconv.Atoi(buildNo)
		if i == 0 && C.gui_replace_older(C.int(b)) == 0 || i > 60 {
			C.gui_activate_existing()
			return
		}
		time.Sleep(200 * time.Millisecond)
		replaced = true
	}
	logTo(userDir())
	if replaced && autostartOn() {
		setAutostart(true) // all'avvio di Windows deve partire questo exe, non il vecchio
	}
	go func() {
		ui.attach()
		for {
			ui.refresh()
			time.Sleep(500 * time.Millisecond)
		}
	}()
	if b, err := strconv.Atoi(buildNo); err == nil {
		C.gui_build(C.int(b))
	}
	h := C.int(0)
	if hidden {
		h = 1
	}
	C.gui_run(h)
	ui.mu.Lock()
	if ui.ctl != nil {
		ui.ctl.Close()
	}
}

// attach usa il motore del servizio se e' installato, altrimenti ne avvia uno qui.
func (a *app) attach() {
	for i := 0; ; i++ {
		var c Controller
		var err error
		if serviceInstalled() {
			c, err = asCtl(dialEngine())
		} else {
			c, err = asCtl(newEngine(userDir(), false))
		}
		if err == nil {
			// Il servizio installato e' piu' vecchio di questo programma: si aggiorna, con conferma UAC.
			if st, e := c.State(); e == nil && st.Service && olderBuild(st.Build) && !a.upg {
				a.upg = true
				c.Close()
				if err := elevate("--install", currentSID(), userDir()); err != nil {
					log.Print("aggiornamento del servizio: ", err)
				}
				continue
			}
			a.mu.Lock()
			a.ctl = c
			a.mu.Unlock()
			return
		}
		if i%20 == 0 {
			log.Print("motore non disponibile: ", err)
		}
		time.Sleep(time.Second)
	}
}

func asCtl[T Controller](c T, err error) (Controller, error) {
	if err != nil {
		return nil, err
	}
	return c, nil
}

func put(dst []C.char, s string) {
	b := []byte(clip(s, len(dst)/3))
	if len(s) < len(dst) {
		b = []byte(s)
	}
	for i := range dst {
		dst[i] = 0
	}
	for i, c := range b {
		dst[i] = C.char(c)
	}
}

func b2i(b bool) C.int {
	if b {
		return 1
	}
	return 0
}

func (a *app) refresh() {
	a.mu.Lock()
	ctl, busy := a.ctl, a.busy
	var g C.GuiState
	g.busy = b2i(busy)
	if ctl == nil {
		a.mu.Unlock()
		put(g.status[:], "Avvio in corso…")
		g.kind = 1
		C.gui_set(&g)
		return
	}
	s, err := ctl.State()
	if err != nil && !busy {
		a.ctl = nil
		ctl.Close()
		a.mu.Unlock()
		a.attach()
		return
	}
	a.mu.Unlock()
	put(g.id[:], s.ID)
	put(g.pw[:], s.Password)
	put(g.client[:], s.Client)
	g.clients = C.int(s.Clients)
	put(g.asking[:], s.Asking)
	g.enabled, g.awake, g.service, g.confirm = b2i(s.Enabled), b2i(s.Awake), b2i(s.Service), b2i(s.Confirm)
	g.autostart = b2i(s.Service || autostartOn())
	switch {
	case s.Client != "":
		g.kind = 3
		via := "collegamento diretto"
		if s.Via == "riserva" {
			via = "collegamento di riserva"
		}
		if s.Clients > 1 {
			put(g.status[:], fmt.Sprintf("%d dispositivi stanno controllando il PC", s.Clients))
		} else {
			put(g.status[:], s.Client+" sta controllando il PC · "+via)
		}
	case !s.Enabled:
		put(g.status[:], "Accesso disattivato")
	case s.Online:
		g.kind = 2
		put(g.status[:], "Pronto: puoi collegarti dal telefono")
	default:
		g.kind = 1
		put(g.status[:], "Collegamento a Internet in corso…")
	}
	C.gui_set(&g)
}

const (
	cmdNewPass = iota + 1
	cmdEnable
	cmdAwake
	cmdService
	cmdAutostart
	cmdKick
	cmdConfirm
	cmdAccept
	cmdReject
)

func showErr(err error) {
	p := C.CString(err.Error())
	defer C.free(unsafe.Pointer(p))
	C.gui_error(p)
}

//export goCommand
func goCommand(id C.int) { go ui.command(int(id)) }

func (a *app) command(id int) {
	names := map[int]string{cmdNewPass: "newpass", cmdEnable: "enable", cmdAwake: "awake", cmdKick: "kick",
		cmdConfirm: "confirm", cmdAccept: "accept", cmdReject: "reject"}
	switch id {
	case cmdAutostart:
		if err := setAutostart(!autostartOn()); err != nil {
			showErr(err)
		}
	case cmdService:
		a.mu.Lock()
		if a.busy {
			a.mu.Unlock()
			return
		}
		a.busy = true
		a.mu.Unlock()
		a.refresh()
		on := !serviceInstalled()
		var err error
		if on {
			err = elevate("--install", currentSID(), userDir())
		} else {
			err = elevate("--uninstall")
		}
		a.mu.Lock()
		a.busy = false
		if err == nil && a.ctl != nil {
			a.ctl.Close()
			a.ctl = nil
		}
		a.mu.Unlock()
		if err != nil {
			showErr(err)
		} else {
			if on {
				setAutostart(false) // ci pensa il servizio
			}
			a.attach()
		}
	default:
		a.mu.Lock()
		c := a.ctl
		var err error
		if c != nil {
			err = c.Do(names[id])
		}
		a.mu.Unlock()
		if err != nil {
			showErr(err)
		}
	}
	a.refresh()
}
