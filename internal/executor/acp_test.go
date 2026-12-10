package executor

import "testing"

func TestIsAxpaceTool(t *testing.T) {
	for title, want := range map[string]bool{
		"mcp__axpace__send_message": true,
		"axpace.get_task":           true,
		"Axpace/reply":              true,
		"mcp__other__send_message":  false,
		"rm -rf build":              false,
		"axpace":                    false,
	} {
		if got := isAxpaceTool(title); got != want {
			t.Errorf("isAxpaceTool(%q) = %v, want %v", title, got, want)
		}
	}
}
