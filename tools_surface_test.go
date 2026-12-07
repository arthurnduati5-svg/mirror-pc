package main

import (
	"encoding/json"
	"os"
	"sort"
	"testing"
)

// The tool names and their parameters are what ChatGPT and Claude cache when they connect.
// If they change, the owner has to press "Refresh tools". So they are frozen here: a change
// to a name, a parameter or a required field fails this test. Descriptions and what a tool
// does inside may change freely. To change the surface on purpose, run
//
//	UPDATE_TOOLS_GOLDEN=1 go test -run TestToolSurfaceFrozen
//
// and tell the owner to refresh the connector once.
func toolSurface() []byte {
	type item struct {
		Name   string         `json:"name"`
		Schema map[string]any `json:"inputSchema"`
	}
	var items []item
	for _, t := range toolList() {
		items = append(items, item{t.Name, toolSchema(t)})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	b, _ := json.MarshalIndent(items, "", "  ")
	return append(b, '\n')
}

func TestToolSurfaceFrozen(t *testing.T) {
	got := toolSurface()
	if os.Getenv("UPDATE_TOOLS_GOLDEN") == "1" {
		if err := os.WriteFile("tools.golden.json", got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile("tools.golden.json")
	if err != nil {
		t.Fatal("tools.golden.json is missing")
	}
	if string(got) != string(want) {
		t.Fatal("A tool name, parameter or required field changed. Connected AIs cache these, so the owner would have to refresh the connector. Keep the tool surface as it is; change descriptions or the inside of a tool instead.")
	}
}
