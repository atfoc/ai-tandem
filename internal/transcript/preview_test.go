package transcript

import (
	"strings"
	"testing"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/preview"
)

func TestPreviewScreenshotCorrelatesWithToolResult(t *testing.T) {
	tr := newT(t)
	image := model.Image{ID: strings.Repeat("e", 64), Name: "Preview.png", Type: "image/png", Size: 512}
	tr.Apply(agent.Event{Kind: agent.EvToolStart, ToolID: "tool", ToolName: "mcp__preview__browser_screenshot"})
	tr.Apply(agent.Event{Kind: agent.EvToolResult, ToolID: "tool", Result: preview.ArtifactLine(image)})
	got := items(tr)[0].PreviewImage
	if got == nil || *got != image {
		t.Fatalf("screenshot artifact = %#v", got)
	}
	tr.Apply(agent.Event{Kind: agent.EvToolStart, ToolID: "other", ToolName: "Bash"})
	tr.Apply(agent.Event{Kind: agent.EvToolResult, ToolID: "other", Result: preview.ArtifactLine(image)})
	if got := items(tr)[1].PreviewImage; got != nil {
		t.Fatalf("unrelated tool attached image: %#v", got)
	}
}
