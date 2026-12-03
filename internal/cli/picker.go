package cli

import (
	"fmt"
	"io"
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"

	"github.com/nd2204/kith/internal/resolve"
	"github.com/nd2204/kith/internal/setup"
)

// pick asks which Named command of the nearest kith.yaml to run, with a
// list drawn under the prompt (no alternate screen) that disappears once a
// command is chosen: the list of Bubbles, as Bubble Tea's list example
// shows it, filtered with / by name and description. A command `run`
// would refuse with the Config of configFlag shows why, dimmed, and
// cannot be chosen.
func (r runner) pick(configFlag string) (string, error) {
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
	cfg, err := r.runConfig(configFlag)
	if err != nil {
		return "", err
	}
	values, err := resolve.All(&source{w: r.w}, r.w.proj.Slug, cfg.Name)
	if err != nil {
		return "", err
	}
	var items []list.Item
	for _, name := range names {
		c := s.Commands[name]
		it := commandItem{name: name, description: c.Description}
		if wrong := wrongEnvironment(name, &c, cfg); wrong != nil {
			it.blocked = fmt.Sprintf("runs only in %s; %s is in %s", strings.Join(c.Environments, ", "), cfg.Name, cfg.Environment)
		} else if !r.allowMissing {
			if _, missing, err := r.missing(values, &c); err == nil && len(missing) > 0 {
				it.blocked = "missing " + strings.Join(missing, ", ")
			}
		}
		items = append(items, it)
	}
	m := newPicker(items, cfg.Name)
	opts := []tea.ProgramOption{tea.WithInput(r.w.env.Stdin), tea.WithOutput(r.w.env.Stderr)}
	if !isTerminal(r.w.env.Stderr) {
		// No terminal to ask for its size: draw at a common one.
		opts = append(opts, tea.WithWindowSize(80, 24))
	}
	final, err := tea.NewProgram(m, opts...).Run()
	if err != nil {
		return "", err
	}
	chosen := final.(picker)
	if chosen.choice == "" {
		return "", &exitError{code: 130}
	}
	return chosen.choice, nil
}

// commandItem is a Named command in the picker.
type commandItem struct {
	name, description string
	// blocked says why run would refuse it.
	blocked string
}

func (c commandItem) Title() string { return c.name }

func (c commandItem) Description() string {
	if c.blocked != "" {
		return "⊘ " + c.blocked
	}
	return c.description
}

// FilterValue lets / find a command by its description too.
func (c commandItem) FilterValue() string { return c.name + " " + c.description }

// pickerDelegate draws commands as the list's default delegate does, two
// lines each, and those run would refuse dimmed.
type pickerDelegate struct{ list.DefaultDelegate }

func (d pickerDelegate) Render(w io.Writer, m list.Model, index int, item list.Item) {
	if c, ok := item.(commandItem); ok && c.blocked != "" {
		dd := d.DefaultDelegate
		dd.Styles.NormalTitle, dd.Styles.NormalDesc = dd.Styles.DimmedTitle, dd.Styles.DimmedDesc
		dd.Styles.SelectedTitle = dd.Styles.SelectedTitle.Foreground(dd.Styles.DimmedTitle.GetForeground())
		dd.Styles.SelectedDesc = dd.Styles.SelectedDesc.Foreground(dd.Styles.DimmedDesc.GetForeground())
		dd.Render(w, m, index, item)
		return
	}
	d.DefaultDelegate.Render(w, m, index, item)
}

// containsFilter keeps the commands whose name or description holds the
// term, in any case, as the TUI's sheet does; the list's own filter is
// fuzzy, which finds debug for "dep".
func containsFilter(term string, targets []string) []list.Rank {
	q := []rune(strings.ToLower(term))
	var out []list.Rank
	for i, t := range targets {
		rs := []rune(strings.ToLower(t))
		for j := 0; j+len(q) <= len(rs); j++ {
			if string(rs[j:j+len(q)]) != string(q) {
				continue
			}
			r := list.Rank{Index: i}
			for k := range q {
				r.MatchedIndexes = append(r.MatchedIndexes, j+k)
			}
			out = append(out, r)
			break
		}
	}
	return out
}

// pickerMaxHeight bounds the picker, drawn under the prompt.
const pickerMaxHeight = 25

type picker struct {
	list list.Model
	// count is how many commands there are, to size the list.
	count int
	// choice is the command chosen, "" until then or when cancelled.
	choice string
	done   bool
}

func newPicker(items []list.Item, config string) picker {
	d := pickerDelegate{list.NewDefaultDelegate()}
	l := list.New(items, d, 80, pickerMaxHeight)
	l.Title = "Run with " + config
	l.SetStatusBarItemName("command", "commands")
	l.Filter = containsFilter
	return picker{list: l, count: len(items)}
}

// Ask the terminal for its background, to pick light or dark colours.
func (m picker) Init() tea.Cmd { return tea.RequestBackgroundColor }

func (m picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		dark := msg.IsDark()
		m.list.Styles = list.DefaultStyles(dark)
		d := pickerDelegate{list.NewDefaultDelegate()}
		d.Styles = list.NewDefaultItemStyles(dark)
		m.list.SetDelegate(d)
		return m, nil
	case tea.WindowSizeMsg:
		// Title, status bar and help take 6 lines, each command 3, and the
		// pagination one more when they do not all fit. Never the whole
		// screen: the picker sits under the prompt.
		h := min(msg.Height-1, pickerMaxHeight)
		paged := 6+3*m.count > h
		m.list.SetShowPagination(paged)
		if !paged {
			h = 6 + 3*m.count
		}
		m.list.SetSize(msg.Width, max(9, h))
		return m, nil
	case list.FilterMatchesMsg:
		// The list filters each key in a command of its own, and their
		// results may come back out of order: filter again, now, on the
		// text as it stands.
		switch m.list.FilterState() {
		case list.Filtering:
			m.list.SetFilterText(m.list.FilterValue())
			m.list.SetFilterState(list.Filtering)
		case list.FilterApplied:
			m.list.SetFilterText(m.list.FilterValue())
		}
		return m, nil
	case tea.KeyPressMsg:
		// While a filter is typed, keys are the list's.
		if m.list.FilterState() == list.Filtering {
			break
		}
		switch msg.String() {
		case "ctrl+c":
			m.done = true
			return m, tea.Quit
		case "enter":
			c, ok := m.list.SelectedItem().(commandItem)
			if !ok {
				return m, nil
			}
			if c.blocked != "" {
				return m, m.list.NewStatusMessage("⊘ " + c.name + ": " + c.blocked)
			}
			m.choice, m.done = c.name, true
			return m, tea.Quit
		}
	}
	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

func (m picker) View() tea.View {
	if m.done {
		return tea.NewView("")
	}
	return tea.NewView("\n" + m.list.View())
}
