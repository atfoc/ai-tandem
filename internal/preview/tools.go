package preview

import (
	"encoding/json"
	"slices"
	"strings"
)

type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	Action      string         `json:"-"`
	Annotations map[string]any `json:"annotations,omitempty"`
}

type toolSpec struct {
	name, action, description string
	fields                    string
}

var specs = []toolSpec{
	{"session_tools", "tools", "List Tandem Preview tools and report their connection and runtime status.", ""},
	{"preview_list", "list", "List launch configurations, previews, startup state, and approvals awaiting the user.", ""},
	{"preview_start", "start", "Start a named .claude/launch.json configuration, or attach to a running HTTP(S) URL. Check preview_list if starting or awaiting approval.", "name:string url:string executable:string args:array cwd:string env:env port:integer autoPort:boolean device:any"},
	{"preview_stop", "stop", "Stop a preview and any development server Tandem started for it.", ""},
	{"preview_restart", "restart", "Stop a preview and request approval to restart its dev server and browser.", ""},
	{"preview_logs", "logs", "Read the development server's recent output.", ""},
	{"browser_status", "status", "Read the current page URL, title, tabs, engine, and device.", ""},
	{"browser_navigate", "navigate", "Navigate a preview page to an HTTP(S) URL. New origins require the user's approval.", "url:string!"},
	{"browser_back", "back", "Go back one page.", ""},
	{"browser_forward", "forward", "Go forward one page.", ""},
	{"browser_reload", "reload", "Reload the active page.", ""},
	{"browser_snapshot", "snapshot", "Read the accessibility tree with element references for interactions.", ""},
	{"browser_dom", "dom", "Read a bounded DOM excerpt from the current page.", "selector:string"},
	{"browser_console", "console", "Read recent browser console output. Use the returned sequence to read only newer entries.", "since:integer"},
	{"browser_errors", "errors", "Read page exceptions and request failures.", "since:integer"},
	{"browser_screenshot", "screenshot", "Capture and attach a screenshot of the viewport, page, or selected element to the chat.", "fullPage:boolean selector:string ref:string scale:string"},
	{"browser_resize", "resize", "Resize or emulate desktop, tablet, phone, or a custom device. phone is 375×812 CSS pixels with touch and DPR 3.", "device:any!"},
	{"browser_tabs", "tabs", "List the tabs in this preview.", ""},
	{"browser_new_tab", "new_tab", "Open a browser tab, optionally at a URL.", "url:string"},
	{"browser_select_tab", "select_tab", "Select a tab.", "tab:string!"},
	{"browser_close_tab", "close_tab", "Close a tab.", "tab:string"},
	{"browser_click", "click", "Click an element by snapshot reference, selector, or CSS viewport coordinates.", "ref:string selector:string x:number y:number"},
	{"browser_tap", "tap", "Tap an element or viewport coordinates with emulated touch.", "ref:string selector:string x:number y:number"},
	{"browser_type", "type", "Enter text in an element or the currently focused field.", "text:string! ref:string selector:string"},
	{"browser_key", "key", "Press a browser key or key chord.", "key:string!"},
	{"browser_scroll", "scroll", "Scroll by horizontal and vertical CSS-pixel deltas.", "x:number y:number deltaX:number deltaY:number"},
	{"browser_wait", "wait", "Wait briefly for text, a selector, or a URL to match.", "text:string selector:string url:string timeout:integer"},
}

