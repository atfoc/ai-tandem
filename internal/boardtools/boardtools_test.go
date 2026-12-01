package boardtools

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestTools(t *testing.T) {
	want := []string{"list_boards", "read_board", "get_view", "get_image", "apply", "delete_elements", "create_board", "show_board"}
	if len(Tools) != len(want) {
		t.Fatalf("len(Tools) = %d, want %d", len(Tools), len(want))
	}
	for i, tool := range Tools {
		if tool.Name != want[i] {
			t.Errorf("Tools[%d].Name = %q, want %q", i, tool.Name, want[i])
		}
		if tool.Description == "" {
			t.Errorf("%s: empty Description", tool.Name)
		}
		if tool.Summary == "" {
			t.Errorf("%s: empty Summary", tool.Name)
		}
		if tool.Schema == nil || tool.Schema["type"] != "object" {
			t.Errorf("%s: schema is not an object schema", tool.Name)
		}
		if _, err := json.Marshal(tool.Schema); err != nil {
			t.Errorf("%s: schema does not marshal: %v", tool.Name, err)
		}
		if !IsTool(tool.Name) {
			t.Errorf("%s: IsTool says no", tool.Name)
		}
	}
	if IsTool("rm_rf") {
		t.Error("IsTool accepted an unknown tool")
	}
	for _, tname := range []string{"spawn_subagent", "stop_subagent", "list_subagent_models", "resume_subagent", "message_subagent", "answer_subagent"} {
		if IsTool(tname) {
			t.Errorf("IsTool(%q) = true, spawn-family names are not board tools", tname)
		}
	}
}

func TestSpawnFamily(t *testing.T) {
	want := []string{"spawn_subagent", "stop_subagent", "list_subagent_models", "resume_subagent", "message_subagent", "answer_subagent"}
	if len(SpawnFamily) != len(want) {
		t.Fatalf("len(SpawnFamily) = %d, want %d", len(SpawnFamily), len(want))
	}
	for i, tool := range SpawnFamily {
		if tool.Name != want[i] {
			t.Errorf("SpawnFamily[%d].Name = %q, want %q", i, tool.Name, want[i])
		}
		if tool.Description == "" {
			t.Errorf("%s: empty Description", tool.Name)
		}
		if tool.Schema == nil || tool.Schema["type"] != "object" {
			t.Errorf("%s: schema is not an object schema", tool.Name)
		}
		if _, err := json.Marshal(tool.Schema); err != nil {
			t.Errorf("%s: schema does not marshal: %v", tool.Name, err)
		}
		if !IsSpawnFamily(tool.Name) {
			t.Errorf("%s: IsSpawnFamily says no", tool.Name)
		}
		if IsTool(tool.Name) {
			t.Errorf("%s: IsTool should be false", tool.Name)
		}
	}
	if IsSpawnFamily("apply") {
		t.Error("IsSpawnFamily accepted a board tool")
	}
	// The polling tool is gone: results are pushed to the agent.
	if IsSpawnFamily("wait_subagents") || IsTool("wait_subagents") {
		t.Error("wait_subagents is still a tool")
	}

	var spawn Tool
	for _, tool := range SpawnFamily {
		if tool.Name == "spawn_subagent" {
			spawn = tool
			break
		}
	}
	if spawn.Name == "" {
		t.Fatal("spawn_subagent missing")
	}
	props, _ := spawn.Schema["properties"].(map[string]any)
	if props == nil {
		t.Fatal("spawn_subagent has no properties")
	}
	if _, ok := props["background"]; ok {
		t.Error("spawn_subagent schema has a background property")
	}
	if _, ok := props["prompt"]; !ok {
		t.Error("spawn_subagent schema missing prompt")
	}
	if !strings.Contains(spawn.Description, "distinct description") {
		t.Error("spawn_subagent description does not tell callers to give parallel spawns distinct descriptions")
	}
	// The description is the only steering Cursor and pi chats get: the result arrives as a message
	// from the app, the agent ends its turn, and it neither polls nor sleeps.
	for _, want := range []string{
		"the app sends you the result as a message",
		"<subagent-results>",
		"end your turn when you have nothing else to do",
		"do not poll, sleep",
	} {
		if !strings.Contains(spawn.Description, want) {
			t.Errorf("spawn_subagent description lacks %q: %q", want, spawn.Description)
		}
	}
	for _, tool := range SpawnFamily {
		if strings.Contains(tool.Description, "wait_subagents") || strings.Contains(tool.Summary, "wait_subagents") {
			t.Errorf("%s still names wait_subagents: %q", tool.Name, tool.Description)
		}
	}
}

