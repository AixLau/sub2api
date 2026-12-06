package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	binaryName    = "AixLauCodexForwarder.exe"
	startupPath   = `Software\Microsoft\Windows\CurrentVersion\Run`
	startupValue  = "AixLau Codex Desktop Proxy"
	stopEventName = `Local\AixLauCodexDesktopProxyStop`
)

var desktopSettings = proxySettings{Flags: proxyDirect | proxyPAC, PAC: pacURL}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("Usage: AixLauCodexDesktopSetup.exe install | status | uninstall")
	}
	data, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	directory := filepath.Join(data, "AixLau", "CodexDesktopProxy")
	if os.Args[1] == "serve" {
		return daemon(directory)
	}
	key, _, err := registry.CreateKey(registry.CURRENT_USER, startupPath, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("open current-user startup settings: %w", err)
	}
	defer key.Close()
	switch os.Args[1] {
	case "install":
		return install(directory, key)
	case "uninstall":
		return uninstall(directory, key)
	case "status":
		return status(directory, key)
	default:
		return errors.New("Usage: AixLauCodexDesktopSetup.exe install | status | uninstall")
	}
}

func install(directory string, key registry.Key) (err error) {
	if err := requirePerUserProxy(); err != nil {
		return err
	}
	startup, _, err := key.GetStringValue(startupValue)
	if err == nil && startup == startupCommand(directory) {
		if err := status(directory, key); err != nil {
			return fmt.Errorf("existing installation needs attention: %w", err)
		}
		fmt.Println("Desktop proxy is already installed and active.")
		return nil
	}
	if !errors.Is(err, registry.ErrNotExist) {
		return errors.New("The desktop proxy startup entry already exists or could not be read. Run Uninstall.cmd first.")
	}
	previous, err := readProxySettings()
	if err != nil {
		return err
	}
	if previous.Flags&(proxyManual|proxyPAC) != 0 {
		return errors.New("An existing Windows manual proxy or setup script is active. Pause it before running setup.")
	}
	listener, err := net.Listen("tcp4", listenAddress)
	if err != nil {
		return fmt.Errorf("local port %s is already in use: %w", listenAddress, err)
	}
	if err := listener.Close(); err != nil {
		return err
	}
	credentials, err := enrollmentCredential()
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			if revokeErr := releaseDevice(credentials); revokeErr != nil {
				err = errors.Join(err, fmt.Errorf("revoke unused device: %w; remove it from the AixLau device list", revokeErr))
			}
		}
	}()
	dialer, err := credentialDialer(credentials)
	if err != nil {
		return err
	}
	if err := checkUpstream(dialer); err != nil {
		return err
	}
	encrypted, err := protectCredential([]byte(credentials))
	if err != nil {
		return fmt.Errorf("encrypt desktop proxy credential: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(directory), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return fmt.Errorf("create desktop proxy directory (run Uninstall.cmd if already installed): %w", err)
	}
	started := false
	defer func() {
		if !committed {
			if started {
				err = errors.Join(err, uninstall(directory, key))
			} else {
				err = errors.Join(err, removeDesktopProxyFiles(directory))
			}
		}
	}()
	settingsJSON, err := json.Marshal(previous)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, "previous-proxy.json"), settingsJSON, 0600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(directory, "credential.dpapi"), encrypted, 0600); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program, err := os.ReadFile(filepath.Join(filepath.Dir(self), binaryName))
	if err != nil {
		return err
	}
	destination := filepath.Join(directory, binaryName)
	if err := os.WriteFile(destination, program, 0700); err != nil {
		return err
	}
	command := exec.Command(destination, "serve")
	command.SysProcAttr = &windows.SysProcAttr{CreationFlags: windows.DETACHED_PROCESS, HideWindow: true}
	if err := command.Start(); err != nil {
		return err
	}
	started = true
	for i := 0; i < 30 && localHealth() != nil; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if err := localHealth(); err != nil {
		return fmt.Errorf("start desktop proxy forwarder: %w", err)
	}
	if err := key.SetStringValue(startupValue, startupCommand(directory)); err != nil {
		return err
	}
	if err := writeProxySettings(desktopSettings); err != nil {
		return err
	}
	if err := status(directory, key); err != nil {
		return err
	}
	committed = true
	fmt.Println("Installed. Fully quit Codex, then open it from its original icon.")
	return nil
}

func startupCommand(directory string) string {
	return `"` + filepath.Join(directory, binaryName) + `" serve`
}

