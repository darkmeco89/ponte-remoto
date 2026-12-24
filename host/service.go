package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

/*
#include "native.h"
*/
import "C"

// "Accesso completo": un servizio Windows tiene acceso il motore nella sessione della
// console, cosi' il telefono vede anche la schermata di login e le finestre UAC.
// Lo installa solo l'utente dalla finestra, con conferma UAC, e si rimuove da li'.

const (
	svcName  = "PonteRemoto"
	pipeName = `\\.\pipe\PonteRemoto`
	sasEvent = `Global\PonteRemotoSAS`
	polKey   = `SOFTWARE\Microsoft\Windows\CurrentVersion\Policies\System`
	appKey   = `SOFTWARE\PonteRemoto`
)

func installDir() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		p = `C:\Program Files`
	}
	return filepath.Join(p, "Ponte Remoto")
}
func serviceData() string  { return filepath.Join(installDir(), "dati") }
func installedExe() string { return filepath.Join(installDir(), "PonteRemoto.exe") }

func serviceInstalled() bool {
	h, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return false
	}
	defer windows.CloseServiceHandle(h)
	n, _ := windows.UTF16PtrFromString(svcName)
	s, err := windows.OpenService(h, n, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return false
	}
	windows.CloseServiceHandle(s)
	return true
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err = io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func lockDown(dir string) error {
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// install gira con privilegi di amministratore.
func install(ownerSID, fromDir string) error {
	if _, err := windows.StringToSid(ownerSID); err != nil {
		return err
	}
	if serviceInstalled() {
		if err := uninstall(false); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(serviceData(), 0755); err != nil {
		return err
	}
	if err := lockDown(serviceData()); err != nil {
		return fmt.Errorf("protezione della cartella: %w", err)
	}
	me, err := os.Executable()
	if err != nil {
		return err
	}
	if !strings.EqualFold(me, installedExe()) {
		// Un exe in uso non si sovrascrive ma si puo' rinominare: cosi' funziona anche l'aggiornamento.
		os.Remove(installedExe() + ".vecchio")
		os.Rename(installedExe(), installedExe()+".vecchio")
		if err := copyFile(me, installedExe()); err != nil {
			return err
		}
	}
	// Stessi ID e password di prima, cosi' il telefono resta abbinato.
	if _, err := os.Stat(cfgPath(serviceData())); err != nil && fromDir != "" {
		if c, err := loadConfig(fromDir, false); err == nil {
			if err := saveConfig(serviceData(), c, true); err != nil {
				return err
			}
		}
	}
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, appKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	k.SetStringValue("Owner", ownerSID)
	k.Close()
	enableSAS()
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.CreateService(svcName, installedExe(), mgr.Config{StartType: mgr.StartAutomatic, DisplayName: appName,
		Description: "Permette al tuo telefono di controllare questo PC. Si disattiva dalla finestra di Ponte Remoto."}, "--service")
	if err != nil {
		return err
	}
	defer s.Close()
	s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second}}, 86400)
	if r, _, err := registry.CreateKey(registry.LOCAL_MACHINE, runKey, registry.SET_VALUE); err == nil {
		r.SetStringValue(appName, `"`+installedExe()+`" --tray`) // la finestra resta visibile nell'area di notifica
		r.Close()
	}
	return s.Start()
}

// Windows ignora Ctrl+Alt+Canc inviato dai programmi se questa regola non lo permette.
func enableSAS() {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, polKey, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	a, _, _ := registry.CreateKey(registry.LOCAL_MACHINE, appKey, registry.SET_VALUE)
	defer a.Close()
	if v, _, err := k.GetIntegerValue("SoftwareSASGeneration"); err == nil {
		if v&1 == 1 {
			return
		}
		a.SetDWordValue("SASPrima", uint32(v))
	} else {
		a.SetDWordValue("SASPrima", 0xffffffff)
	}
	k.SetDWordValue("SoftwareSASGeneration", 1)
}