// TestSpawnPointsToModelList: spawn_subagent names list_subagent_models where an agent picks a
// model or effort, and the pointer changes neither the earlier text nor the arguments.
func TestSpawnPointsToModelList(t *testing.T) {
	var spawn Tool
	for _, tool := range SpawnFamily {
		if tool.Name == "spawn_subagent" {
			spawn = tool
			break
		}
	}
	if spawn.Name == "" {
		t.Fatal("spawn_subagent missing")
	}
	const before = "Start one subagent run and return immediately with a receipt naming its sid. " +
		"The run continues in the background, and there is nothing to call for its result: " +
		"when the subagent finishes, the app sends you the result as a message, in a " +
		"<subagent-results> block written by the app, not by the user. " +
		"After spawning, end your turn when you have nothing else to do; " +
		"do not poll, sleep or run commands to wait for a subagent. " +
		"Parallel spawn_subagent calls need distinct descriptions so their arguments differ. " +
		"Every spawn is asynchronous: there is no background parameter."
	const pointer = " To name a model or effort, first call list_subagent_models: it lists the model ids and efforts each agent accepts."
	if spawn.Description != before+pointer {
		t.Errorf("spawn_subagent description = %q, want the earlier text followed by %q", spawn.Description, pointer)
	}

	props, _ := spawn.Schema["properties"].(map[string]any)
	for _, name := range []string{"model", "effort"} {
		p, _ := props[name].(map[string]any)
		desc, _ := p["description"].(string)
		if !strings.Contains(desc, "list_subagent_models") {
			t.Errorf("%s description does not name list_subagent_models: %q", name, desc)
		}
	}
	for _, name := range []string{"prompt", "description", "agent", "model", "effort", "git", "network"} {
		if _, ok := props[name]; !ok {
			t.Errorf("spawn_subagent schema missing %s", name)
		}
	}
	if len(props) != 7 {
		t.Errorf("spawn_subagent schema has %d properties, want 7: %v", len(props), props)
	}
	if req, _ := spawn.Schema["required"].([]string); len(req) != 1 || req[0] != "prompt" {
		t.Errorf("spawn_subagent required = %v, want [prompt]", spawn.Schema["required"])
	}
	const summary = `{"prompt": "...", "description"?: "...", "agent"?: "claude|cursor|codex|pi", "model"?: "...", "effort"?: "...", "git"?: true, "network"?: true}`
	if spawn.Summary != summary {
		t.Errorf("spawn_subagent summary = %q, want %q", spawn.Summary, summary)
	}
}

func getImageTool(t *testing.T) Tool {
	t.Helper()
	for _, tool := range Tools {
		if tool.Name == "get_image" {
			return tool
		}
	}
	t.Fatal("no get_image tool")
	return Tool{}
}

// The description is all an agent knows about get_image: key phrases of each rule are pinned, not the whole text.
func TestGetImageDescription(t *testing.T) {
	d := getImageTool(t).Description
	for _, want := range []string{
		"selection (the elements the user has selected; needs a window that shows the board",
		"for any other board, or with no window open, use all, refs or rect",
		"all (everything on the board",
		"refs (the elements in refs, with their bound text",
		"a frame's children and the elements an arrow joins are not added",
		"rect (the elements completely inside rect, in board coordinates",
		"one that sticks out is left out",
		"a rotated one by its rotated box",
		"the bound text of a contained shape or arrow is drawn with it",
		"rect compares exact coordinates while read_board prints rounded numbers, so leave a margin",
		"refs is used only with scope refs and rect only with scope rect; with any other scope they are ignored",
		"A selected frame is drawn without its children",
		"Without scope: the selection if the board is on the user's screen and something is selected on it, else all",
		"scale is 1 by default, above 0 and at most 2 (a larger value is used as 2; below 1 gives a smaller picture)",
		"background false makes the picture transparent",
		"over 8192 px on its longest side or over 32 megapixels is refused with its size",
		"ask again for a smaller scope or scale",
		"Errors: NO_SELECTION, EMPTY, UNKNOWN_REF, TOO_LARGE, BAD_ARGS, RENDER_FAILED.",
	} {
		if !strings.Contains(d, want) {
			t.Errorf("get_image description lost %q:\n%s", want, d)
		}
	}
}

