package main

import (
	"errors"
	"os"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Named pipe locale fra la finestra (utente) e il motore (servizio).

func pipeInstance(sddl string, first bool) (*os.File, error) {
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = uint32(unsafe.Sizeof(sa))
	n, _ := windows.UTF16PtrFromString(pipeName)
	mode := uint32(windows.PIPE_ACCESS_DUPLEX)
	if first {
		mode |= windows.FILE_FLAG_FIRST_PIPE_INSTANCE // nessun altro programma puo' fingersi il motore
	}
	h, err := windows.CreateNamedPipe(n, mode, windows.PIPE_TYPE_BYTE|windows.PIPE_WAIT|windows.PIPE_REJECT_REMOTE_CLIENTS,
		windows.PIPE_UNLIMITED_INSTANCES, 4096, 4096, 0, &sa)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), pipeName), nil
}

func listenPipe(sddl string, serve func(*os.File)) error {
	first := true
	for {
		f, err := pipeInstance(sddl, first)
		if err != nil {
			return err
		}
		first = false
		err = windows.ConnectNamedPipe(windows.Handle(f.Fd()), nil)
		if err != nil && !errors.Is(err, windows.ERROR_PIPE_CONNECTED) {
			f.Close()
			time.Sleep(200 * time.Millisecond)
			continue
		}
		go func() { defer f.Close(); serve(f) }()
	}
}

func dialPipe() (*os.File, error) {
	n, _ := windows.UTF16PtrFromString(pipeName)
	for i := 0; ; i++ {
		// SECURITY_ANONYMOUS: chi sta dall'altra parte non puo' agire a nome nostro.
		h, err := windows.CreateFile(n, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
			windows.SECURITY_SQOS_PRESENT|windows.SECURITY_ANONYMOUS, 0)
		if err == nil {
			return os.NewFile(uintptr(h), pipeName), nil
		}
		if i >= 20 || !errors.Is(err, windows.ERROR_PIPE_BUSY) && !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
			return nil, err
		}
		time.Sleep(100 * time.Millisecond)
	}
}
