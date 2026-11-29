// Work that waits out a plan limit. A turn of a chat's agent or of a subagent that fails because a
// plan limit was reached, when the reset time of the binding limit is known, does not spend its
// retries: the app waits until the reset (plus limitMargin) and then retries as it does for any
// temporary error, with the carry-on message. The wait is shown as such (model.Retry.Limit), is
// kept in chat.json and subagent.json so that it survives a restart (ResumeLimitWaits), and ends
// with the person's stop or "try now" (RetryNow). A reset more than limitBound away is not waited
// for: a subagent is paused with the reset in its cause, a chat's turn ends with the error naming
// it. With no known reset, or for any other temporary error, retries are as before.
package chats

import (
	"errors"
	"fmt"
	"log"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/model"
)

const (
	// limitMargin is how long after the reset the wait ends, so that the limit has surely reset.
	limitMargin = 30 * time.Second
	// limitBound is the longest wait that is waited out.
	limitBound = 12 * time.Hour
)

// planLimit is what a failed turn says of a plan limit: a zero value is no plan limit with a known
// reset (retries go on as before).
type planLimit struct {
	reset time.Time // when the binding limit resets
	label string    // which limit, when known
	long  bool      // reset is further off than limitBound
}

// waits reports whether the failed turn waits out the limit.
func (l planLimit) waits() bool { return !l.reset.IsZero() && !l.long }

// at is when the wait ends: the reset and the margin.
func (l planLimit) at(m *Manager) time.Time { return l.reset.Add(m.limitMargin) }

// errorText is err with the limit and its reset said, for a limit that is not waited for.
func (l planLimit) errorText(err string) string {
	return fmt.Sprintf("%s (%s resets at %s, too late to wait for)", clip(err, 400), l.name(), l.reset.Local().Format("Mon 2 Jan 15:04"))
}

func (l planLimit) name() string {
	if l.label != "" {
		return "the plan limit " + l.label
	}
	return "the plan limit"
}

// planLimitOf reads what ev, the failed turn of an agent of kind, says of a plan limit: the reset
// the error carried, else the reset of the binding limit of the agent's plan usage. A reset that
// has passed is no known reset.
func (m *Manager) planLimitOf(kind model.AgentKind, ev agent.Event) planLimit {
	if ev.Temporary != agent.TempRate {
		return planLimit{}
	}
	reset, label := ev.ResetsAt, ev.LimitLabel
	if reset.IsZero() && m.LimitReset != nil {
		reset, label = m.LimitReset(kind)
	}
	if reset.IsZero() || !reset.After(m.now()) {
		return planLimit{}
	}
	return planLimit{reset: reset, label: label, long: reset.Sub(m.now()) > m.limitBound}
}

// limitNote is the note of an agent that waits for a plan limit.
func limitNote(reason string, l planLimit, at time.Time) string {
	return fmt.Sprintf("Usage limit reached: %s. %s resets at %s. Waiting until then, and the work carries on by itself at about %s.",
		clip(trimStop(reason), 500), upperFirst(l.name()), l.reset.Local().Format("Mon 2 Jan 15:04"), at.Local().Format("15:04"))
}

func trimStop(s string) string {
	for len(s) > 0 && (s[len(s)-1] == '.' || s[len(s)-1] == ' ') {
		s = s[:len(s)-1]
	}
	return s
}

// chatLimitWait is chatTempFail for a plan limit that is waited out: the retry of c is a wait
// until the reset, which spends no attempt (attempt is the number spent before). c.mu held.
func (m *Manager) chatLimitWait(c *Chat, ev agent.Event, attempt int, l planLimit, out *outbox) agent.Agent {
	at := l.at(m)
	w := &retryWait{attempt: attempt, kind: ev.Temporary, reason: ev.Error, at: at, limit: true}
	w.timer = time.AfterFunc(at.Sub(m.now()), func() { m.chatRetryFire(c, w) })
	c.retry = w
	ups := c.tr.AddNote("error", limitNote(ev.Error, l, at))
	c.tr.SetStatus(model.StatusRetrying)
	out.emitItems(c, ups)
	m.logRetry(c.meta.ID, "", fmt.Sprintf("waits for the usage limit until %s (%s): %s", at.Format(time.RFC3339), l.name(), quoteErr(ev.Error)))
	m.logSave(c)
	return dropProcess(c)
}

// subLimitWait is subTempFail for a plan limit that is waited out; n is the attempts spent. The
// subagent stays running, with its place against the cap. c.mu held.
func (m *Manager) subLimitWait(c *Chat, s *sub, ev agent.Event, n int, l planLimit, out *outbox) {
	sid := s.meta.ID
	at := l.at(m)
	w := &retryWait{attempt: n, kind: ev.Temporary, reason: ev.Error, at: at, limit: true}
	w.timer = time.AfterFunc(at.Sub(m.now()), func() { m.subRetryFire(c, sid, w) })
	s.retry = w
	s.meta.Retry = w.model()
	s.meta.Waiting, s.meta.BgWaiting = false, false
	m.subErrorNote(c, s, limitNote(ev.Error, l, at), out)
	m.flushSub(c, s, false)
	out.emitSub(c, s.meta)
	m.logRetry(c.meta.ID, sid, fmt.Sprintf("waits for the usage limit until %s (%s): %s", at.Format(time.RFC3339), l.name(), quoteErr(ev.Error)))
	c.meta.LimitWaiting = true
	m.logSave(c)
}