func restoreSAS() {
	a, err := registry.OpenKey(registry.LOCAL_MACHINE, appKey, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer a.Close()
	v, _, err := a.GetIntegerValue("SASPrima")
	if err != nil {
		return
	}
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, polKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if v == 0xffffffff {
		k.DeleteValue("SoftwareSASGeneration")
	} else {
		k.SetDWordValue("SoftwareSASGeneration", uint32(v))
	}
}

func uninstall(clean bool) error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	if err != nil {
		return err
	}
	s.Control(svc.Stop)
	for i := 0; i < 50; i++ {
		if st, err := s.Query(); err != nil || st.State == svc.Stopped {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	err = s.Delete()
	s.Close()
	if err != nil {
		return err
	}
	for i := 0; i < 30 && serviceInstalled(); i++ {
		time.Sleep(200 * time.Millisecond)
	}
	if clean {
		restoreSAS()
		registry.DeleteKey(registry.LOCAL_MACHINE, appKey)
		if r, err := registry.OpenKey(registry.LOCAL_MACHINE, runKey, registry.SET_VALUE); err == nil {
			r.DeleteValue(appName)
			r.Close()
		}
	}
	return nil
}

// elevate rilancia questo programma con la richiesta UAC e aspetta l'esito.
func elevate(args ...string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	for i, a := range args {
		args[i] = windows.EscapeArg(a)
	}
	code, err := shellRunAs(exe, strings.Join(args, " "))
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("operazione non riuscita (codice %d)", code)
	}
	return nil
}

type shellExecInfo struct {
	size                    uint32
	mask                    uint32
	hwnd                    uintptr
	verb, file, params, dir *uint16
	show                    int32
	inst, idlist            uintptr
	class                   *uint16
	hkey                    uintptr
	hotkey                  uint32
	icon                    uintptr
	process                 windows.Handle
}

func shellRunAs(exe, params string) (uint32, error) {
	v, _ := windows.UTF16PtrFromString("runas")
	f, _ := windows.UTF16PtrFromString(exe)
	p, _ := windows.UTF16PtrFromString(params)
	i := shellExecInfo{mask: 0x40, verb: v, file: f, params: p, show: 1} // SEE_MASK_NOCLOSEPROCESS
	i.size = uint32(unsafe.Sizeof(i))
	r, _, err := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW").Call(uintptr(unsafe.Pointer(&i)))
	if r == 0 {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return 0, errors.New("autorizzazione annullata")
		}
		return 0, err
	}
	if i.process == 0 {
		return 0, nil
	}
	defer windows.CloseHandle(i.process)
	windows.WaitForSingleObject(i.process, windows.INFINITE)
	var code uint32
	err = windows.GetExitCodeProcess(i.process, &code)
	return code, err
}

// ---- servizio: avvia il motore nella sessione della console ----

type service struct{}

func (service) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	job := jobHandle()
	stop := make(chan struct{})
	finished := make(chan struct{})
	go func() { defer close(finished); superviseAgent(job, stop) }()
	go sasLoop(stop)
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for r := range req {
		switch r.Cmd {
		case svc.Interrogate:
			st <- r.CurrentStatus
		case svc.Stop, svc.Shutdown:
			st <- svc.Status{State: svc.StopPending}
			close(stop)
			<-finished
			return false, 0
		}
	}
	return false, 0
}

