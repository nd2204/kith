package cli

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/nd2204/kith/internal/setup"
)

// pick asks which Named command of the nearest kith.yaml to run, with a
// selector drawn a few lines under the prompt (no alternate screen) that
// disappears once a command is chosen.
func (r runner) pick() (string, error) {
	s, err := r.w.setup.get()
	if err != nil {
		return "", err
	}
	if s == nil {
		return "", setup.ErrNotFound
	}
	names := s.Names()
	if len(names) == 0 {
		return "", fmt.Errorf("%s has no commands; run any command with `kith run -- <cmd>`", s.Path)
	}
	if !r.w.env.interactive() {
		return "", fmt.Errorf("no command given; commands in %s: %s", s.Path, strings.Join(names, ", "))
	}
	m := picker{setup: s, names: names}
	opts := []tea.ProgramOption{tea.WithInput(r.w.env.Stdin), tea.WithOutput(r.w.env.Stderr)}
	if !isTerminal(r.w.env.Stderr) {
		// No terminal to ask for its size: draw at a common one.
		opts = append(opts, tea.WithWindowSize(80, 24))
	}
	p := tea.NewProgram(m, opts...)
	final, err := p.Run()
	if err != nil {
		return "", err
	}
	chosen := final.(picker)
	if !chosen.done {
		return "", &exitError{code: 130}
	}
	return chosen.names[chosen.cursor], nil
}

// pickerHeight is how many commands the picker shows at once.
const pickerHeight = 8

type picker struct {
	setup    *setup.Setup
	names    []string
	cursor   int
	top      int
	done     bool
	quitting bool
}

func (m picker) Init() tea.Cmd { return nil }

func (m picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch key.String() {
	case "up", "k", "ctrl+p":
		if m.cursor > 0 {
			m.cursor--
		}
	case "down", "j", "ctrl+n", "tab":
		if m.cursor < len(m.names)-1 {
			m.cursor++
		}
	case "enter":
		m.done = true
		return m, tea.Quit
	case "esc", "q", "ctrl+c":
		m.quitting = true
		return m, tea.Quit
	}
	if m.cursor < m.top {
		m.top = m.cursor
	}
	if m.cursor >= m.top+pickerHeight {
		m.top = m.cursor - pickerHeight + 1
	}
	return m, nil
}

func (m picker) View() tea.View {
	if m.done || m.quitting {
		return tea.NewView("")
	}
	width := 0
	for _, n := range m.names {
		width = max(width, len(n))
	}
	var b strings.Builder
	b.WriteString("Run which command? (↑/↓, enter; esc to cancel)\n")
	for i := m.top; i < len(m.names) && i < m.top+pickerHeight; i++ {
		mark := "  "
		if i == m.cursor {
			mark = "> "
		}
		line := mark + m.names[i]
		if d := m.setup.Commands[m.names[i]].Description; d != "" {
			line += strings.Repeat(" ", width-len(m.names[i])+2) + d
		}
		b.WriteString(line + "\n")
	}
	return tea.NewView(b.String())
}
