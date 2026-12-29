package main

import (
	"strings"
	"testing"
)

func TestEveryBlockRuleHasAdvice(t *testing.T) {
	for _, r := range blockRules {
		got := refusal(r.why)
		if strings.Contains(got, "Choose a different approach.") {
			t.Errorf("block rule %q has no specific advice", r.why)
		}
		if !strings.Contains(got, "not allowed: "+r.why) || !strings.Contains(got, "Instead:") || !strings.Contains(got, "cannot approve") {
			t.Errorf("refusal for %q must say what, what instead, and that the owner cannot approve: %s", r.why, got)
		}
	}
}

func TestRefusalReachesTheAI(t *testing.T) {
	a, work, _, _ := newTestApp(t)
	tk := start(t, a, true, work)["task_id"].(string)
	_, err := a.CallTool("run_powershell", map[string]any{"task_id": tk, "command": "Stop-Process -Name mirrord -Force"}, "test")
	if err == nil || !strings.Contains(err.Error(), "Instead:") || !strings.Contains(err.Error(), "dashboard") {
		t.Fatalf("AI must get actionable advice, got %v", err)
	}
	_, err = a.CallTool("run_readonly_command", map[string]any{"task_id": tk, "command": "Set-Content x.txt hi"}, "test")
	if err == nil || !strings.Contains(err.Error(), "Instead: start a write task") {
		t.Fatalf("read-only refusal must say what to do: %v", err)
	}
}


func TestReadOnlyCommandDescriptionGuidesSafeAlternatives(t *testing.T) {
	tool := findTool("run_readonly_command")
	if tool == nil {
		t.Fatal("run_readonly_command tool is missing")
	}
	for _, want := range []string{"clearly read-only", "Get-Content", "git status", "read_file", "search_files", "do not retry", "owner approval"} {
		if !strings.Contains(strings.ToLower(tool.Desc), strings.ToLower(want)) {
			t.Errorf("read-only command guidance must include %q: %s", want, tool.Desc)
		}
	}
}