func superviseAgent(job windows.Handle, stop chan struct{}) {
	var proc windows.Handle
	cur := uint32(0xffffffff)
	kill := func() {
		if proc != 0 {
			windows.TerminateProcess(proc, 0)
			windows.WaitForSingleObject(proc, 3000)
			windows.CloseHandle(proc)
			proc = 0
		}
	}
	defer kill()
	for {
		sess := windows.WTSGetActiveConsoleSessionId()
		if proc != 0 {
			if ev, _ := windows.WaitForSingleObject(proc, 0); ev == windows.WAIT_OBJECT_0 || sess != cur {
				kill()
			}
		}
		if proc == 0 && sess != 0xffffffff {
			p, err := startInSession(job, sess)
			if err != nil {
				log.Print("avvio del motore: ", err)
			} else {
				proc, cur = p, sess
			}
		}
		select {
		case <-stop:
			return
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func startInSession(job windows.Handle, sess uint32) (windows.Handle, error) {
	var me, tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ALL_ACCESS, &me); err != nil {
		return 0, err
	}
	defer me.Close()
	if err := windows.DuplicateTokenEx(me, windows.MAXIMUM_ALLOWED, nil, windows.SecurityIdentification, windows.TokenPrimary, &tok); err != nil {
		return 0, err
	}
	defer tok.Close()
	if err := windows.SetTokenInformation(tok, windows.TokenSessionId, (*byte)(unsafe.Pointer(&sess)), 4); err != nil {
		return 0, fmt.Errorf("sessione: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, err
	}
	cmd, _ := windows.UTF16PtrFromString(windows.ComposeCommandLine([]string{exe, "--agent"}))
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, nil, cmd, nil, nil, false, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	windows.AssignProcessToJobObject(job, pi.Process)
	return pi.Process, nil
}

func sasLoop(stop chan struct{}) {
	n, _ := windows.UTF16PtrFromString(sasEvent)
	// Senza descrittore esplicito, solo SYSTEM e amministratori possono usare l'evento.
	h, err := windows.CreateEvent(nil, 0, 0, n)
	if h == 0 {
		log.Print("evento SAS: ", err)
		return
	}
	defer windows.CloseHandle(h)
	for {
		select {
		case <-stop:
			return
		default:
		}
		if ev, _ := windows.WaitForSingleObject(h, 500); ev == windows.WAIT_OBJECT_0 {
			C.send_sas()
		}
	}
}

func requestSAS() bool {
	n, _ := windows.UTF16PtrFromString(sasEvent)
	h, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, n)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h) == nil
}

// lockAsUser: dal servizio, il blocco va chiesto come utente collegato.
func lockAsUser() {
	t, done := userToken()
	defer done()
	c := exec.Command(sysExe("rundll32.exe"), "user32.dll,LockWorkStation")
	hideWindow(c)
	c.SysProcAttr.Token = syscallToken(t)
	if err := c.Run(); err != nil {
		log.Print("blocco: ", err)
	}
}

// ---- dialogo tra finestra e motore del servizio ----

func servePipe(e *Engine) error {
	sddl := "D:P(A;;GA;;;SY)"
	if k, err := registry.OpenKey(registry.LOCAL_MACHINE, appKey, registry.QUERY_VALUE); err == nil {
		if sid, _, err := k.GetStringValue("Owner"); err == nil {
			if _, err := windows.StringToSid(sid); err == nil {
				sddl += "(A;;GRGW;;;" + sid + ")" // solo chi l'ha installato vede la password
			}
		}
		k.Close()
	}
	return listenPipe(sddl, func(c *os.File) {
		sc := bufio.NewScanner(c)
		for sc.Scan() {
			var r struct {
				State State  `json:"state"`
				Err   string `json:"err"`
			}
			if cmd := sc.Text(); cmd != "state" {
				if err := e.Do(cmd); err != nil {
					r.Err = err.Error()
				}
			}
			r.State, _ = e.State()
			b, _ := json.Marshal(r)
			if _, err := c.Write(append(b, '\n')); err != nil {
				return
			}
		}
	})
}

type remoteEngine struct {
	c *os.File
	r *bufio.Reader
}

func dialEngine() (*remoteEngine, error) {
	c, err := dialPipe()
	if err != nil {
		return nil, err
	}
	return &remoteEngine{c, bufio.NewReader(c)}, nil
}

func (r *remoteEngine) ask(cmd string) (State, error) {
	type reply struct {
		s   State
		err error
	}
	ch := make(chan reply, 1)
	go func() {
		var v struct {
			State State  `json:"state"`
			Err   string `json:"err"`
		}
		_, err := r.c.Write([]byte(cmd + "\n"))
		var l []byte
		if err == nil {
			l, err = r.r.ReadBytes('\n')
		}
		if err == nil {
			err = json.Unmarshal(l, &v)
		}
		if err == nil && v.Err != "" {
			err = errors.New(v.Err)
		}
		ch <- reply{v.State, err}
	}()
	select {
	case v := <-ch:
		return v.s, v.err
	case <-time.After(10 * time.Second):
		return State{}, errors.New("il servizio non risponde")
	}
}
func (r *remoteEngine) State() (State, error) { return r.ask("state") }
func (r *remoteEngine) Do(cmd string) error   { _, err := r.ask(cmd); return err }
func (r *remoteEngine) Close()                { go r.c.Close() }
