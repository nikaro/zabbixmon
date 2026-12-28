package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"charm.land/bubbles/v2/help"
	tea "charm.land/bubbletea/v2"
	"github.com/samber/lo"
)

func TestInitConfigNotFound(t *testing.T) {
	if os.Getenv("CONF_NOT_FOUND") == "1" {
		initConfig()
	}
	cmd := exec.Command(os.Args[0], "-test.run=TestInitConfigNotFound")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), "HOME="+t.TempDir())
	cmd.Env = append(os.Environ(), "CONF_NOT_FOUND=1")
	if err := cmd.Run(); err == nil {
		t.Errorf("got: %v, want exit status 1", err)
	}
}

func TestUpdateTable(t *testing.T) {
	items := []zabbixmonItem{
		{Host: "host1", Status: "HIGH", Description: "desc1", Time: "2025-01-01 00:00", Ack: false},
		{Host: "host22", Status: "AVERAGE", Description: "desc2", Time: "2025-01-02 00:00", Ack: true},
	}

	table := updateTable(items)
	rows := table.Rows()
	if len(rows) != len(items) {
		t.Fatalf("got %d rows, want %d", len(rows), len(items))
	}
	want := []string{"host1", "HIGH", "desc1", "2025-01-01 00:00", "✗"}
	for i, cell := range rows[0] {
		if cell != want[i] {
			t.Errorf("row 0, col %d: got %q, want %q", i, cell, want[i])
		}
	}
}

func TestUpdateEmptyItems(t *testing.T) {
	m := model{items: []zabbixmonItem{}, table: updateTable(nil)}
	// must not panic when there is nothing to open
	_, _ = m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	_, _ = m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
}

func TestFilterByHostname(t *testing.T) {
	items := []zabbixmonItem{{Host: "web-01"}, {Host: "db-01"}}

	got := filterByHostname(items, `^web-`)
	if len(got) != 1 || got[0].Host != "web-01" {
		t.Errorf("got %v, want only web-01", got)
	}

	if got := filterByHostname(items, ""); len(got) != 2 {
		t.Errorf("empty pattern: got %d items, want 2", len(got))
	}
}

func TestSeverityInversion(t *testing.T) {
	severity := lo.Invert(triggerSeverity)
	for name, sev := range triggerSeverity {
		if severity[sev] != name {
			t.Errorf("severity %d inverted to %q, want %q", sev, severity[sev], name)
		}
	}
}

func TestViewFooterAtBottom(t *testing.T) {
	items := []zabbixmonItem{{Host: "h1", Status: "HIGH", Description: "d", Time: "t"}}
	m := model{items: items, table: updateTable(items), help: help.New(), height: 10}
	v := m.View()
	lines := strings.Split(v.Content, "\n")
	if len(lines) != 10 {
		t.Fatalf("got %d lines, want 10", len(lines))
	}
	if !strings.Contains(lines[len(lines)-1], "quit") {
		t.Errorf("last line %q does not contain the footer", lines[len(lines)-1])
	}
}