func status(directory string, key registry.Key) error {
	current, err := readProxySettings()
	if err != nil {
		return err
	}
	startup, _, err := key.GetStringValue(startupValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	installed := startup == startupCommand(directory)
	active := current.PAC == pacURL && current.Flags&proxyPAC != 0 && current.Flags&proxyManual == 0
	healthErr := localHealth()
	fmt.Printf("Startup entry: %t\nWindows PAC active: %t\nForwarder listening: %t\n", installed, active, healthErr == nil)
	fmt.Printf("Log: %s\n", filepath.Join(directory, "proxy.log"))
	if !installed || !active || healthErr != nil {
		return errors.New("Desktop proxy is not fully active.")
	}
	return nil
}

func uninstall(directory string, key registry.Key) error {
	startup, _, err := key.GetStringValue(startupValue)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	current, err := readProxySettings()
	if err != nil {
		return err
	}
	if current.PAC == pacURL {
		if err := requirePerUserProxy(); err != nil {
			return err
		}
		previous, err := savedProxySettings(directory)
		if err != nil {
			return fmt.Errorf("restore prior proxy settings: %w", err)
		}
		if err := writeProxySettings(previous); err != nil {
			return err
		}
	}
	if startup == startupCommand(directory) {
		if err := key.DeleteValue(startupValue); err != nil {
			return err
		}
	}
	if err := stopDaemon(); err != nil {
		return err
	}
	if err := removeDesktopProxyFiles(directory); err != nil {
		return err
	}
	fmt.Println("Desktop proxy removed.")
	return nil
}

func removeDesktopProxyFiles(directory string) error {
	for _, name := range []string{binaryName, "credential.dpapi", "proxy.log", "previous-proxy.json"} {
		var err error
		for attempt := 0; attempt < 20; attempt++ {
			err = os.Remove(filepath.Join(directory, name))
			if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(directory); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func stopDaemon() error {
	name := windows.StringToUTF16Ptr(stopEventName)
	stop, err := windows.OpenEvent(windows.EVENT_MODIFY_STATE, false, name)
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(stop)
	if err := windows.SetEvent(stop); err != nil {
		return err
	}
	for i := 0; i < 30; i++ {
		if localHealth() != nil {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("The desktop proxy forwarder did not stop.")
}

func enrollmentCredential() (string, error) {
	line, err := bufio.NewReader(io.LimitReader(os.Stdin, 96)).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read desktop proxy setup code: %w", err)
	}
	return redeemSetupCode(context.Background(), strings.TrimSpace(line))
}

func credentialDialer(credential string) (tunnelDialer, error) {
	username, token, ok := strings.Cut(credential, ":")
	if !ok || !validDeviceCredential(username, token) {
		return tunnelDialer{}, errors.New("A desktop proxy device grant is required.")
	}
	return newTunnelDialer(username, token), nil
}

func checkUpstream(dialer tunnelDialer) error {
	const target = "ab.chatgpt.com"
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	conn, _, err := dialer.open(ctx, target+":443")
	if err != nil {
		return err
	}
	defer conn.Close()
	if err := tls.Client(conn, &tls.Config{ServerName: target, MinVersion: tls.VersionTLS12}).HandshakeContext(ctx); err != nil {
		return fmt.Errorf("verify the official HTTPS endpoint through 222: %w", err)
	}
	return nil
}

func daemon(directory string) error {
	stop, err := windows.CreateEvent(nil, 1, 0, windows.StringToUTF16Ptr(stopEventName))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		_ = windows.CloseHandle(stop)
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(stop)
	file, err := os.OpenFile(filepath.Join(directory, "proxy.log"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	log.SetOutput(file)
	defer log.SetOutput(os.Stderr)
	result := make(chan error, 2)
	go func() {
		_, err := windows.WaitForSingleObject(stop, windows.INFINITE)
		result <- err
	}()
	go func() { result <- runForwarder(directory) }()
	return <-result
}

func runForwarder(directory string) error {
	encrypted, err := os.ReadFile(filepath.Join(directory, "credential.dpapi"))
	if err != nil {
		log.Print(err)
		return err
	}
	cleartext, err := unprotectCredential(encrypted)
	if err != nil {
		log.Print(err)
		return err
	}
	dialer, err := credentialDialer(string(cleartext))
	clear(cleartext)
	if err != nil {
		log.Print(err)
		return err
	}
	err = serveProxy(dialer, func() {
		if err := restorePACOnLogon(directory); err != nil {
			log.Printf("Windows PAC: %v", err)
		}
	})
	log.Print(err)
	return err
}

func restorePACOnLogon(directory string) error {
	key, err := registry.OpenKey(registry.CURRENT_USER, startupPath, registry.QUERY_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	value, _, err := key.GetStringValue(startupValue)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	} // Initial installation is still in progress.
	if err != nil {
		return err
	}
	if value != startupCommand(directory) {
		return nil
	}
	if err := requirePerUserProxy(); err != nil {
		return err
	}
	current, err := readProxySettings()
	if err != nil || current == desktopSettings {
		return err
	}
	previous, err := savedProxySettings(directory)
	if err != nil {
		return err
	}
	if current != previous {
		return errors.New("proxy settings changed since installation; leaving them in place")
	}
	return writeProxySettings(desktopSettings)
}

func savedProxySettings(directory string) (proxySettings, error) {
	var settings proxySettings
	data, err := os.ReadFile(filepath.Join(directory, "previous-proxy.json"))
	if err != nil {
		return settings, err
	}
	err = json.Unmarshal(data, &settings)
	return settings, err
}