// syncLimitMeta sets chat.json's record of limit waits from c's state, before it is written. While
// the server shuts down it leaves the record as it is: the waits it ends are the ones to go on.
// c.mu held.
func (m *Manager) syncLimitMeta(c *Chat) {
	if m.down.Load() || c.tr == nil { // a chat that is not loaded knows of no wait: its record stands
		return
	}
	waiting := false
	c.meta.LimitWait = nil
	if w := c.retry; w != nil && w.limit {
		r := w.model()
		c.meta.LimitWait, waiting = &r, true
	}
	for _, s := range c.subs {
		if s.retry != nil && s.retry.limit {
			waiting = true
		}
	}
	c.meta.LimitWaiting = waiting
}

// rearmChatLimit goes on with the wait of c's agent that a restart cut: its retry is armed for the
// recorded time, at once when that has passed. The chat shows as retrying. c.mu held, c.tr loaded.
func (m *Manager) rearmChatLimit(c *Chat) {
	lw := c.meta.LimitWait
	if lw == nil || c.retry != nil || c.ag != nil {
		return
	}
	c.interrupted = false
	w := &retryWait{attempt: lw.Attempt, kind: agent.Temporary(lw.Kind), reason: lw.Error, at: time.UnixMilli(lw.At), limit: true}
	w.timer = time.AfterFunc(max(0, w.at.Sub(m.now())), func() { m.chatRetryFire(c, w) })
	c.retry = w
	c.tr.SetStatus(model.StatusRetrying)
	m.logRetry(c.meta.ID, "", "limit wait goes on after the restart until "+w.at.Format(time.RFC3339))
}

// rearmSubLimit does the same for the running subagent s whose record says it waited for a plan
// limit. c.mu held, c.tr loaded.
func (m *Manager) rearmSubLimit(c *Chat, s *sub) {
	r := s.meta.Retry
	sid := s.meta.ID
	s.app = true
	w := &retryWait{attempt: r.Attempt, kind: agent.Temporary(r.Kind), reason: r.Error, at: time.UnixMilli(r.At), limit: true}
	w.timer = time.AfterFunc(max(0, w.at.Sub(m.now())), func() { m.subRetryFire(c, sid, w) })
	s.retry = w
	m.logRetry(c.meta.ID, sid, "limit wait goes on after the restart until "+w.at.Format(time.RFC3339))
}

// ResumeLimitWaits goes on, after Load, with the plan-limit waits a restart cut: the chats whose
// record says they or a subagent waited are loaded, which arms the waits (trOf), so that a wait
// whose reset has passed retries at once and no one has to open the chat first.
func (m *Manager) ResumeLimitWaits() {
	for _, c := range m.all() {
		c.mu.Lock()
		if !c.meta.LimitWaiting || c.deleted || m.down.Load() {
			c.mu.Unlock()
			continue
		}
		var out outbox
		if _, err := m.trOf(c, &out); err != nil {
			log.Printf("chats: limit wait of %s: %v", c.meta.ID, err)
		} else {
			m.syncLimitMeta(c) // a record that no longer holds a wait is cleared
			m.logSave(c)
		}
		c.mu.Unlock()
		m.send(out)
	}
}

// ErrNotWaiting is what RetryNow answers when nothing of the chat or subagent waits.
var ErrNotWaiting = errors.New("nothing is waiting to be tried again")

// RetryNow ends the wait of the chat's agent (sid "") or of the subagent sid of chat id (on its branch), a plan
// limit's or a retry's pause, and starts its attempt at once. The attempt is the one the wait was
// for: a limit wait spends none.
func (m *Manager) RetryNow(id, branch, sid string) error {
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return err
	}
	var out outbox
	defer func() { m.send(out) }()
	if sid == "" {
		w := c.retry
		if w == nil || w.started || w.ticket != nil {
			c.mu.Unlock()
			return ErrNotWaiting
		}
		w.timer.Stop()
		m.logRetry(c.meta.ID, "", "try now asked")
		c.mu.Unlock()
		m.chatRetryFire(c, w)
		return nil
	}
	if _, err := m.trOf(c, &out); err != nil {
		c.mu.Unlock()
		return err
	}
	s := c.subs[sid]
	if s == nil {
		c.mu.Unlock()
		return ErrNoSubagent
	}
	w := s.retry
	if w == nil || w.started || w.ticket != nil {
		c.mu.Unlock()
		return ErrNotWaiting
	}
	w.timer.Stop()
	m.logRetry(c.meta.ID, sid, "try now asked")
	c.mu.Unlock()
	m.subRetryFire(c, sid, w)
	return nil
}
