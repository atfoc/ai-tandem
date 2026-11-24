package agent

import "strings"

// PreviewURL uses the same per-caller credential and guarded listener as the board,
// with a separate tool catalog and authorization checks in the Preview service.
func PreviewURL(boardURL string) string {
	return strings.TrimRight(boardURL, "/") + "/preview"
}

type ToolStatus struct {
	Name, State, Reason string
}

type ToolInventory interface {
	ToolInventory() []ToolStatus
}
