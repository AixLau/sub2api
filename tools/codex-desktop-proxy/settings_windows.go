package main

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	optionPerConnection = 75
	optionRefresh       = 37
	optionProxyChanged  = 95
	perConnectionFlags  = 1
	perConnectionPAC    = 4
	proxyDirect         = 1
	proxyManual         = 2
	proxyPAC            = 4
)

var (
	wininet             = windows.NewLazySystemDLL("wininet.dll")
	internetQueryOption = wininet.NewProc("InternetQueryOptionW")
	internetSetOption   = wininet.NewProc("InternetSetOptionW")
	globalFree          = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalFree")
)

// The Value union occupies eight bytes in both supported 64-bit builds.
type connectionOption struct {
	id    uint32
	value uintptr
}

type connectionOptions struct {
	size       uint32
	connection *uint16
	count      uint32
	failed     uint32
	options    *connectionOption
}

type proxySettings struct {
	Flags uint32
	PAC   string
}

func optionList(options []connectionOption) connectionOptions {
	return connectionOptions{
		size:    uint32(unsafe.Sizeof(connectionOptions{})),
		count:   uint32(len(options)),
		options: &options[0],
	}
}

func requirePerUserProxy() error {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `Software\Policies\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check Windows proxy policy: %w", err)
	}
	defer key.Close()
	value, _, err := key.GetIntegerValue("ProxySettingsPerUser")
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read Windows proxy policy: %w", err)
	}
	if value == 0 {
		return errors.New("Windows policy requires machine-wide proxy settings. This installer only changes current-user settings.")
	}
	return nil
}

func readProxySettings() (proxySettings, error) {
	options := []connectionOption{{id: perConnectionFlags}, {id: perConnectionPAC}}
	list := optionList(options)
	size := list.size
	ok, _, err := internetQueryOption.Call(0, optionPerConnection, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&size)))
	runtime.KeepAlive(options)
	if options[1].value != 0 {
		defer globalFree.Call(options[1].value)
	}
	if ok == 0 {
		return proxySettings{}, fmt.Errorf("read Windows proxy settings: %w", err)
	}
	settings := proxySettings{Flags: uint32(options[0].value)}
	if options[1].value != 0 {
		settings.PAC = windows.UTF16PtrToString(*(**uint16)(unsafe.Pointer(&options[1].value)))
	}
	return settings, nil
}

func writeProxySettings(settings proxySettings) error {
	pac, err := windows.UTF16PtrFromString(settings.PAC)
	if err != nil {
		return err
	}
	options := []connectionOption{
		{id: perConnectionPAC, value: uintptr(unsafe.Pointer(pac))},
		{id: perConnectionFlags, value: uintptr(settings.Flags)},
	}
	list := optionList(options)
	ok, _, err := internetSetOption.Call(0, optionPerConnection, uintptr(unsafe.Pointer(&list)), uintptr(list.size))
	runtime.KeepAlive(pac)
	runtime.KeepAlive(options)
	if ok == 0 {
		return fmt.Errorf("save Windows proxy settings: %w", err)
	}
	return refreshProxySettings()
}

func refreshProxySettings() error {
	for _, option := range []uintptr{optionProxyChanged, optionRefresh} {
		ok, _, err := internetSetOption.Call(0, option, 0, 0)
		if ok == 0 {
			return fmt.Errorf("notify Windows of proxy change: %w", err)
		}
	}
	return nil
}

func protectCredential(contents []byte) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(contents)), Data: &contents[0]}
	var output windows.DataBlob
	if err := windows.CryptProtectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	return append([]byte(nil), unsafe.Slice(output.Data, output.Size)...), nil
}

func unprotectCredential(contents []byte) ([]byte, error) {
	if len(contents) == 0 {
		return nil, fmt.Errorf("stored credential is empty")
	}
	input := windows.DataBlob{Size: uint32(len(contents)), Data: &contents[0]}
	var output windows.DataBlob
	if err := windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output); err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(output.Data)))
	plain := unsafe.Slice(output.Data, output.Size)
	defer clear(plain)
	return append([]byte(nil), plain...), nil
}
