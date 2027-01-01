package main

import (
	"strings"
	"testing"

	"github.com/metalgrid/waylight/internal/catalog"
	"github.com/metalgrid/waylight/internal/themes"
	"github.com/metalgrid/weld/ui"
)

func TestBrowserRejectsMissingSelections(t *testing.T) {
	b := &browser{selected: -1, choice: -1}
	b.launch()
	if !strings.Contains(b.status, "Select an installed theme") {
		t.Fatalf("unexpected preview status: %q", b.status)
	}
	b.apply()
	if !strings.Contains(b.status, "Select an installed system theme") {
		t.Fatalf("unexpected apply status: %q", b.status)
	}
	b.install() // Must not start a service request with no selection.
	if b.busy {
		t.Fatal("install started without a selection")
	}
}

func TestBrowserKeepsInputTreeWhenTabsChange(t *testing.T) {
	b := &browser{installed: []themes.Theme{{Name: "a"}, {Name: "b"}, {Name: "c"}, {Name: "d"}, {Name: "e"}}, selected: -1}
	b.buildControls()
	b.base = setup(t).greeter
	ids := map[string]bool{}
	for _, c := range b.controls {
		ids[string(c.ID())] = true
	}
	for _, id := range []string{"tab0", "tab1", "tab2", "row0", "row3", "previous", "next", "light", "dark", "action"} {
		if !ids[id] {
			t.Errorf("missing control %s", id)
		}
	}
	b.tab = 1
	b.entries = []catalog.Entry{{Name: "online"}}
	if _, err := b.Layout(nil, ui.Constraints{Max: ui.Size{Width: 1100, Height: 720}}); err != nil {
		t.Fatal(err)
	}
	rows, visible := 0, 0
	b.InputChildren(func(c ui.Element, show bool) bool {
		if strings.HasPrefix(string(c.ID()), "row") {
			rows++
			if show {
				visible++
			}
		}
		return true
	})
	if rows != 4 || visible != 1 {
		t.Fatalf("rows %d visible %d", rows, visible)
	}
}
