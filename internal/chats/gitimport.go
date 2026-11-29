// The import of a Git worker's branches (internal/gitworker, Import). A Git worker's run ends
// whenever its process leaves running: it finishes, fails, is stopped, or is paused. Each such end
// starts an import, which the app does itself, so no agent has to reach into the clone. The import
// runs with no chat's lock held. Its result is recorded on the subagent (model.Subagent.Import)
// and written.
//
// An owed result waits for its import: the result names the branches, so it is handed to the
// parent only once they are in the source repository. Until then the subagent is still running for
// its parent (runningKids), so the parent neither finishes nor takes the result without it, and the
// worker cannot be resumed (resumeRefusal). Every other end (a stop the parent asked for, a pause,
// a shutdown) imports without waiting, since nothing is handed over for it.
//
// A run whose import never recorded anything (the server stopped while it was under way) is
// imported when its chat is loaded, and an owed result waits for that import too, so no result is
// handed over without its branches.
//
// Imports are one at a time for the whole server (Manager.importMu), so the record of a worker
// never moves back to an older import of it: the last import to read the clone is the last to
// write the record.
package chats

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ai-whiteboard/internal/gitworker"
	"ai-whiteboard/internal/model"
)

// importWait is how long Shutdown waits for the imports under way, so that a worker whose run
// ended as the server stopped is imported before it goes.
const importWait = 30 * time.Second

// startImport starts the import of s's branches, when s is a Git worker: its run has ended. gated
// says its owed result waits for the import: s.importing counts those, and the parent is not told
// of the result before the last of them is done. c.mu held.
func (m *Manager) startImport(c *Chat, s *sub, gated bool) {
	if s.meta.GitWorkspace.Path == "" {
		return
	}
	if gated {
		s.importing++
	}
	s.importJobs++
	m.imports.Add(1)
	go m.importWorker(c, s.meta.ID, gated)
}

// importWorker is the import a startImport started. It reads the clone with no lock held, then
// records what it brought home and, for a gated one, hands the owed result on as a turn that
// ends (deliverSub or deliver), as a completion does when it becomes owed.
func (m *Manager) importWorker(c *Chat, sid string, gated bool) {
	defer m.imports.Done()
	m.importMu.Lock()
	defer m.importMu.Unlock()

	c.mu.Lock()
	var binding model.GitWorkspace
	if s := c.subs[sid]; s != nil {
		binding = s.meta.GitWorkspace
	}
	c.mu.Unlock()

	var res model.GitImport
	var err error
	if binding.Path != "" {
		imp := m.importClone
		if imp == nil {
			imp = gitworker.Import
		}
		res, err = imp(m.Store.P.Root, binding, sid)
		if err != nil {
			log.Printf("chats: import the branches of worker %s/%s: %v", c.meta.ID, sid, err)
			err = errors.New(scrubClone(err.Error(), binding.Path))
		}
		res.Error = scrubClone(res.Error, binding.Path)
	}

	var out outbox
	var aft after
	var gone model.GitWorkspace
	remove := false
	c.mu.Lock()
	if s := c.subs[sid]; s != nil {
		s.importJobs--
		if binding.Path != "" {
			m.recordImport(c, s, res, err, &out)
		}
		if gated {
			s.importing--
			// The last gated import hands the owed result on, unless the subagent runs again: a
			// run that begins again owes its result afresh at its own end.
			if s.importing == 0 && s.meta.Delivery.Owed() && s.meta.Status != model.SubRunning {
				if p := c.subs[s.meta.Parent]; p != nil {
					aft.add(m.deliverSub(c, p, &out))
				} else {
					aft.add(m.deliver(c, &out))
				}
			}
		}
		gone, remove = m.cloneDue(c, s)
	}
	out.emitCounts(c)
	c.mu.Unlock()
	m.send(out)
	m.finish(c, &aft)
	if remove {
		removeClone(m.Store.P.Root, gone)
	}
}

// recordImport puts what an import brought home on s's record and writes it. A failed import keeps
// the branches imported before and says why. A chat that was deleted has no record to write. c.mu held.
func (m *Manager) recordImport(c *Chat, s *sub, res model.GitImport, err error, out *outbox) {
	var prev model.GitImport
	if s.meta.Import != nil {
		prev = *s.meta.Import
	}
	next := &model.GitImport{Branches: prev.Branches, Uncommitted: prev.Uncommitted}
	if err != nil {
		next.Error = err.Error()
	} else {
		next.Branches = mergeBranches(prev.Branches, res.Branches)
		next.Uncommitted = res.Uncommitted
		next.Error = res.Error
	}
	s.meta.Import = next
	if c.deleted {
		return
	}
	m.saveSub(c, s)
	out.emitSub(c, s.meta)
}

