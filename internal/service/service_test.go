package service

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

// recorder stands in for launchctl, systemctl and schtasks: it notes each
// command and fails those listed in fail.
type recorder struct {
	cmds []string
	fail map[string]bool
}

func (r *recorder) run(name string, args ...string) ([]byte, error) {
	line := strings.Join(append([]string{name}, args...), " ")
	r.cmds = append(r.cmds, line)
	if r.fail[line] {
		return []byte("boom"), errors.New("exit status 1")
	}
	return nil, nil
}

func (r *recorder) ran(t *testing.T, want ...string) {
	t.Helper()
	if strings.Join(r.cmds, "\n") != strings.Join(want, "\n") {
		t.Errorf("commands:\n%s\nwant:\n%s", strings.Join(r.cmds, "\n"), strings.Join(want, "\n"))
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestLaunchdInstallsALaunchAgentNamedAsTheInstallScriptExpects(t *testing.T) {
	dir, logs := t.TempDir(), t.TempDir()
	// launchctl answers bootout with an error when nothing was loaded.
	r := &recorder{fail: map[string]bool{"launchctl bootout gui/501/com.github.nd2204.kith.agent": true}}
	l := &Launchd{Dir: dir, Domain: "gui/501", Log: filepath.Join(logs, "agent.log"), Run: r.run}
	if ok, err := l.Installed(); err != nil || ok {
		t.Fatalf("Installed before Install = %v, %v", ok, err)
	}
	if err := l.Install("/Users/a b/.local/bin/kith"); err != nil {
		t.Fatal(err)
	}
	plist := filepath.Join(dir, "com.github.nd2204.kith.agent.plist")
	r.ran(t,
		"launchctl bootout gui/501/com.github.nd2204.kith.agent",
		"launchctl bootstrap gui/501 "+plist)
	got := read(t, plist)
	for _, want := range []string{
		"<key>Label</key>\n\t<string>com.github.nd2204.kith.agent</string>",
		"<string>/Users/a b/.local/bin/kith</string>\n\t\t<string>agent</string>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>KeepAlive</key>\n\t<true/>",
		"<string>" + filepath.Join(logs, "agent.log") + "</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("plist lacks %q:\n%s", want, got)
		}
	}
	if ok, err := l.Installed(); err != nil || !ok {
		t.Errorf("Installed after Install = %v, %v", ok, err)
	}

	r.cmds = nil
	if err := l.Uninstall(); err != nil {
		t.Fatal(err)
	}
	r.ran(t, "launchctl bootout gui/501/com.github.nd2204.kith.agent")
	if _, err := os.Stat(plist); !os.IsNotExist(err) {
		t.Errorf("plist still there after Uninstall: %v", err)
	}
}

func TestLaunchdEscapesThePathInThePlist(t *testing.T) {
	r := &recorder{}
	l := &Launchd{Dir: t.TempDir(), Domain: "gui/501", Log: "/tmp/log", Run: r.run}
	if err := l.Install("/opt/R&D/<kith>"); err != nil {
		t.Fatal(err)
	}
	got := read(t, filepath.Join(l.Dir, Label+".plist"))
	if !strings.Contains(got, "<string>/opt/R&amp;D/&lt;kith&gt;</string>") {
		t.Errorf("plist does not escape the path:\n%s", got)
	}
}

func TestLaunchdInstallFailsWhenLaunchctlDoes(t *testing.T) {
	dir := t.TempDir()
	r := &recorder{fail: map[string]bool{"launchctl bootstrap gui/501 " + filepath.Join(dir, Label+".plist"): true}}
	l := &Launchd{Dir: dir, Domain: "gui/501", Log: "/tmp/log", Run: r.run}
	err := l.Install("/bin/kith")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("Install = %v, want launchctl's failure with its output", err)
	}
}

func TestSystemdInstallsAUserUnitNamedAsTheInstallScriptExpects(t *testing.T) {
	dir := t.TempDir()
	r := &recorder{}
	s := &Systemd{Dir: dir, Run: r.run}
	if err := s.Install(`/home/a b/bin/kith`); err != nil {
		t.Fatal(err)
	}
	r.ran(t,
		"systemctl --user daemon-reload",
		"systemctl --user enable kith-agent.service",
		"systemctl --user restart kith-agent.service")
	got := read(t, filepath.Join(dir, "kith-agent.service"))
	for _, want := range []string{
		`ExecStart="/home/a b/bin/kith" agent`,
		"Restart=on-failure",
		"WantedBy=default.target",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unit lacks %q:\n%s", want, got)
		}
	}
	if ok, err := s.Installed(); err != nil || !ok {
		t.Errorf("Installed = %v, %v", ok, err)
	}

	r.cmds = nil
	if err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	r.ran(t,
		"systemctl --user disable --now kith-agent.service",
		"systemctl --user daemon-reload")
	if ok, _ := s.Installed(); ok {
		t.Error("unit still installed after Uninstall")
	}
}

func TestSystemdUninstallWithoutAUnitDoesNothing(t *testing.T) {
	r := &recorder{}
	s := &Systemd{Dir: t.TempDir(), Run: r.run}
	if err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	r.ran(t)
}

func TestSchtasksRegistersALogonTaskForTheUser(t *testing.T) {
	tmp := t.TempDir()
	r := &recorder{fail: map[string]bool{"schtasks /End /TN kith-agent": true}}
	var xml string
	s := &Schtasks{User: `DESK\alice`, TempDir: tmp, Run: func(name string, args ...string) ([]byte, error) {
		for i, a := range args {
			if a == "/XML" {
				xml = decodeUTF16(t, args[i+1])
			}
		}
		return r.run(name, args...)
	}}
	if err := s.Install(`C:\Users\alice\AppData\Local\Programs\kith\kith.exe`); err != nil {
		t.Fatal(err)
	}
	if len(r.cmds) != 3 || !strings.HasPrefix(r.cmds[0], "schtasks /Create /TN kith-agent /XML ") || !strings.HasSuffix(r.cmds[0], " /F") {
		t.Fatalf("commands = %q", r.cmds)
	}
	r.cmds = r.cmds[1:]
	r.ran(t, "schtasks /End /TN kith-agent", "schtasks /Run /TN kith-agent")
	for _, want := range []string{
		`<LogonTrigger>`, `<UserId>DESK\alice</UserId>`,
		`<LogonType>InteractiveToken</LogonType>`, `<RunLevel>LeastPrivilege</RunLevel>`,
		`<Command>C:\Users\alice\AppData\Local\Programs\kith\kith.exe</Command>`,
		`<Arguments>agent</Arguments>`, `<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
	} {
		if !strings.Contains(xml, want) {
			t.Errorf("task XML lacks %q:\n%s", want, xml)
		}
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("Install left %d files in the temp dir", len(left))
	}

	r.cmds = nil
	if err := s.Uninstall(); err != nil {
		t.Fatal(err)
	}
	r.ran(t, "schtasks /Query /TN kith-agent", "schtasks /End /TN kith-agent", "schtasks /Delete /TN kith-agent /F")
}

func decodeUTF16(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xfe || len(b)%2 != 0 {
		t.Fatalf("task XML is not UTF-16LE with a BOM")
	}
	u := make([]uint16, 0, len(b)/2-1)
	for i := 2; i < len(b); i += 2 {
		u = append(u, uint16(b[i])|uint16(b[i+1])<<8)
	}
	return string(utf16.Decode(u))
}
