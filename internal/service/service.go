// Package service registers the Agent as a user-level service, started
// whenever the user logs in (PRD 11.1): a LaunchAgent on macOS, a
// `systemd --user` unit on Linux, a Scheduled Task at logon on Windows.
// None needs admin rights: the Machine key sits in the user's keyring.
//
// The names are fixed: install.sh, install.ps1 and `kith self-update`
// restart the Agent by them (docs/releasing.md#agent).
package service

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

const (
	// Label is the LaunchAgent's label on macOS.
	Label = "com.github.nd2204.kith.agent"
	// Unit is the `systemd --user` unit on Linux.
	Unit = "kith-agent.service"
	// Task is the Scheduled Task on Windows.
	Task = "kith-agent"
)

// Manager registers the Agent with the OS.
type Manager interface {
	// Install registers `exe agent` to start whenever the user logs in,
	// and starts it now, restarting it if it ran already: a new exe takes
	// over at once.
	Install(exe string) error
	// Uninstall stops the Agent and unregisters it. Not being installed
	// is not an error.
	Uninstall() error
	// Installed reports whether the Agent is registered.
	Installed() (bool, error)
}

// Runner runs a command and returns its combined output.
type Runner func(name string, args ...string) ([]byte, error)

func execRunner(name string, args ...string) ([]byte, error) {
	return exec.Command(name, args...).CombinedOutput()
}