// startLoadImports starts the imports that the load of c owes (loadSubs): those of the Git workers
// whose runs the restart ended, and those whose import never recorded anything. One whose result
// is owed waits for its import, as a run that ends does. c.mu held.
func (m *Manager) startLoadImports(c *Chat) {
	for _, s := range c.subs {
		if s.importAtLoad {
			s.importAtLoad = false
			m.startImport(c, s, s.meta.Delivery.Owed())
		}
	}
}

// cloneRemovable is the clone recorded by sa, when the switch of Settings is on and the clone may
// go: its subagent is not a copy's, and its last import went through. The caller decides whether
// the chat is deleted and whether an import is still to come.
func (m *Manager) cloneRemovable(sa model.Subagent) (model.GitWorkspace, bool) {
	if sa.GitWorkspace.Path == "" || sa.NotCarried || sa.Import == nil || sa.Import.Error != "" {
		return model.GitWorkspace{}, false
	}
	on := false
	m.Store.Read(func(st *model.State) { on = st.Settings.RemoveWorkerClones })
	return sa.GitWorkspace, on
}

// cloneDue is the clone of s, a Git worker of c, when it may be removed now: c is deleted (its
// worker can never be resumed or messaged again), no import of s is still to come, and
// cloneRemovable says so. A clone whose last import failed is kept, so that its branches can still
// be imported. c.mu held.
func (m *Manager) cloneDue(c *Chat, s *sub) (model.GitWorkspace, bool) {
	if !c.deleted || s.importJobs > 0 {
		return model.GitWorkspace{}, false
	}
	return m.cloneRemovable(s.meta)
}

// workerClonesOf returns the clones of a deleted chat and of its branches that may be removed. A
// chat object that is loaded has its records in memory; one that is not has them on disk, which
// are read here, before the chat's folder goes. Nothing of an unloaded chat runs, so no import of
// it is to come. The chats were retired (deleted) before this is called. Nothing is locked but
// each chat's own mu, one at a time.
func (m *Manager) workerClonesOf(chats []*Chat) []model.GitWorkspace {
	var out []model.GitWorkspace
	for _, c := range chats {
		c.mu.Lock()
		if c.tr != nil {
			for _, s := range c.subs {
				if b, ok := m.cloneDue(c, s); ok {
					out = append(out, b)
				}
			}
		} else {
			out = append(out, m.diskClones(c.meta.ID)...)
		}
		c.mu.Unlock()
	}
	return out
}

// diskClones returns the clones that the records of chat id on disk say may be removed (cloneRemovable).
func (m *Manager) diskClones(id string) []model.GitWorkspace {
	dir := filepath.Join(m.chatDir(id), "subagents")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []model.GitWorkspace
	for _, e := range ents {
		raw, err := os.ReadFile(filepath.Join(dir, e.Name(), "subagent.json"))
		if err != nil {
			continue
		}
		var sa model.Subagent
		if json.Unmarshal(raw, &sa) != nil {
			continue
		}
		if b, ok := m.cloneRemovable(sa); ok {
			out = append(out, b)
		}
	}
	return out
}

// removeClone removes a clone the switch of Settings says is no longer needed. It goes only if it
// is still the clone recorded in the pool (gitworker.Remove). The branches the import brought home
// are in the repository, and they stay.
func removeClone(appRoot string, b model.GitWorkspace) {
	if err := gitworker.Remove(appRoot, b); err != nil {
		log.Printf("chats: remove worker clone %s: %v", b.Path, err)
	}
}

// scrubClone takes the clone's folder out of text an import failed with: the result names the
// branches and does not give the clone's path, as the spawn receipt does not.
func scrubClone(text, path string) string {
	if path == "" {
		return text
	}
	return strings.ReplaceAll(text, path, "the clone")
}

// mergeBranches is the record after an import: every branch of prev, and each of got in place of
// the one of its name. Branches are kept in name order.
func mergeBranches(prev, got []model.ImportedBranch) []model.ImportedBranch {
	byName := map[string]model.ImportedBranch{}
	for _, b := range prev {
		byName[b.Name] = b
	}
	for _, b := range got {
		byName[b.Name] = b
	}
	if len(byName) == 0 {
		return nil
	}
	out := make([]model.ImportedBranch, 0, len(byName))
	for _, b := range byName {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// waitImports waits, for importWait at most, for the imports under way (Shutdown).
func (m *Manager) waitImports() {
	done := make(chan struct{})
	go func() {
		m.imports.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(importWait):
		log.Printf("chats: some Git workers' branches were not imported before the server stopped")
	}
}