func Tools() []Tool {
	out := make([]Tool, 0, len(specs))
	for _, spec := range specs {
		props := map[string]any{}
		required := []string{}
		if spec.action != "tools" && spec.action != "list" && spec.action != "start" {
			props["previewId"] = map[string]any{"type": "string", "description": "The ID from preview_list. Can be omitted when exactly one preview is ready."}
		}
		for _, field := range strings.Fields(spec.fields) {
			name, typ, _ := strings.Cut(field, ":")
			if strings.HasSuffix(typ, "!") {
				required = append(required, name)
				typ = strings.TrimSuffix(typ, "!")
			}
			switch typ {
			case "array":
				props[name] = map[string]any{"type": "array", "items": map[string]string{"type": "string"}}
			case "env":
				props[name] = map[string]any{"type": "object", "additionalProperties": map[string]string{"type": "string"}}
			case "any":
				props[name] = map[string]any{"anyOf": []any{
					map[string]any{"type": "string"},
					map[string]any{"type": "object", "properties": map[string]any{
						"width": map[string]string{"type": "integer"}, "height": map[string]string{"type": "integer"},
						"dpr": map[string]string{"type": "number"}, "touch": map[string]string{"type": "boolean"},
						"mobile": map[string]string{"type": "boolean"}, "orientation": map[string]string{"type": "string"},
						"screenWidth": map[string]string{"type": "integer"}, "screenHeight": map[string]string{"type": "integer"},
					}},
				}}
			default:
				props[name] = map[string]string{"type": typ}
			}
		}
		var annotations map[string]any
		if !mutates(spec.action) || spec.action == "tools" || spec.action == "list" || spec.action == "logs" {
			annotations = map[string]any{"readOnlyHint": true}
		}
		out = append(out, Tool{Name: spec.name, Description: spec.description, Action: spec.action, Annotations: annotations, InputSchema: map[string]any{
			"type": "object", "properties": props, "required": required,
		}})
	}
	return out
}

func ToolAction(name string) string {
	for _, spec := range specs {
		if name == spec.name {
			return spec.action
		}
	}
	return ""
}

func ToolStatus(runtime Status, report []Status) []Status {
	out := make([]Status, 0, len(specs)+len(report))
	byName := map[string]Status{}
	for _, status := range report {
		byName[status.Name] = status
	}
	for _, spec := range specs {
		name := spec.name
		reported, ok := byName["mcp__preview__"+name]
		if !ok {
			reported, ok = byName[name]
		}
		s := Status{Name: name, State: "configured", Reason: "Tool discovery has not been confirmed for this agent process."}
		if ok {
			s.State, s.Reason, s.Recovery = reported.State, reported.Reason, reported.Recovery
			delete(byName, reported.Name)
		}
		if connector, ok := byName["preview"]; ok && connector.State == "unavailable" {
			s.State, s.Reason, s.Recovery = connector.State, connector.Reason, connector.Recovery
		}
		if runtime.State == "unavailable" && strings.HasPrefix(spec.name, "browser_") {
			s.State, s.Reason, s.Recovery = "unavailable", runtime.Reason, runtime.Recovery
		}
		if runtime.State == "screenshot-only" && strings.HasPrefix(spec.name, "browser_") {
			switch spec.action {
			case "status", "screenshot", "resize", "navigate", "tabs":
			default:
				s.State, s.Reason, s.Recovery = "unavailable", runtime.Reason, runtime.Recovery
			}
		}
		out = append(out, s)
	}
	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	slices.Sort(names)
	for _, name := range names {
		out = append(out, byName[name])
	}
	return out
}

// mutates distinguishes interaction from inspection while a human has control of the page.
func mutates(action string) bool {
	switch action {
	case "status", "snapshot", "dom", "console", "errors", "screenshot", "tabs", "wait":
		return false
	default:
		return true
	}
}

func BrowserAction(action string) bool {
	switch action {
	case "pointer", "insert_text":
		return true
	}
	for _, spec := range specs {
		if strings.HasPrefix(spec.name, "browser_") && spec.action == action {
			return true
		}
	}
	return false
}

func ReadLaunchRequest(args map[string]any) (LaunchRequest, error) {
	raw, err := json.Marshal(args)
	if err != nil {
		return LaunchRequest{}, err
	}
	var request LaunchRequest
	err = json.Unmarshal(raw, &request)
	return request, err
}

const Instructions = "For a web run or verification in Tandem, use the Preview MCP tools. Check session_tools and preview_list, then use preview_start with a named launch configuration or an existing app URL. When Tandem requests an approval, the user answers it in the chat and your call waits for the answer; if it returns approval_required, call it again to keep waiting. If a request is denied, do not retry it, and never start the server through the shell to get around it: shell sandboxes may not bind ports, and servers belong to Preview. Keep URLs whole, including path, query and fragment. A preview left idle stops by itself; call preview_start with the same name to restart it. Use browser snapshots for interactions, browser_screenshot for visual evidence, and browser_errors for runtime failures. Use the phone preset for 375×812 touch testing. After editing a web app, run an automatic browser check if its selected launch entry sets autoVerify to true. An explicit request to verify works independently of that setting. If the required browser action is unavailable, report browser verification blocked with the reason and any checks you completed."
