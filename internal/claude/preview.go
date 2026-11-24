package claude

import (
	"encoding/json"

	"ai-whiteboard/internal/agent"
)

// ToolInventory is a snapshot of the agent's reported tools and connector status.
func (p *proc) ToolInventory() []agent.ToolStatus {
	if inventory := p.inventory.Load(); inventory != nil {
		return *inventory
	}
	return nil
}

func (p *proc) captureToolInventory(message map[string]any) {
	var report []agent.ToolStatus
	added := map[string]bool{}
	for _, v := range list(message["tools"]) {
		if name := str(v); name != "" {
			report = append(report, agent.ToolStatus{Name: name, State: "discovered"})
			added[name] = true
		}
	}
	serverState := ""
	for _, v := range list(message["mcp_servers"]) {
		server := obj(v)
		if str(server["name"]) == "preview" {
			serverState = str(server["status"])
			break
		}
	}
	if serverState == "failed" || serverState == "disabled" || serverState == "needs-auth" {
		report = append(report, agent.ToolStatus{Name: "preview", State: "unavailable", Reason: "Claude reports Preview MCP as " + serverState + ". Restart the agent session or check its settings."})
	}
	initial := report
	p.inventory.Store(&initial)
	report = append([]agent.ToolStatus(nil), report...)
	go func() {
		raw, err := p.request("get_context_usage")
		if err != nil {
			return
		}
		var usage usageAnswer
		if json.Unmarshal(raw, &usage) != nil {
			return
		}
		for _, tool := range usage.MCPTools {
			if tool.Name == "" || added[tool.Name] {
				continue
			}
			report = append(report, agent.ToolStatus{Name: tool.Name, State: "discovered"})
		}
		p.inventory.Store(&report)
	}()
}
