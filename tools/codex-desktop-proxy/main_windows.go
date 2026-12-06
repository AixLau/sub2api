package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/term"
)

const (
	binaryName    = "AixLauCodexForwarder.exe"
	startupPath   = `Software\Microsoft\Windows\CurrentVersion\Run`
	startupValue  = "AixLau Codex Desktop Pilot"
	stopEventName = `Local\AixLauCodexDesktopPilotStop`
)

var pilotSettings = proxySettings{Flags: proxyDirect | proxyPAC, PAC: pacURL}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	if len(os.Args) != 2 {
		return errors.New("Usage: AixLauCodexPilot.exe install | status | uninstall")
	}
	data, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	directory := filepath.Join(data, "AixLau", "CodexDesktopPilot")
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
		return errors.New("Usage: AixLauCodexPilot.exe install | status | uninstall")
	}
}

func install(directory string, key registry.Key) (err error) {
	if err := requirePerUserProxy(); err != nil {
		return err
	}
	previous, err := readProxySettings()
	if err != nil {
		return err
	}
	if previous.Flags&(proxyManual|proxyPAC) != 0 {
		return errors.New("Turn off the existing Windows manual proxy or setup script before installing the pilot.")
	}
	if _, _, err := key.GetStringValue(startupValue); !errors.Is(err, registry.ErrNotExist) {
		return errors.New("The pilot startup entry already exists or could not be read. Run Uninstall.cmd first.")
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
	dialer, err := credentialDialer(credentials)
	if err != nil {
		return err
	}
	if err := checkUpstream(dialer); err != nil {
		return err
	}
	encrypted, err := protectCredential([]byte(credentials))
	if err != nil {
		return fmt.Errorf("encrypt pilot credential: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(directory), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(directory, 0700); err != nil {
		return fmt.Errorf("create pilot directory (run Uninstall.cmd if already installed): %w", err)
	}
	started := false
	committed := false
	defer func() {
		if !committed {
			if started {
				err = errors.Join(err, uninstall(directory, key))
			} else {
				err = errors.Join(err, removePilotFiles(directory))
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
		return fmt.Errorf("start pilot forwarder: %w", err)
	}
	if err := key.SetStringValue(startupValue, startupCommand(directory)); err != nil {
		return err
	}
	if err := writeProxySettings(pilotSettings); err != nil {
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
		return errors.New("Pilot is not fully active.")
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
		contents, err := os.ReadFile(filepath.Join(directory, "previous-proxy.json"))
		if err != nil {
			return fmt.Errorf("restore prior proxy settings: %w", err)
		}
		var previous proxySettings
		if err := json.Unmarshal(contents, &previous); err != nil {
			return err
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
	if err := removePilotFiles(directory); err != nil {
		return err
	}
	fmt.Println("Pilot removed.")
	return nil
}

func removePilotFiles(directory string) error {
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
	return errors.New("The pilot forwarder did not stop.")
}

func enrollmentCredential() (string, error) {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return "", err
		}
		home = filepath.Join(home, ".codex")
	}
	if file, err := os.Open(filepath.Join(home, ".env")); err == nil {
		defer file.Close()
		lines := bufio.NewScanner(file)
		for lines.Scan() {
			key, value, found := strings.Cut(strings.TrimPrefix(strings.TrimSpace(lines.Text()), "\ufeff"), "=")
			if !found || key != "HTTPS_PROXY" {
				continue
			}
			address, err := url.Parse(strings.Trim(strings.TrimSpace(value), `"'`))
			if err == nil && address.Scheme == "https" && address.Host == upstreamAddr && address.User != nil {
				if password, ok := address.User.Password(); ok {
					credential := address.User.Username() + ":" + password
					if _, err := credentialDialer(credential); err == nil {
						fmt.Println("Using the existing 222 test credential from the Codex configuration.")
						return credential, nil
					}
				}
			}
		}
		if err := lines.Err(); err != nil {
			return "", err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	fmt.Print("222 proxy username: ")
	username, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil {
		return "", err
	}
	fmt.Print("222 proxy password: ")
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	fmt.Println()
	if err != nil {
		return "", err
	}
	defer clear(password)
	return strings.TrimSpace(username) + ":" + string(password), nil
}

func credentialDialer(credential string) (tunnelDialer, error) {
	username, password, ok := strings.Cut(credential, ":")
	if !ok || !strings.HasPrefix(username, "codex-win-test-") || password == "" {
		return tunnelDialer{}, errors.New("A 222 Codex pilot credential is required.")
	}
	return newTunnelDialer(username, password), nil
}

func checkUpstream(dialer tunnelDialer) error {
	conn, _, err := dialer.open(context.Background(), "ab.chatgpt.com:443")
	if err != nil {
		return err
	}
	return conn.Close()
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
	err = serveProxy(dialer)
	log.Print(err)
	return err
}
