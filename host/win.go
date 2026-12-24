package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const appName = "Ponte Remoto"

func protect(b []byte, machine bool) ([]byte, error) {
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	fl := uint32(windows.CRYPTPROTECT_UI_FORBIDDEN)
	if machine {
		fl |= windows.CRYPTPROTECT_LOCAL_MACHINE
	}
	if err := windows.CryptProtectData(&in, nil, nil, 0, nil, fl, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func unprotect(b []byte) ([]byte, error) {
	if len(b) == 0 {
		return nil, errors.New("vuoto")
	}
	in := windows.DataBlob{Size: uint32(len(b)), Data: &b[0]}
	var out windows.DataBlob
	if err := windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func hideWindow(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

var jobHandle = func() func() windows.Handle {
	var h windows.Handle
	return func() windows.Handle {
		if h == 0 {
			h, _ = windows.CreateJobObject(nil, nil)
			info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
			info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
			windows.SetInformationJobObject(h, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
		}
		return h
	}
}()

// killWithParent: se il programma si chiude, si chiude anche il tunnel.
func killWithParent(c *exec.Cmd) {
	h, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid))
	if err == nil {
		windows.AssignProcessToJobObject(jobHandle(), h)
		windows.CloseHandle(h)
	}
}

func sysExe(n string) string {
	d, err := windows.GetSystemDirectory()
	if err != nil {
		d = `C:\Windows\System32`
	}
	return filepath.Join(d, n)
}

func hostName() string { n, _ := os.Hostname(); return n }

func isSystem() bool {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	return err == nil && u.User.Sid.IsWellKnown(windows.WinLocalSystemSid)
}

func currentSID() string {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return ""
	}
	return u.User.Sid.String()
}

// userToken: l'utente collegato, anche quando il motore gira come servizio.
func userToken() (windows.Token, func()) {
	if isSystem() {
		var t windows.Token
		if windows.WTSQueryUserToken(windows.WTSGetActiveConsoleSessionId(), &t) == nil {
			return t, func() { t.Close() }
		}
	}
	return windows.GetCurrentProcessToken(), func() {}
}

func userFolders() [][2]string {
	t, done := userToken()
	defer done()
	var out [][2]string
	for _, k := range []struct {
		n  string
		id *windows.KNOWNFOLDERID
	}{{"Desktop", windows.FOLDERID_Desktop}, {"Download", windows.FOLDERID_Downloads}, {"Documenti", windows.FOLDERID_Documents}, {"Immagini", windows.FOLDERID_Pictures}} {
		if p, err := t.KnownFolderPath(k.id, windows.KF_FLAG_DEFAULT); err == nil && p != "" {
			out = append(out, [2]string{k.n, p})
		}
	}
	return out
}

func downloadsDir() string {
	t, done := userToken()
	defer done()
	if p, err := t.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DEFAULT); err == nil && p != "" {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	h, _ := os.UserHomeDir()
	return h
}

// ---- avvio con Windows (modalita' portatile) ----

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func autostartOn() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(appName)
	return err == nil
}

func setAutostart(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		return k.DeleteValue(appName)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(appName, `"`+exe+`" --tray`)
}
