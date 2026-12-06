package main

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const macLabel = "me.aixlau.codex-desktop-proxy"
const macBinary = "AixLauCodexDesktopSetup"

type macInstallation struct {
	directory string
	plist     string
	domain    string
}

func main() {
	if err := runMac(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func runMac() error {
	if len(os.Args) != 2 || os.Geteuid() == 0 {
		return errors.New("Run as the signed-in Mac user: AixLauCodexDesktopSetup install | status | uninstall")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	m := macInstallation{
		directory: filepath.Join(home, "Library", "Application Support", "AixLau", "CodexDesktopProxy"),
		plist:     filepath.Join(home, "Library", "LaunchAgents", macLabel+".plist"),
		domain:    "gui/" + strconv.Itoa(os.Getuid()),
	}
	switch os.Args[1] {
	case "install":
		return m.install()
	case "install-local":
		return m.installLocal()
	case "serve":
		return m.serve()
	case "status":
		return m.status()
	case "uninstall":
		return m.uninstall()
	default:
		return errors.New("Usage: AixLauCodexDesktopSetup install | status | uninstall")
	}
}

func (m macInstallation) executable() string { return filepath.Join(m.directory, macBinary) }
func (m macInstallation) snapshot() string   { return filepath.Join(m.directory, "previous-proxy.json") }
func (m macInstallation) logPath() string    { return filepath.Join(m.directory, "proxy.log") }

func launch(arguments ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	output, err := exec.CommandContext(ctx, "/bin/launchctl", arguments...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", arguments[0], err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (m macInstallation) install() (err error) {
	if err := launch("print", m.domain); err != nil {
		return fmt.Errorf("install from a signed-in Mac desktop session: %w", err)
	}
	if _, err := os.Lstat(m.plist); err == nil {
		return m.status()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	service := currentNetworkService()
	if service == "" {
		return errors.New("macOS has no active network service")
	}
	before, _, conflict, err := readMacPAC(service)
	if err != nil {
		return err
	}
	if conflict {
		return errors.New("desktop proxy setup requires the current macOS network service to have no active manual proxy, PAC, or proxy auto-discovery")
	}
	listener, err := net.Listen("tcp4", listenAddress)
	if err != nil {
		return fmt.Errorf("desktop proxy port is already in use: %w", err)
	}
	if err := listener.Close(); err != nil {
		return err
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	program, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.directory), 0700); err != nil {
		return err
	}
	if err := os.Mkdir(m.directory, 0700); err != nil {
		return fmt.Errorf("create desktop proxy directory: %w", err)
	}
	rollback := true
	defer func() {
		if rollback {
			err = errors.Join(err, m.removeFiles())
		}
	}()
	if err := os.WriteFile(m.executable(), program, 0700); err != nil {
		return err
	}
	data, err := json.Marshal(before)
	if err != nil {
		return err
	}
	if err := os.WriteFile(m.snapshot(), data, 0600); err != nil {
		return err
	}
	// The installed binary creates and reads the same Keychain item, with a stable identity.
	cmd := exec.Command(m.executable(), "install-local")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		// A retained registration means local rollback requires user authorization.
		if _, statErr := os.Lstat(m.plist); !errors.Is(statErr, os.ErrNotExist) {
			rollback = false
		}
		return fmt.Errorf("complete Mac desktop proxy setup: %w", err)
	}
	rollback = false
	return nil
}

func (m macInstallation) installLocal() (err error) {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	if self != m.executable() {
		return errors.New("install-local requires the installed executable")
	}
	before, err := m.readSnapshot()
	if err != nil {
		return err
	}
	credential, err := enrollmentCredential()
	if err != nil {
		return err
	}
	committed, stored, registered := false, false, false
	defer func() {
		if committed {
			return
		}
		if registered {
			if restoreErr := m.restore(before); restoreErr != nil {
				err = errors.Join(err, restoreErr, errors.New("run the installed setup executable with uninstall to restore the Mac network settings"))
				return
			}
			if stopErr := m.stopAgent(); stopErr != nil {
				err = errors.Join(err, stopErr)
				return
			}
		}
		if stored {
			err = errors.Join(err, deleteMacCredential())
		}
		if revokeErr := releaseDevice(credential); revokeErr != nil {
			err = errors.Join(err, fmt.Errorf("revoke unused device: %w; remove it from the AixLau device list", revokeErr))
		}
	}()
	dialer, err := credentialDialer(credential)
	if err != nil {
		return err
	}
	if err := checkUpstream(dialer); err != nil {
		return err
	}
	secret := []byte(credential)
	err = storeMacCredential(secret)
	clear(secret)
	if err != nil {
		return err
	}
	stored = true
	if err := os.MkdirAll(filepath.Dir(m.plist), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(m.plist, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	registered = true
	_, writeErr := file.WriteString(launchAgent(m.executable(), m.logPath()))
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	if err := launch("bootstrap", m.domain, m.plist); err != nil {
		return err
	}
	for attempt := 0; attempt < 30 && localHealth() != nil; attempt++ {
		time.Sleep(100 * time.Millisecond)
	}
	if err := localHealth(); err != nil {
		return fmt.Errorf("start Mac desktop proxy (see %s): %w", m.logPath(), err)
	}
	if currentNetworkService() != before.Service {
		return errors.New("the primary macOS network service changed during setup")
	}
	if err := before.write(true); err != nil {
		return err
	}
	if err := m.status(); err != nil {
		return err
	}
	committed = true
	fmt.Println("Installed. Fully quit Codex, then open it from its original icon.")
	return nil
}

func launchAgent(executable, logFile string) string {
	escape := func(value string) string {
		var out strings.Builder
		_ = xml.EscapeText(&out, []byte(value))
		return out.String()
	}
	return fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>%s</string>
  <key>ProgramArguments</key><array><string>%s</string><string>serve</string></array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>15</integer>
  <key>Umask</key><integer>63</integer>
  <key>StandardErrorPath</key><string>%s</string>
</dict>
</plist>
`, macLabel, escape(executable), escape(logFile))
}

func (m macInstallation) readSnapshot() (macPAC, error) {
	var snapshot macPAC
	data, err := os.ReadFile(m.snapshot())
	if err != nil {
		return snapshot, err
	}
	err = json.Unmarshal(data, &snapshot)
	return snapshot, err
}

func (m macInstallation) restore(previous macPAC) error {
	current, _, _, err := readMacPAC(previous.Service)
	if err != nil {
		return err
	}
	if current.URL == pacURL {
		return previous.write(false)
	}
	return nil
}

func (m macInstallation) stopAgent() error {
	service := m.domain + "/" + macLabel
	if err := launch("bootout", service); err != nil {
		if err := launch("print", service); err == nil {
			return errors.New("could not stop the Mac desktop proxy LaunchAgent")
		}
	}
	if err := os.Remove(m.plist); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (m macInstallation) removeFiles() error {
	for _, path := range []string{m.executable(), m.snapshot(), m.logPath()} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.Remove(m.directory); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (m macInstallation) status() error {
	service := currentNetworkService()
	if service == "" {
		return errors.New("macOS has no active network service")
	}
	current, enabled, _, err := readMacPAC(service)
	if err != nil {
		return err
	}
	_, plistErr := os.Stat(m.plist)
	registered := plistErr == nil && launch("print", m.domain+"/"+macLabel) == nil
	active := enabled && current.URL == pacURL
	health := localHealth() == nil
	fmt.Printf("LaunchAgent registered: %t\nmacOS PAC active: %t\nForwarder listening: %t\nLog: %s\n", registered, active, health, m.logPath())
	if !registered || !active || !health {
		return errors.New("desktop proxy is not fully active on the current Mac network service")
	}
	return nil
}

func (m macInstallation) uninstall() error {
	previous, err := m.readSnapshot()
	if err != nil {
		return err
	}
	if err := m.restore(previous); err != nil {
		return err
	}
	if err := m.stopAgent(); err != nil {
		return err
	}
	if err := deleteMacCredential(); err != nil {
		return err
	}
	if err := m.removeFiles(); err != nil {
		return err
	}
	fmt.Println("Desktop proxy removed. You can also revoke this device in the AixLau API Keys page.")
	return nil
}

func (m macInstallation) serve() error {
	secret, err := readMacCredential()
	if err != nil {
		return err
	}
	dialer, err := credentialDialer(string(secret))
	clear(secret)
	if err != nil {
		return err
	}
	return serveProxy(dialer, nil)
}
