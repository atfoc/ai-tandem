// The network a Codex worker may be given: asked for by its orchestrator (SpawnSubRequest.Network),
// honoured only while the person's setting (model.Settings.CodexWorkerNetwork) allows it.
package chats

import (
	"errors"

	"ai-whiteboard/internal/model"
)

// ErrNetworkNever is what a request for a worker with network answers while the setting is "never".
var ErrNetworkNever = errors.New("the person's setting \"Codex worker network\" is never, so a subagent cannot be given network access: " +
	"nothing was started. Spawn it without network and do the step that needs it yourself")

// networkAllowed is nil when the setting lets Codex workers have network, ErrNetworkNever otherwise.
func (m *Manager) networkAllowed() error {
	on := false
	m.Store.Read(func(st *model.State) { on = st.Settings.CodexWorkerNetwork == model.NetworkAny })
	if !on {
		return ErrNetworkNever
	}
	return nil
}
