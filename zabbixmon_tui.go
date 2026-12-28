package main

import (
	"log/slog"
	"strings"
	"time"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/table"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/fabiang/go-zabbix"
	"github.com/samber/lo"
)

type model struct {
	zapi      *zabbix.Session
	prevItems []zabbixmonItem
	items     []zabbixmonItem
	refresh   int
	width     int
	height    int
	table     table.Model
	help      help.Model
}

type keyMap struct {
	navigate key.Binding
	open     key.Binding
	ssh      key.Binding
	refresh  key.Binding
	quit     key.Binding
}

var keys = keyMap{
	navigate: key.NewBinding(key.WithKeys("up", "down", "k", "j"), key.WithHelp("↑/↓", "navigate")),
	open:     key.NewBinding(key.WithKeys("o", "enter"), key.WithHelp("o/enter", "open")),
	ssh:      key.NewBinding(key.WithKeys("s"), key.WithHelp("s", "ssh")),
	refresh:  key.NewBinding(key.WithKeys("r"), key.WithHelp("r", "refresh")),
	quit:     key.NewBinding(key.WithKeys("q", "ctrl+c"), key.WithHelp("q", "quit")),
}

func (k keyMap) ShortHelp() []key.Binding {
	return []key.Binding{k.navigate, k.open, k.ssh, k.refresh, k.quit}
}

func (k keyMap) FullHelp() [][]key.Binding {
	return [][]key.Binding{k.ShortHelp()}
}

type tickMsg time.Time

// itemsMsg carries items fetched by a non-blocking refresh
type itemsMsg []zabbixmonItem

// itemsErrorMsg carries a failed refresh: the ui keeps running with stale items
type itemsErrorMsg struct{ err error }

func (e itemsErrorMsg) Error() string { return e.err.Error() }

var baseStyle = lipgloss.NewStyle()

func (m model) Init() tea.Cmd {
	return tick()
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg := msg.(type) {

	case tea.KeyPressMsg:

		switch msg.String() {

		case "s", "o", "enter":
			if len(m.items) == 0 {
				break
			}
			item := m.items[m.table.Cursor()]
			if msg.String() == "s" {
				item.Url = "ssh://" + item.Host
			}
			if err := openUrl(item.Url); err != nil {
				slog.Warn(err.Error(), slog.String("scope", "opening url"))
			}

		case "r":
			m.refresh = config.Refresh
			cmd = fetchItems(m.zapi)

		case "ctrl+c", "q":
			return m, tea.Quit

		}

	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.resizeTable()

	case tickMsg:
		if m.refresh > 0 {
			m.refresh--
			if m.refresh == 0 {
				m.refresh = config.Refresh
				cmd = fetchItems(m.zapi)
			}
		}
		cmd = tea.Batch(cmd, tick())

	case itemsMsg:
		m.prevItems = append([]zabbixmonItem(nil), m.items...)
		m.items = msg
		cursor := m.table.Cursor()
		m.table = updateTable(m.items)
		m.table.SetCursor(cursor)
		m.resizeTable()
		notify(m.items, m.prevItems)

	case itemsErrorMsg:
		slog.Error(msg.err.Error(), slog.String("scope", "fetching items"))

	}

	var tableCmd tea.Cmd
	m.table, tableCmd = m.table.Update(msg)

	return m, tea.Batch(cmd, tableCmd)
}

func (m model) View() tea.View {
	table := m.table.View()
	// pad between the last item and the footer so it sits on the bottom line
	if pad := m.height - 1 - lipgloss.Height(table); pad > 0 {
		table += strings.Repeat("\n", pad)
	}
	v := tea.NewView(baseStyle.Render(table + "\n" + m.help.View(keys)))
	// the altscreen is exited automatically when the program quits
	v.AltScreen = true
	return v
}

func tick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return tickMsg(t)
	})
}

// fetchItems refreshes items in the background so the ui stays responsive
func fetchItems(zapi *zabbix.Session) tea.Cmd {
	return func() tea.Msg {
		items, err := getItems(zapi, config.ItemTypes, config.MinSeverity, config.Grep)
		if err != nil {
			return itemsErrorMsg{err}
		}
		return itemsMsg(items)
	}
}

// resizeTable caps the table so the footer fits on the last terminal line
func (m *model) resizeTable() {
	if m.height > 0 {
		m.table.SetHeight(min(len(m.items)+1, m.height-1))
		m.table.SetWidth(m.width)
		m.help.SetWidth(m.width)
	}
}

// update items table
func updateTable(items []zabbixmonItem) table.Model {
	var maxHostWidth, maxStatusWidth, maxDescWidth, maxTimeWidth int

	rows := []table.Row{}
	for _, item := range items {
		maxHostWidth = lo.Ternary(len([]rune(item.Host)) > maxHostWidth, len([]rune(item.Host)), maxHostWidth)
		maxStatusWidth = lo.Ternary(len([]rune(item.Status)) > maxStatusWidth, len([]rune(item.Status)), maxStatusWidth)
		maxDescWidth = lo.Ternary(len([]rune(item.Description)) > maxDescWidth, len([]rune(item.Description)), maxDescWidth)
		maxTimeWidth = lo.Ternary(len([]rune(item.Time)) > maxTimeWidth, len([]rune(item.Time)), maxTimeWidth)
		rows = append(rows, []string{item.Host, item.Status, item.Description, item.Time, lo.Ternary(item.Ack, "✓", "✗")})
	}

	columns := []table.Column{
		{Title: "Host", Width: maxHostWidth},
		{Title: "Status", Width: maxStatusWidth},
		{Title: "Description", Width: maxDescWidth},
		{Title: "Time", Width: maxTimeWidth},
		{Title: "Ack", Width: 3},
	}

	return table.New(
		table.WithColumns(columns),
		table.WithRows(rows),
		table.WithFocused(true),
		// total height, header row included
		table.WithHeight(len(rows)+1),
	)
}

func initModel() (model, error) {
	// zabbix auth
	zapi, err := getSession(config.Server, config.Username, config.Password, config.ServerInsecure)
	if err != nil {
		return model{}, err
	}

	// fetch items
	items, err := getItems(zapi, config.ItemTypes, config.MinSeverity, config.Grep)
	if err != nil {
		return model{}, err
	}

	return model{
		zapi:      zapi,
		prevItems: []zabbixmonItem{},
		items:     items,
		refresh:   config.Refresh,
		table:     updateTable(items),
		help:      help.New(),
	}, nil
}