// The screen tools say in their descriptions that they need a window, and that the board can be worked on without one.
func TestScreenToolDescriptionsNeedAWindow(t *testing.T) {
	want := map[string]string{
		"get_view":   "Needs a window that shows this chat's board; if none does, it says so, and read_board still works.",
		"show_board": "Needs a window that shows this chat's board; if none does, it says so, and your changes are saved in the board all the same.",
	}
	for _, tool := range Tools {
		if w, ok := want[tool.Name]; ok {
			if !strings.Contains(tool.Description, w) {
				t.Errorf("%s description lost %q:\n%s", tool.Name, w, tool.Description)
			}
			delete(want, tool.Name)
		}
	}
	for name := range want {
		t.Errorf("no %s tool", name)
	}
}

func TestGetImageSchema(t *testing.T) {
	tool := getImageTool(t)
	props, _ := tool.Schema["properties"].(map[string]any)
	scope, _ := props["scope"].(map[string]any)
	if scope["type"] != "string" {
		t.Errorf("scope type = %v", scope["type"])
	}
	enum, _ := scope["enum"].([]any)
	if len(enum) != 4 || enum[0] != "selection" || enum[1] != "all" || enum[2] != "refs" || enum[3] != "rect" {
		t.Errorf("scope enum = %v, want selection, all, refs, rect", enum)
	}
	for _, name := range []string{"board", "scope", "refs", "rect", "scale", "background"} {
		if _, ok := props[name]; !ok {
			t.Errorf("get_image has no %q property", name)
		}
	}
	if req, ok := tool.Schema["required"]; ok && req != nil {
		t.Errorf("get_image requires %v, every argument is optional", req)
	}
	rect, _ := props["rect"].(map[string]any)
	if got, _ := rect["required"].([]string); len(got) != 4 {
		t.Errorf("rect required = %v, want x, y, width, height", rect["required"])
	}
	scale, _ := props["scale"].(map[string]any)
	if !strings.Contains(scale["description"].(string), "at most 2") {
		t.Errorf("scale description = %v", scale["description"])
	}
	for _, want := range []string{"selection|all|refs|rect", "scale"} {
		if !strings.Contains(tool.Summary, want) {
			t.Errorf("Summary %q lost %q", tool.Summary, want)
		}
	}
}

// resume_subagent is in the spawn family, takes a sid alone, and reads the same to a subagent.
func TestSpawnFamilyHasResume(t *testing.T) {
	var names []string
	for _, tool := range SpawnFamily {
		names = append(names, tool.Name)
	}
	if want := []string{"spawn_subagent", "stop_subagent", "list_subagent_models", "resume_subagent", "message_subagent", "answer_subagent"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("SpawnFamily names %v, want %v", names, want)
	}
	tool := SpawnFamily[3]
	if req, _ := tool.Schema["required"].([]string); !reflect.DeepEqual(req, []string{"sid"}) {
		t.Errorf("resume_subagent requires %v", tool.Schema["required"])
	}
	if props := tool.Schema["properties"].(map[string]any); len(props) != 1 || props["sid"] == nil {
		t.Errorf("resume_subagent parameters %v", props)
	}
	if !IsSpawnFamily("resume_subagent") || IsTool("resume_subagent") {
		t.Error("resume_subagent is not a spawn-family tool alone")
	}
	if sub := SpawnFamilyForSub([]Agent{{Kind: "claude"}})[3]; sub.Name != "resume_subagent" || sub.Description != tool.Description {
		t.Errorf("resume_subagent for a subagent: %q", sub.Description)
	}
}

func TestAskToolShape(t *testing.T) {
	if len(AskTools) != 1 || AskTools[0].Name != "ask_user" || !IsAskTool("ask_user") || IsAskTool("get_usage") {
		t.Fatalf("ask tools %+v", AskTools)
	}
	if IsTool("ask_user") || IsUsageTool("ask_user") || IsSpawnFamily("ask_user") {
		t.Error("ask_user is in another list too")
	}
	if AskTools[0].Summary == "" || AskTools[0].Schema["required"] == nil {
		t.Errorf("ask_user %+v", AskTools[0])
	}
}
