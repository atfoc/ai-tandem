package preview

import (
	"encoding/hex"
	"encoding/json"
	"strings"

	"ai-whiteboard/internal/model"
)

const artifactPrefix = "Tandem preview screenshot "

func ArtifactLine(image model.Image) string {
	raw, _ := json.Marshal(image)
	return artifactPrefix + string(raw)
}

// Artifact reads the reference returned by the Tandem screenshot tool. The image API
// still resolves the ID in the top-level chat's own store.
func Artifact(tool, result string) *model.Image {
	if tool != "mcp__preview__browser_screenshot" && tool != "preview: browser_screenshot" {
		return nil
	}
	after, ok := strings.CutPrefix(strings.TrimSpace(result), artifactPrefix)
	if !ok {
		return nil
	}
	line, _, _ := strings.Cut(after, "\n")
	var image model.Image
	if json.Unmarshal([]byte(line), &image) != nil || len(image.ID) != 64 || image.Size <= 0 || image.Size > model.ImageMaxBytes {
		return nil
	}
	if _, err := hex.DecodeString(image.ID); err != nil || image.ID != strings.ToLower(image.ID) {
		return nil
	}
	switch image.Type {
	case "image/png", "image/jpeg", "image/webp":
		return &image
	default:
		return nil
	}
}