// run runs a command, folding its output into the error.
func run(r Runner, name string, args ...string) error {
	out, err := r(name, args...)
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, msg)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// Native returns the Manager of this OS. logDir is where the Agent's log
// goes when the OS does not keep it (macOS).
func Native(logDir string) (Manager, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	switch runtime.GOOS {
	case "darwin":
		return &Launchd{
			Dir:    filepath.Join(home, "Library", "LaunchAgents"),
			Domain: fmt.Sprintf("gui/%d", os.Getuid()),
			Log:    filepath.Join(logDir, "agent.log"),
			Run:    execRunner,
		}, nil
	case "windows":
		u, err := user.Current()
		if err != nil {
			return nil, err
		}
		return &Schtasks{User: u.Username, TempDir: os.TempDir(), Run: execRunner}, nil
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(config) {
		config = filepath.Join(home, ".config")
	}
	return &Systemd{Dir: filepath.Join(config, "systemd", "user"), Run: execRunner}, nil
}

// Launchd is the Manager on macOS: a LaunchAgent in the user's GUI domain.
type Launchd struct {
	// Dir is ~/Library/LaunchAgents.
	Dir string
	// Domain is gui/<uid>.
	Domain string
	// Log is the file the Agent's stderr goes to.
	Log string
	Run Runner
}

func (l *Launchd) plist() string { return filepath.Join(l.Dir, Label+".plist") }

func (l *Launchd) Install(exe string) error {
	var b strings.Builder
	esc := func(s string) string {
		var e bytes.Buffer
		xml.EscapeText(&e, []byte(s))
		return e.String()
	}
	fmt.Fprintf(&b, `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>%s</string>
	<key>ProgramArguments</key>
	<array>
		<string>%s</string>
		<string>agent</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>ProcessType</key>
	<string>Background</string>
	<key>StandardOutPath</key>
	<string>%s</string>
	<key>StandardErrorPath</key>
	<string>%s</string>
</dict>
</plist>
`, Label, esc(exe), esc(l.Log), esc(l.Log))
	if err := os.MkdirAll(filepath.Dir(l.Log), 0o700); err != nil {
		return err
	}
	if err := writeFile(l.plist(), b.String(), 0o644); err != nil {
		return err
	}
	// Unload what runs now, so the new plist and exe take over; nothing
	// loaded fails, which is fine.
	l.Run("launchctl", "bootout", l.Domain+"/"+Label)
	var err error
	// bootout returns before the job is gone; bootstrap fails until it is.
	for range 10 {
		if err = run(l.Run, "launchctl", "bootstrap", l.Domain, l.plist()); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}

func (l *Launchd) Uninstall() error {
	l.Run("launchctl", "bootout", l.Domain+"/"+Label)
	if err := os.Remove(l.plist()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (l *Launchd) Installed() (bool, error) { return exists(l.plist()) }

// Systemd is the Manager on Linux: a `systemd --user` unit.
type Systemd struct {
	// Dir is $XDG_CONFIG_HOME/systemd/user.
	Dir string
	Run Runner
}

func (s *Systemd) unit() string { return filepath.Join(s.Dir, Unit) }

func (s *Systemd) Install(exe string) error {
	unit := fmt.Sprintf(`[Unit]
Description=kith Agent: syncs this Machine's secrets with the others
After=network-online.target

[Service]
ExecStart=%s agent
Restart=on-failure
RestartSec=10

[Install]
WantedBy=default.target
`, systemdQuote(exe))
	if err := writeFile(s.unit(), unit, 0o644); err != nil {
		return err
	}
	for _, args := range [][]string{{"daemon-reload"}, {"enable", Unit}, {"restart", Unit}} {
		if err := run(s.Run, "systemctl", append([]string{"--user"}, args...)...); err != nil {
			return err
		}
	}
	return nil
}

// systemdQuote quotes a path for ExecStart: double quotes, with backslash,
// quote, % and $ escaped as systemd reads them.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`)
	return `"` + r.Replace(s) + `"`
}

func (s *Systemd) Uninstall() error {
	ok, err := s.Installed()
	if err != nil || !ok {
		return err
	}
	// Stopping a unit that does not run is no failure worth stopping for.
	s.Run("systemctl", "--user", "disable", "--now", Unit)
	if err := os.Remove(s.unit()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return run(s.Run, "systemctl", "--user", "daemon-reload")
}

func (s *Systemd) Installed() (bool, error) { return exists(s.unit()) }

// Schtasks is the Manager on Windows: a Scheduled Task run at the user's
// logon, with the user's rights.
type Schtasks struct {
	// User is DOMAIN\name, whose logon starts the task.
	User string
	// TempDir holds the task's XML while schtasks reads it.
	TempDir string
	Run     Runner
}

func (s *Schtasks) Install(exe string) error {
	esc := func(v string) string {
		var e bytes.Buffer
		xml.EscapeText(&e, []byte(v))
		return e.String()
	}
	task := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo>
    <Description>kith Agent: syncs this Machine's secrets with the others</Description>
  </RegistrationInfo>
  <Triggers>
    <LogonTrigger>
      <Enabled>true</Enabled>
      <UserId>%[1]s</UserId>
    </LogonTrigger>
  </Triggers>
  <Principals>
    <Principal id="Author">
      <UserId>%[1]s</UserId>
      <LogonType>InteractiveToken</LogonType>
      <RunLevel>LeastPrivilege</RunLevel>
    </Principal>
  </Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <RestartOnFailure>
      <Interval>PT1M</Interval>
      <Count>999</Count>
    </RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec>
      <Command>%[2]s</Command>
      <Arguments>agent</Arguments>
    </Exec>
  </Actions>
</Task>
`, esc(s.User), esc(exe))
	f, err := os.CreateTemp(s.TempDir, "kith-agent-*.xml")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(utf16LE(task))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if err := run(s.Run, "schtasks", "/Create", "/TN", Task, "/XML", f.Name(), "/F"); err != nil {
		return err
	}
	s.Run("schtasks", "/End", "/TN", Task) // not running is fine
	return run(s.Run, "schtasks", "/Run", "/TN", Task)
}

// utf16LE encodes s as schtasks reads XML: UTF-16LE with a byte order mark.
func utf16LE(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2, 2+2*len(u))
	b[0], b[1] = 0xff, 0xfe
	for _, c := range u {
		b = append(b, byte(c), byte(c>>8))
	}
	return b
}

func (s *Schtasks) Uninstall() error {
	ok, err := s.Installed()
	if err != nil || !ok {
		return err
	}
	s.Run("schtasks", "/End", "/TN", Task)
	return run(s.Run, "schtasks", "/Delete", "/TN", Task, "/F")
}

// Installed asks schtasks; a failing query means no such task.
func (s *Schtasks) Installed() (bool, error) {
	_, err := s.Run("schtasks", "/Query", "/TN", Task)
	return err == nil, nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// writeFile writes path whole, through a temp file renamed into place.
func writeFile(path, content string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
