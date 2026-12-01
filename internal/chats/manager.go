// Package chats owns the chats: one agent per branch of a chat, the agent's events turned into items,
// persistence (chat.json, items.jsonl, subagents/<sid>/) and the sticky defaults a chat's settings feed.
// (The prototype's Chats and Chat in chats.go.)
package chats

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"ai-whiteboard/internal/agent"
	"ai-whiteboard/internal/boards"
	"ai-whiteboard/internal/claude"
	"ai-whiteboard/internal/defaults"
	"ai-whiteboard/internal/editorbridge"
	"ai-whiteboard/internal/model"
	"ai-whiteboard/internal/prompts"
	"ai-whiteboard/internal/store"
	"ai-whiteboard/internal/transcript"
	"ai-whiteboard/internal/usable"
)

type Deps struct {
	Store    *store.Store
	Bridge   *editorbridge.Bridge
	Boards   *boards.Service
	Spawners map[model.AgentKind]agent.Spawner
	Namers   map[model.AgentKind]Namer // per-agent auto namers; a missing entry means chats of that agent are not named
	// Accounts are the Claude accounts, each an agent kind of its own (accounts.go); nil = none.
	Accounts             Accounts
	DefaultCwd           string
	Preview              bool // advertise the Tandem Preview tools to project chats
	StopPreviewsForChat  func(string)
	StopPreviewsForAgent func(model.AgentKind)
	StopPreviewForWorker func(chat, branch, sid string)
	MCPURL               string // the fixed MCP endpoint handed to every chat, http://localhost:6006/mcp
	// Agents is the list of the agents this server can use: a chat is made, given an agent or
	// started only with one of them. nil = no look-up: every kind is usable.
	Agents *usable.Set
	// ImageWait is how long an image that was never sent and that no draft names is kept after
	// its last use (see images.go); 0 = an hour. Shorter in a test. The cleanup that runs by
	// itself (CleanImages) looks twelve times in it.
	ImageWait time.Duration
	// RetryFirst is the first pause of the retry schedule (retry.go); 0 = the production 20 s.
	// Only a test sets it (cmd's AIWB_TEST_WAITS retry=).
	RetryFirst time.Duration
	// LimitReset reads when the plan limit that binds agent kind resets, and its name, from the
	// last plan usage the app holds in memory (limitwait.go); zero time = not known. nil = never
	// known: only an error that says so gives a reset.
	LimitReset func(kind model.AgentKind) (resetsAt time.Time, label string)
}

type Manager struct {
	Deps

	mu       sync.Mutex
	chats    map[string]*Chat
	naming   sync.WaitGroup   // the auto namer goroutines Send starts
	handoffs sync.WaitGroup   // the deliveries of subagent results being given to an agent (handOff)
	now      func() time.Time // the clock subagents' times come from; tests replace it

	importMu sync.Mutex     // one import of a Git worker's branches at a time, for the server (gitimport.go)
	imports  sync.WaitGroup // the imports of Git workers' branches under way (startImport)
	// importClone makes the import of a Git worker's branches; nil = gitworker.Import. A test replaces it.
	importClone func(appRoot string, b model.GitWorkspace, sid string) (model.GitImport, error)

	// subQuietWait is how long a subagent's process may stay silent before results it was handed
	// during a turn of its own count as read in that turn (the constant of that name; tests lower it).
	subQuietWait time.Duration
	// bgQuietWait is how long an agent that waits on background work, and has none running any
	// more, may stay without a turn before it counts as done (the constant of that name; tests
	// lower it). See background.go.
	bgQuietWait time.Duration
	// retryWaits are the pauses before the attempts of a retry (retrySchedule, scaled by
	// Deps.RetryFirst); retryJitter spreads each one (defaultJitter; a test sets the identity).
	// retryGate limits the retries that start at once, for the whole server; retryLog takes the
	// lines of the retry's log (log.Print; a test captures them). See retry.go.
	retryWaits  [retryAttempts]time.Duration
	retryJitter func(time.Duration) time.Duration
	retryGate   *retryGate
	retryLog    func(string)
	// limitMargin is how long after a plan limit's reset the wait for it ends, limitBound the
	// longest wait that is waited out (limitwait.go). Tests lower them.
	limitMargin time.Duration
	limitBound  time.Duration

	// extrasMu protects extras, extraBySID and used. Never take Chat.mu while holding extrasMu
	// (issue/revoke run with Chat.mu then extrasMu).
	extrasMu   sync.Mutex
	extras     map[string]extraCaller // extra token → caller (in memory only)
	extraBySID map[string]string      // chatID+"/"+sid → extra token
	used       map[string]struct{}    // live chat tokens and extra tokens, for uniqueness

	createMu sync.Mutex // makes "the id is free, make the chat" one step (CreateChat)
	// ids are the creation locks, one per chat id (see idLocks): a creation with an id a client
	// gave holds its id's from before it looks for the chat to its end, and so does a delete from
	// before the chat leaves the map until chat_removed is sent. Taken with no other lock of the
	// manager or of a chat held; every one of them may be taken under it.
	ids idLocks

	// down is set when Shutdown begins, before it visits any chat: from then on no process is
	// started. Every start reads it with the chat's lock held, which Shutdown takes for each chat
	// after setting it. So a start either came first and has its process on the chat when Shutdown
	// gets there, which closes it, or is refused with ErrShutdown.
	down atomic.Bool
	// capMu makes the admission of a turn one step: counting the chat objects that work and
	// reserving a slot (see cap.go). It protects every Chat.reserved. It is taken with one chat's
	// mu held or none, and only Manager.mu is taken under it: a chat's mu → capMu → Manager.mu.
	capMu sync.Mutex
}

type Chat struct {
	mu             sync.Mutex
	meta           model.ChatMeta
	tr             *transcript.Transcript // nil until first needed (see trOf)
	ag             agent.Agent            // nil when no process
	gen            int                    // bumped on every spawn; events of an older process are dropped
	errText        string
	folderMissing  bool
	interrupted    bool                                     // TurnActive was true at boot; the "Stopped" note is added when tr loads
	deleted        bool                                     // removed by Delete: nothing more is written or emitted for it (see gone)
	unlisted       bool                                     // being made by Fork: only the token lookup sees it; never listed, saved or emitted
	sentGen        int                                      // the gen of the process the last Send went to; 0 = none yet
	subs           map[string]*sub                          // sid → subagent; loaded with tr (see trOf)
	subByTool      map[string]string                        // Agent/Task tool call id → sid
	askWaits       map[string]chan string                   // request id → the waiting ask_user call (see AskByTool)
	subAsks        map[string]*subAsk                       // ask id → the open ask of a subagent, held for its orchestrator (subasks.go)
	askSeq         int                                      // counts the subagents' asks raised, for their order
	pendingLinks   []pendingSpawnLink                       // unlinked app-spawned subs waiting for a matching spawn tool item
	splitRun       *splitRun                                // the context split being taken now (see ContextSplit)
	shown          subCounts                                // the subagent counts of the chat view clients were last sent (see emitCounts)
	carry          *carry                                   // the turn carrying subagent results to the agent; nil once it ended
	lateEnd        string                                   // the error of a refused delivery whose own turn end may still come (see lateEvent)
	hold           bool                                     // the app starts no turn until the user sends (see setHold); not saved
	bg             bgWork                                   // the background work of the chat's agent process (Claude; see background.go)
	retry          *retryWait                               // the chat's agent is being retried (retrychat.go); nil otherwise
	promptWorker   bool                                     // one pending prompt is being handed off
	steerTurnEnded bool                                     // the turn ended while a steer handoff was outstanding
	promptImages   atomic.Pointer[map[string][]model.Image] // top-level chat: queued images by branch

	// The cap on running turns (see cap.go). reserved says that a turn admitted on this chat
	// object is starting and pub does not show it yet; Manager.capMu guards it, not mu. noTurn
	// says that pub shows as working what is no turn: a message of the human's that the agent
	// refused, with nothing from the agent since (see sendRefused). It is written with mu held
	// and read without it, for the count.
	reserved bool
	noTurn   atomic.Bool

	// pub mirrors the status clients were last told of: idle, working or waiting for approval
	// (see pubOf). emitChat writes it with mu held; it is read without any lock, for the counts
	// over a chat's branches (see chatView).
	pub atomic.Uint32

	// gone is deleted for send, which holds no chat's mu: it is set with deleted when the chat
	// object is retired, and never cleared.
	gone atomic.Bool

	// goneMu makes "check that the chat is still there, broadcast" one step (see cast), so that
	// no state record, no view and no items or subagent event of a top-level chat follows its
	// chat_removed, which Delete broadcasts under it. It is a top-level chat's only and a leaf:
	// only the bridge's lock is taken under it, and it is never taken with a chat's mu or
	// Manager.mu held.
	goneMu sync.Mutex

	// drafts publishes meta.Drafts of a top-level chat, which stays what is saved: a branch's
	// view reads its own draft here, without this chat's mu (see view). It is stored wherever
	// meta.Drafts is assigned (see setDrafts); nil when none was, which is no draft for a branch.
	// The counters (meta.DraftRevs) are published with them, so a view never has a draft with
	// another draft's counter.
	drafts atomic.Pointer[draftSet]

	// sendMu makes "compose the view, broadcast it" one step for the chat events of a top-level
	// chat (see send): the counts over its branches are read when an event is sent, so two
	// events must reach clients in the order their counts were read. It is a top-level chat's
	// only, taken where no chat's mu, no treeMu and not Manager.mu is held (moveMu may be), and
	// held for nothing but chatView and the broadcast: under it come the chats' mu (one at a
	// time), Manager.mu, goneMu and the bridge's lock, and nothing that sends. A state record is
	// not sent under it: chatView waits for chats' locks, and a branch's records must not.
	sendMu sync.Mutex

	// imgs is the image store of a top-level chat, shared by its branches (see images.go). Its
	// lock is a leaf.
	imgs imageStore

	// treeMu serialises the changes of tree.json (see updateTree). It is taken before mu, never
	// while mu is held.
	treeMu sync.Mutex

	// treeOutMu makes "read the part, broadcast it" one step for the tree events of a top-level
	// chat (see emitTree), so that they reach clients in the order their parts were read and the
	// last one of a part is the newest. It is a top-level chat's only, taken where no chat's mu,
	// no treeMu, no sendMu and not Manager.mu is held (moveMu may be): under it come the chats'
	// mu (one at a time), Manager.mu, goneMu and the bridge's lock, and nothing that sends. The
	// tree record is read under it without treeMu, as Tree reads it.
	treeOutMu sync.Mutex

	// treeDirty says that a change of this chat object's part of the tree waits to be sent (see
	// emitTreePart): the tree event that sends the part clears it, and those queued behind it
	// for changes it has already told send nothing.
	treeDirty atomic.Bool

	// moveMu makes one step of the change of the chat's current branch: the tree record's Current
	// and cur change together, so the two never name different branches once a change is done.
	// It is taken by setCurrent and by the listing of a new branch (SendTo), for the write of the
	// record and the change in memory and nothing else. It does not decide whether a message may
	// go: that is decided under the mu of the branch the message goes to, where sendOn refuses a
	// busy branch, and a change of the current branch stops nothing. Send and SendTo do not hold
	// it while they send. It is taken before treeMu and any chat's mu, with none of the chat's
	// other locks held, and never held during the start of a process or an agent's Send.
	moveMu sync.Mutex

	// The branches (see branches.go). top and branch are set before the chat object is in the
	// map and never change; kids and cur are a top-level chat's, guarded by Manager.mu.
	top    *Chat   // a branch: its top-level chat; nil for a top-level chat
	branch string  // a branch: its branch id; "" for a top-level chat, which is the branch "main"
	kids   []*Chat // the registered branches other than main, in the tree record's order
	cur    *Chat   // the current branch; nil = main
}

var (
	ErrNotFound      = errors.New("no such chat")
	ErrArchived      = errors.New("the chat is archived")
	ErrLegacy        = errors.New("this chat used the old board connection; start a new chat")
	ErrLocked        = errors.New("folder, model and effort are fixed once the chat has started")
	ErrAgentFixed    = errors.New("the agent can be changed only in a chat that has not started and is neither a fork nor a branch")
	ErrSubFixed      = errors.New("subagent depth and cap can be changed only in a chat that has not started and is neither a fork nor a branch")
	ErrBadID         = errors.New("a chat id must be a lowercase version 4 UUID")
	ErrIDTaken       = errors.New("a chat with this id already exists")
	ErrFolderMissing = agent.ErrFolderMissing
	ErrAppFolder     = errors.New("the app's own folder can't be used as a working folder")
	ErrBusy          = errors.New("the agent is still working; wait for it to finish or stop it")
	ErrStaleDraft    = errors.New("the draft was changed elsewhere")
	ErrNotStarted    = errors.New("the context split shows after the first message")
	ErrBadReference  = errors.New("a quote must be part of an earlier message or reply in this chat")
	ErrNoRequest     = errors.New("this permission request is no longer open; reload the page if it still looks open")
	// ErrShutdown is what a call that would start a process answers once Shutdown has begun.
	ErrShutdown = errors.New("the server is shutting down")
)

type ConfigReq struct {
	Agent              model.AgentKind // empty = unchanged
	Model, Effort, Cwd string          // empty = unchanged
	// SubDepth and SubCap are the chat's subagent settings (model.SubLimits); nil = unchanged.
	SubDepth, SubCap *int
}

// ErrSubRange is what a subagent depth or cap outside its range is refused with (subRange).
var ErrSubRange = errors.New("that subagent depth or cap can't be chosen")

// subRange is a subagent depth or cap outside its range: err (of model.SubLimits.Check) with its
// own text, which is ErrSubRange to errors.Is.
type subRange struct{ err error }

func (e subRange) Error() string        { return e.err.Error() }
func (e subRange) Unwrap() error        { return e.err }
func (e subRange) Is(target error) bool { return target == ErrSubRange }

// subChoice is the subagent settings cur with the ones named (nil = cur's) in their place: an
// ErrSubRange when the outcome is outside the range. Nothing is brought into the range.
func subChoice(cur model.SubLimits, depth, limit *int) (model.SubLimits, error) {
	if depth != nil {
		cur.Depth = *depth
	}
	if limit != nil {
		cur.Cap = *limit
	}
	if err := cur.Check(); err != nil {
		return cur, subRange{err}
	}
	return cur, nil
}

// NewChat says what chat CreateChat makes. The place is one of Board and Group (a group id
// or model.Ungrouped), looked at in that order.
type NewChat struct {
	ID           string          // a lowercase version 4 UUID; empty = the server makes one
	Agent        model.AgentKind // empty = the place's sticky agent
	Group, Board string
	// Cwd, Model and Effort are the chat's when named; "" is what the place gives (startChoice).
	Cwd, Model, Effort string
	Name               string
	UserNamed          bool
	// SubDepth and SubCap are the chat's subagent settings when named; nil is what the place
	// gives (startSub). A value outside the range is refused (ErrSubRange).
	SubDepth, SubCap *int
}

func New(d Deps) *Manager {
	return &Manager{
		Deps:       d,
		chats:      map[string]*Chat{},
		extras:     map[string]extraCaller{},
		extraBySID: map[string]string{},
		used:       map[string]struct{}{},
		now:        time.Now,

		subQuietWait: subQuietWait,
		bgQuietWait:  bgQuietWait,
		retryWaits:   scaledSchedule(d.RetryFirst),
		retryJitter:  defaultJitter,
		retryGate:    newRetryGate(retryGateLimit, retryGateHold),
		retryLog:     func(s string) { log.Print(s) },
		limitMargin:  limitMargin,
		limitBound:   limitBound,
	}
}

func (m *Manager) nowMs() int64 { return m.now().UnixMilli() }

// ---- emitting -------------------------------------------------------------

// outbox collects the events built while a chat is locked; they are broadcast after unlocking,
// so the bridge's lock is never taken under a chat's lock (the bridge's snapshot reads chats).
type outbox []any

// send broadcasts the queued events. No chat's mu may be held, and no treeMu nor Manager.mu: a
// chat event is composed here, under its top-level chat's sendMu. The tree events are built and
// sent after all the others, wherever they were queued, each under its top-level chat's
// treeOutMu with no sendMu held: a part of the tree follows the state record and the view of the
// change it is of. None of them, no state record and no items or subagent event is sent once its
// chat was deleted (see cast). Each event goes to the clients it concerns (see
// editorbridge.Events). What is left for the default case is of
// no chat (catalog, defaults). The bridge's lock is taken under sendMu and goneMu, never the other
// way.
func (m *Manager) send(out outbox) {
	var trees []treeEvent
	for _, ev := range out {
		switch e := ev.(type) {
		case chatEvent:
			top := topOf(e.c)
			top.sendMu.Lock()
			if v, ok := m.chatView(e); ok {
				m.cast(top, v.ID, map[string]any{"type": "chat", "chat": v})
			}
			top.sendMu.Unlock()
		case stateEvent:
			m.cast(e.c, e.state.Chat, map[string]any{"type": "branch_state", "state": e.state})
		case treeEvent:
			trees = append(trees, e)
		case threadEvent:
			m.cast(e.c, e.chat, e.ev)
		default:
			m.Bridge.Broadcast(ev)
		}
	}
	for _, e := range trees {
		m.emitTree(e.chat, topOf(e.c), e.c, false, false, true)
	}
}

// cast sends ev, an event of the chat object c, to the clients the events of its top-level chat,
// whose id is chat, are for, unless c or its top-level chat was deleted. Delete retires the chat
// objects and then sends chat_removed under the same goneMu, so ev goes out before chat_removed
// or not at all. No chat's mu may be held.
func (m *Manager) cast(c *Chat, chat string, ev any) {
	top := topOf(c)
	top.goneMu.Lock()
	defer top.goneMu.Unlock()
	if !c.gone.Load() && !top.gone.Load() {
		m.Bridge.SendChat(chat, ev)
	}
}

// threadEvent is an items or subagent event of a chat waiting in an outbox: ev, of the
// chat object c, whose top-level chat is chat. It is sent unless c or its chat was deleted
// meanwhile (see send).
type threadEvent struct {
	c    *Chat
	chat string
	ev   map[string]any
}

// threadEvent queues ev, an event about c's thread or its subagents that names the top-level chat
// as chat. c.mu held.
func (o *outbox) threadEvent(c *Chat, chat string, ev map[string]any) {
	*o = append(*o, threadEvent{c: c, chat: chat, ev: ev})
}

// The values of Chat.pub.
const (
	pubIdle uint32 = iota
	pubWorking
	pubApproval
)

// pubOf is the value of Chat.pub for the status st.
func pubOf(st model.Status) uint32 {
	switch st {
	case model.StatusThinking, model.StatusWriting, model.StatusTool, model.StatusWaiting, model.StatusRetrying:
		return pubWorking
	case model.StatusApproval:
		return pubApproval
	}
	return pubIdle
}

// stateEvent is a "branch_state" event waiting in an outbox: the state record of the chat object
// c, taken under its lock. It is sent as {type:"branch_state", state: <the record>}, unless c or
// its chat was deleted meanwhile (see send).
type stateEvent struct {
	c     *Chat
	state model.BranchState
}

// stateEventOf is the event of c's state record, v being c's own view. c.mu held.
func stateEventOf(c *Chat, v model.ChatView) stateEvent {
	chat, branch := splitID(c.meta.ID)
	return stateEvent{c: c, state: model.StateOf(chat, branch, v)}
}

// emitChat queues the two events of a change of c's session side (status, error, usage,
// settings): c's state record (see stateEvent), then {type:"chat", chat: <the chat's view>}. The
// chat event is sent when c is its chat's current branch, and for another branch only when the
// chat's counts of working branches changed with it (see chatView). When c started or stopped
// being busy, c's part of the tree follows them (see emitTreePart). c.mu held.
//
// It also writes c.pub, for an unlisted chat as well: every change of a chat object's status is
// followed by a call under the same hold of c.mu, which is what keeps the mirror right. Nothing
// is queued for an unlisted chat, here and in the other emit functions.
func (o *outbox) emitChat(c *Chat) {
	v := view(c)
	if v.Status != model.StatusThinking {
		c.noTurn.Store(false) // the flag lives only while a refused message's "thinking" shows
	}
	pub := pubOf(v.Status)
	old := c.pub.Swap(pub)
	if c.unlisted {
		return
	}
	c.shown = subCounts{v.SubsRunning, v.SubsOwed}
	*o = append(*o, stateEventOf(c, v), chatEvent{c: c, v: v, session: true, agg: old != pub})
	if (old == pubIdle) != (pub == pubIdle) {
		o.emitTreePart(c) // a turn started or ended: the tree shows it on the branch's points
	}
}

// emitRecord queues c's state record alone, for a change of it that is not one of c's session
// side: its draft, which the top-level chat holds for it, and the listing of a new branch. c.pub
// is left alone: only emitChat writes it. c.mu held.
func (o *outbox) emitRecord(c *Chat) {
	if c.unlisted {
		return
	}
	*o = append(*o, stateEventOf(c, view(c)))
}

// emitState sends the state record of the chat object c as it is now. It sends no chat event: its
// callers send the chat's view next (emitView), which has the counts. No chat's mu may be held.
func (m *Manager) emitState(c *Chat) {
	var out outbox
	c.mu.Lock()
	if !c.deleted {
		out.emitRecord(c)
	}
	c.mu.Unlock()
	m.send(out)
}

// emitCounts queues the chat's view when its subagent counts are not the ones clients were last
// sent. A subagent's lifecycle and its result's delivery change them with only a sub event, and a
// client shows what an idle chat waits on from the view alone, so whatever may have changed them
// calls this before it unlocks. It queues nothing when a view was queued after the change, or when
// the counts are back where they were (a result owed and taken under one lock). c.mu held.
func (o *outbox) emitCounts(c *Chat) {
	if !c.deleted && countSubs(c) != c.shown {
		o.emitChat(c)
	}
}

// emitIdentity queues the chat event of a change of the top-level chat c's own (name, group,
// archive, whether a branch has a draft), whatever its current branch is. c.mu held.
func (o *outbox) emitIdentity(c *Chat) {
	if c.unlisted {
		return
	}
	*o = append(*o, chatEvent{c: c, v: view(c)})
}

// emitItems queues the changed items, if any, under the top-level chat's id and the branch's.
// When c is not busy its part of the tree follows them (see emitTreePart): the items of a running
// turn are in the part its end sends. c.mu held.
func (o *outbox) emitItems(c *Chat, ups []transcript.Update) {
	if len(ups) == 0 || c.tr == nil || c.unlisted {
		return
	}
	chat, branch := splitID(c.meta.ID)
	o.threadEvent(c, chat, map[string]any{"type": "chat_items", "chat": chat, "branch": branch, "version": c.tr.Version(), "updates": ups})
	if !busy(c) {
		o.emitTreePart(c)
	}
}

// treeEvent is a "tree" event waiting in an outbox: the part of the tree that is the chat object
// c's branch, in the top-level chat with the id chat. Nothing of the part is held: it is read
// when the event is sent (see emitTree).
type treeEvent struct {
	c    *Chat
	chat string
}

// emitTreePart queues the tree event of c's own part of its chat's tree, for a change of what the
// tree shows of the branch: its items, or whether its agent is working. It marks the part as
// waiting (Chat.treeDirty), so that of several events queued for it the first one sent tells them
// all. c.mu held.
func (o *outbox) emitTreePart(c *Chat) {
	if c.unlisted {
		return
	}
	c.treeDirty.Store(true)
	chat, _ := splitID(c.meta.ID)
	*o = append(*o, treeEvent{c: c, chat: chat})
}

// view is what clients see of the chat object c alone: of a chat with branches, only the half c
// holds (see compose). Its draft is that of the branch c is. c.mu held. For a branch the draft is
// read from what its top-level chat publishes (Chat.drafts), not under that chat's mu: a branch's
// events never wait for its top-level chat, which may be starting a process.
func view(c *Chat) model.ChatView {
	var st model.Status
	var tool string
	switch {
	case c.tr != nil:
		st, tool = c.tr.Status()
	case c.errText != "":
		st = model.StatusError
	case c.meta.LimitWait != nil:
		st = model.StatusRetrying // waits for a plan limit; the load goes on with the wait
	case c.interrupted:
		st = model.StatusStopped
	default:
		st = model.StatusReady
	}
	v := model.ViewOf(c.meta, st, tool, c.errText, c.folderMissing)
	v.CanQueue, v.CanSteer = c.meta.Locked && !c.meta.Fresh, canSteer(c)
	v.PendingPrompts, v.QueuePaused = c.meta.PendingPrompts, c.meta.QueuePaused
	if c.top != nil { // main's draft is in its own meta; the others' are in their top-level chat's
		v.Draft, v.DraftRev = draftAt(c.top, c.branch)
	}
	n := countSubs(c)
	v.SubsRunning, v.SubsOwed = n.running, n.owed
	if c.retry != nil {
		v.Retry = c.retry.model()
	} else if c.tr == nil && c.meta.LimitWait != nil {
		v.Retry = *c.meta.LimitWait
	}
	return v
}

// retrying reports whether the chat's agent is being retried after a temporary error. It is no
// busy, inTurn or waiting: the chat takes the person's message. c.mu held.
func retrying(c *Chat) bool { return c.retry != nil }

// subCounts are the two numbers of a chat's view that come from its subagents' records.
type subCounts struct {
	running int // app-spawned subagents still running, at every level, waiting ones included
	owed    int // results the chat's agent has not received (not those a subagent is owed)
}

// countSubs counts them. A chat whose subagents are not loaded has none of either: a restart
// leaves no subagent running, and what is owed is known once the chat is opened. c.mu held.
func countSubs(c *Chat) subCounts {
	var n subCounts
	for _, s := range c.subs {
		if s.app && s.meta.Status == model.SubRunning {
			n.running++
		}
		if s.meta.Delivery.Owed() && s.meta.Parent == "" {
			n.owed++
		}
	}
	return n
}

// save writes chat.json. c.mu held. An unlisted chat has none yet and is not written: Fork writes
// it (writeMeta) once the chat is sure to exist.
func (m *Manager) save(c *Chat) error {
	if c.unlisted {
		return nil
	}
	return m.writeMeta(c)
}

// writeMeta writes chat.json, also for an unlisted chat. c.mu held.
func (m *Manager) writeMeta(c *Chat) error {
	m.syncLimitMeta(c)
	return store.WriteJSONAtomic(filepath.Join(m.chatDir(c.meta.ID), "chat.json"), c.meta, 0o600)
}

func (m *Manager) logSave(c *Chat) {
	if err := m.save(c); err != nil {
		log.Printf("chats: save %s: %v", c.meta.ID, err)
	}
}

func (m *Manager) itemsPath(id string) string {
	return filepath.Join(m.chatDir(id), "items.jsonl")
}

// trOf returns the chat's transcript, reading items.jsonl the first time. c.mu held.
func (m *Manager) trOf(c *Chat, out *outbox) (*transcript.Transcript, error) {
	if c.tr != nil {
		return c.tr, nil
	}
	tr, err := transcript.Load(m.itemsPath(c.meta.ID))
	if err != nil {
		c.errText = err.Error()
		out.emitChat(c)
		return nil, err
	}
	c.tr = tr
	if len(pendingPrompts(c)) > 0 {
		_, items := tr.Snapshot()
		committed := make(map[string]bool)
		for _, item := range items {
			if item.PromptID != "" {
				committed[item.PromptID] = true
			}
		}
		entries := slices.DeleteFunc(slices.Clone(pendingPrompts(c)), func(entry model.PendingPrompt) bool { return committed[entry.ID] })
		setPendingPrompts(c, entries)
		m.logSave(c)
		out.emitChat(c)
	}
	m.loadSubs(c)
	m.rearmChatLimit(c)
	m.startLoadImports(c) // the Git workers whose runs the restart ended are imported (gitimport.go)
	// Load closed the permission requests the file had open (the app was closed over them).
	if err := tr.Flush(false); err != nil {
		log.Printf("chats: flush %s: %v", c.meta.ID, err)
	}
	if c.interrupted {
		c.interrupted = false
		c.meta.TurnActive = false
		ups := tr.AddNote("error", "Stopped: the app was closed while the agent was working.")
		tr.SetStatus(model.StatusStopped)
		if err := tr.Flush(false); err != nil {
			log.Printf("chats: flush %s: %v", c.meta.ID, err)
		}
		m.logSave(c)
		out.emitItems(c, ups)
		out.emitChat(c)
	}
	// Until now the chat's view had no counts: clients learn here what a restart left owed.
	out.emitCounts(c)
	return tr, nil
}

// busy reports whether the chat's agent is working, or waits on its background work. c.mu held.
// An unloaded chat is never busy.
func busy(c *Chat) bool {
	if c.tr == nil {
		return false
	}
	st, _ := c.tr.Status()
	switch st {
	case model.StatusThinking, model.StatusWriting, model.StatusTool, model.StatusApproval, model.StatusWaiting:
		return true
	}
	return false
}

// inTurn reports whether a turn of the chat's agent runs, as far as its thread shows: busy, but not
// waiting on background work. c.mu held. An unloaded chat is never in a turn.
func inTurn(c *Chat) bool {
	if c.tr == nil {
		return false
	}
	st, _ := c.tr.Status()
	return st != model.StatusWaiting && busy(c)
}

// waiting reports whether the chat's agent waits on its background work: its turn ended cleanly
// while that work held (background.go), and no turn has begun since. c.mu held.
func waiting(c *Chat) bool {
	if c.tr == nil {
		return false
	}
	st, _ := c.tr.Status()
	return st == model.StatusWaiting
}

func (m *Manager) get(id string) (*Chat, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.chats[id]
	if !ok {
		return nil, ErrNotFound
	}
	return c, nil
}

// lock returns the chat object with the server id id, c.mu held, or ErrNotFound (also for a chat
// being deleted, so a late call, such as the auto namer's Rename, never writes its folder back,
// and for an unlisted one, which no caller can name yet). It is never re-routed to the current
// branch: the client-facing calls use lockCur or lockTop.
func (m *Manager) lock(id string) (*Chat, error) {
	c, err := m.get(id)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.deleted || c.unlisted {
		c.mu.Unlock()
		return nil, ErrNotFound
	}
	return c, nil
}

func (m *Manager) all() []*Chat {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Chat, 0, len(m.chats))
	for _, c := range m.chats {
		out = append(out, c)
	}
	return out
}

// ---- loading and reading --------------------------------------------------

// Load reads every chats/<id>/chat.json at boot, and the branches each chat's tree record names
// (see loadBranches). items.jsonl is not read here.
// A folder without a readable chat.json is logged and skipped (never deleted). A chat.json from
// before level 5 may hold the mark of the API client that made the chat ("client"): it is not
// read, and the next write of the chat.json leaves it out.
//
// A chat.json from before drafts were per branch has one draft for the chat. It becomes the draft
// of the chat's current branch, and chat.json is written at once: left to the next save, a change
// of the current branch before that save would give the draft to another branch after a restart.
func (m *Manager) Load() error {
	ents, err := os.ReadDir(m.Store.P.Chats)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(m.chatDir(e.Name()), "chat.json"))
		if err != nil {
			log.Printf("chats: skipping %s: %v", e.Name(), err)
			continue
		}
		var meta model.ChatMeta
		if err := json.Unmarshal(raw, &meta); err != nil || meta.ID == "" {
			if err == nil {
				err = errors.New("no id")
			}
			log.Printf("chats: skipping %s: %v", e.Name(), err)
			continue
		}
		c := &Chat{meta: meta, interrupted: meta.TurnActive}
		pausePrompts(c)
		publishPromptImages(c)
		setDrafts(c, meta.Drafts)
		m.chats[meta.ID] = c
		m.registerChatToken(meta.Token)
		m.loadBranches(c, meta.ID)
		if d := c.meta.Draft; d != nil {
			cur := model.MainBranch
			if c.cur != nil {
				cur = c.cur.branch
			}
			if c.meta.Drafts[cur] == nil { // else the new form has one already: it stays
				setDrafts(c, withDraft(c.meta.Drafts, cur, d))
			}
			c.meta.Draft = nil
			m.logSave(c)
		}
	}
	return nil
}

// Views returns every chat's view, oldest first: one per top-level chat, never one for a branch.
func (m *Manager) Views() []model.ChatView {
	cs := m.all()
	out := make([]model.ChatView, 0, len(cs))
	for _, c := range cs {
		if c.top != nil {
			continue
		}
		c.mu.Lock()
		v, hidden := view(c), c.unlisted
		c.mu.Unlock()
		if !hidden {
			out = append(out, m.composed(c, v))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Created.Equal(out[j].Created) {
			return out[i].Created.Before(out[j].Created)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// View is the view of the top-level chat id: its own identity, the settings and state of its
// current branch.
func (m *Manager) View(id string) (model.ChatView, error) {
	c, err := m.lockTop(id)
	if err != nil {
		return model.ChatView{}, err
	}
	v := view(c)
	c.mu.Unlock()
	return m.composed(c, v), nil
}

// States returns the state record of every registered branch of every listed chat, main included,
// by chat id and then main first and the others in the tree record's order. Nothing is loaded for
// it: a branch whose thread has not been read since the server started has the status its
// chat.json gives (ready, or stopped after a turn cut by a restart) and no counts. One chat object
// is locked at a time.
func (m *Manager) States() []model.BranchState {
	out := []model.BranchState{}
	for _, top := range m.all() {
		if top.top != nil {
			continue
		}
		for i, c := range m.branchesOf(top) {
			c.mu.Lock()
			hidden := c.unlisted || c.deleted
			chat, branch := splitID(c.meta.ID)
			st := model.StateOf(chat, branch, view(c))
			c.mu.Unlock()
			if hidden {
				if i == 0 {
					break // the chat itself: none of its branches is listed
				}
				continue
			}
			out = append(out, st)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Chat < out[j].Chat })
	return out
}

// Items returns the history of the chat's current branch and its version, reading items.jsonl
// the first time, and that branch's subagents, sorted by Started, then ID.
func (m *Manager) Items(id string) (int, []model.Item, []model.Subagent, error) {
	_, v, items, subs, err := m.ItemsOf(id, "")
	return v, items, subs, err
}

// ---- creating and configuring ---------------------------------------------

// catalog is the model list for a: the stored one, else (Claude only) the built-in one. Claude's
// is never nil; Cursor's, Codex's and pi's are nil until the agent has reported its list. The result is
// a shallow copy; callers must not modify its slices.
func (m *Manager) catalog(a model.AgentKind) *model.Catalog {
	var cat *model.Catalog
	m.Store.Read(func(s *model.State) {
		if c := s.Catalog(a); c != nil {
			cp := *c
			cat = &cp
		}
	})
	if cat == nil && model.IsClaude(a) {
		cp := claude.Catalog
		cat = &cp
	}
	return cat
}

// effortFor is the effort a process of model modelID starts with: for Claude, none when the
// catalog lists the model without efforts; else the stored effort (also for a model the catalog
// does not know, and always for Cursor, Codex and pi).
func (m *Manager) effortFor(a model.AgentKind, modelID, effort string) string {
	if !model.IsClaude(a) {
		return effort
	}
	if cm, _ := findModel(m.catalog(a), modelID); cm != nil && len(cm.Efforts) == 0 {
		return ""
	}
	return effort
}

func (m *Manager) groupExists(g string) bool {
	if g == model.Ungrouped {
		return true
	}
	found := false
	m.Store.Read(func(s *model.State) {
		for _, gr := range s.Groups {
			if gr.ID == g {
				found = true
				return
			}
		}
	})
	return found
}

// Create makes a chat of agent a in a group or on a board (see CreateChat).
func (m *Manager) Create(a model.AgentKind, group, board string) (model.ChatView, error) {
	return m.CreateChat(NewChat{Agent: a, Group: group, Board: board})
}

// chatID is the form of an id a client may give a new chat: what uuid makes.
var chatID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// CreateChat makes a chat. No agent starts: it starts on the first Send.
//
// The chat is in a group, on a board (its group is the board's; the board must exist and not be
// archived).
//
// An agent that is named must be one the server can use (a *usable.MissingError otherwise). With
// none named the chat gets the sticky agent of its group (defaults.Agent), and no agent at all when
// the server can use none: the chat is made all the same, and waits for an agent (see ConfigureOf).
// Its folder, model and effort are startChoice's, changed by the ones n names: the folder must be
// one (expandDir) outside the app's own (ErrAppFolder), the model and effort ones the agent's
// catalog has (ErrBadChoice). Its subagent settings are startSub's, changed by the ones n names
// (ErrSubRange outside the range), and are stored in its chat.json. Nothing is recorded as a
// default: a chat's first message does that.
//
// An id that is named must have the form of the server's own (ErrBadID) and be no chat's and no
// chat folder's (ErrIDTaken). A creation that is refused leaves nothing.
func (m *Manager) CreateChat(n NewChat) (model.ChatView, error) {
	if chatID.MatchString(n.ID) {
		defer m.ids.lock(n.ID)() // a delete of this id is over, or waits
	}
	none := model.ChatView{}
	a := n.Agent
	if a != "" && !model.ValidKind(a) {
		return none, fmt.Errorf("unknown agent %q", a)
	}
	if n.ID != "" && !chatID.MatchString(n.ID) {
		return none, ErrBadID
	}
	meta := model.ChatMeta{ID: n.ID, Name: strings.TrimSpace(n.Name), UserNamed: n.UserNamed, Created: time.Now()}
	group, err := m.placeOf(n, &meta)
	if err != nil {
		return none, err
	}
	if meta.Board == "" {
		if !m.groupExists(n.Group) {
			return none, fmt.Errorf("no such group %q", n.Group)
		}
		group, meta.Group = n.Group, n.Group
	}
	if a != "" {
		if err := m.Agents.Check(a); err != nil {
			return none, err
		}
	} else {
		a = m.startAgent(group)
	}
	var mc model.ModelChoice
	meta.Agent = a
	meta.Cwd, mc = m.startChoice(group, a)
	if n.Cwd != "" {
		abs, err := m.workDir(n.Cwd)
		if err != nil {
			return none, err
		}
		meta.Cwd = abs
	}
	if n.Model != "" || n.Effort != "" {
		if a == "" {
			return none, badChoice{errors.New("the chat has no agent: choose one before a model or effort")}
		}
		if mc, _, err = m.choose(a, mc, n.Model, n.Effort); err != nil {
			return none, err
		}
	}
	meta.Model, meta.Effort = mc.Model, mc.Effort
	sub, err := subChoice(m.subStartLimits(group), n.SubDepth, n.SubCap)
	if err != nil {
		return none, err
	}
	meta.Subagents = &sub

	if meta.ID == "" {
		meta.ID = uuid()
	} else {
		m.createMu.Lock()
		defer m.createMu.Unlock()
		if m.idTaken(meta.ID) {
			return none, ErrIDTaken
		}
	}
	c, err := m.addChat(meta)
	if err != nil {
		return none, err
	}
	var out outbox
	c.mu.Lock()
	out.emitChat(c)
	v := view(c)
	c.mu.Unlock()
	m.send(out)
	return v, nil
}

// placeOf is the board the new chat n is on, with what create needs of it: the group of the board.
// It sets meta.Board. The board must exist (boards.ErrNotFound) and not be archived. A chat that
// names none is on none: its group is the caller's to check.
func (m *Manager) placeOf(n NewChat, meta *model.ChatMeta) (group string, err error) {
	if n.Board == "" {
		return "", nil
	}
	bd, ok := m.Boards.Get(n.Board)
	if !ok {
		return "", boards.ErrNotFound
	}
	if bd.Archived {
		return "", boards.ErrArchived
	}
	meta.Board = n.Board
	return bd.Group, nil
}

// chatDir is the folder of the chat object with the server id id: a top-level chat's
// (chats/<id>), a branch's (<id>/branches/<b>) or a subagent's (<id>/subagents/<sid>).
func (m *Manager) chatDir(id string) string { return m.Store.P.ChatDir(id) }

// addChat makes the chat object of a new chat: its token and session id, its folder, an empty
// thread, chat.json, the map entry. A failure leaves none of them.
func (m *Manager) addChat(meta model.ChatMeta) (*Chat, error) {
	m.extrasMu.Lock()
	meta.Token = m.uniqueTokenLocked()
	m.extrasMu.Unlock()
	if model.IsClaude(meta.Agent) || meta.Agent == model.Pi {
		meta.SessionID = uuid() // the app assigns it; pi starts/resumes with it
	}
	fail := func(err error) (*Chat, error) {
		os.RemoveAll(m.chatDir(meta.ID))
		m.unregisterChatToken(meta.Token)
		return nil, err
	}
	if err := os.MkdirAll(m.chatDir(meta.ID), 0o700); err != nil {
		return fail(err)
	}
	c := &Chat{meta: meta, subs: map[string]*sub{}, subByTool: map[string]string{}}
	tr, err := transcript.Load(m.itemsPath(meta.ID)) // no file yet: empty
	if err != nil {
		return fail(err)
	}
	c.tr = tr
	if err := m.save(c); err != nil {
		return fail(err)
	}
	m.mu.Lock()
	m.chats[meta.ID] = c
	m.mu.Unlock()
	return c, nil
}

// idTaken reports whether id is a chat's already, or the name of a chat folder in chats/. So
// also of a folder Load skipped, which is never written over.
func (m *Manager) idTaken(id string) bool {
	if _, err := m.get(id); err == nil {
		return true
	}
	_, err := os.Lstat(m.Store.P.ChatDir(id))
	return err == nil
}

// startAgent is the agent a chat in group starts with when none is named: the sticky agent of the
// group (defaults.Agent), and none when the server can use none.
func (m *Manager) startAgent(group string) model.AgentKind {
	can := m.Agents.Refresh()
	var d model.Defaults
	m.Store.Read(func(s *model.State) { d = defaults.Copy(s.Defaults) })
	return defaults.Agent(d, group, can)
}

// startChoice is the folder, model and effort a chat of agent a starts with in group: the sticky
// ones of the group for a (defaults.Resolve). With no agent it is the folder alone.
func (m *Manager) startChoice(group string, a model.AgentKind) (cwd string, mc model.ModelChoice) {
	var d model.Defaults
	m.Store.Read(func(s *model.State) { d = defaults.Copy(s.Defaults) })
	var cat *model.Catalog
	if a != "" {
		cat = m.catalog(a)
	}
	return defaults.Resolve(d, group, a, m.DefaultCwd, cat)
}

// subStartLimits is the subagent settings a chat in group starts with: the sticky ones of the group
// (defaults.Sub), which are the same for every agent.
func (m *Manager) subStartLimits(group string) model.SubLimits {
	var l model.SubLimits
	m.Store.Read(func(s *model.State) { l = defaults.Sub(s.Defaults, group) })
	return l
}

// workDir is the folder path names, absolute: it must be a folder (expandDir) outside the app's
// own (ErrAppFolder).
func (m *Manager) workDir(path string) (string, error) {
	abs, err := expandDir(path)
	if err != nil {
		return "", err
	}
	if m.Store.P.Contains(abs) {
		return "", ErrAppFolder
	}
	return abs, nil
}

// sessionFor is the session id a chat object gets with the agent a: one of its own for Claude
// and pi, none for Cursor and Codex, which get theirs from the provider, and none without an agent.
func sessionFor(a model.AgentKind) string {
	if model.IsClaude(a) || a == model.Pi {
		return uuid()
	}
	return ""
}

// UsableAgents lists the agents this server can use, as last looked up, in the fixed order
// (defaults.AgentOrder). It is never nil.
func (m *Manager) UsableAgents() []model.AgentKind { return m.Agents.List() }

// Open is called when the client selects the chat. It never starts an agent; it only reads the
// history and shows a missing folder before the user types. It acts on the chat's current branch.
func (m *Manager) Open(id string) error { return m.OpenOf(id, "") }

// OpenOf is Open for a branch of the chat; branch "" is the current one.
func (m *Manager) OpenOf(id, branch string) error {
	var out outbox
	defer func() { m.send(out) }()
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return err
	}
	defer c.mu.Unlock()
	tr, err := m.trOf(c, &out)
	if err != nil {
		return err
	}
	if c.meta.Locked && !m.parentOf(c).Archived && c.ag == nil {
		if _, err := os.Stat(c.meta.Cwd); err != nil {
			c.folderMissing = true
			c.errText = folderMissingText(c.meta.Cwd)
			tr.SetStatus(model.StatusError)
			out.emitChat(c)
		}
	}
	return nil
}

func folderMissingText(cwd string) string {
	return "Folder not found: " + cwd + ". Pick another folder to continue."
}

// spawn starts the chat's agent if it has none: a resume when the chat is locked, else a new
// session. c.mu held; only Send calls it, and not for a chat that still has its fork source and
// no process (see spawnFork). A Claude account's start is refused while accountGate refuses it,
// and the refusal shows as a failed start does. The account's spawner is called with c.mu held:
// its callers made the container ready before they took it (prepare), so its own wait for the
// container is short.
func (m *Manager) spawn(c *Chat, out *outbox) error {
	tr, err := m.trOf(c, out)
	if err != nil {
		return err
	}
	if p := m.parentOf(c); p.Archived {
		return ErrArchived
	} else if p.InstructionsSent {
		return ErrLegacy
	}
	if c.ag != nil {
		return nil
	}
	if err := m.accountGate(c.meta.Agent, c.meta.Cwd); err != nil {
		// Send refused it before; a retry's start (retrychat.go) shows it on the chat here.
		m.spawnFailed(c, tr, err, out)
		return err
	}
	opts := m.spawnOptions(c)
	sp := m.spawner(c.meta.Agent)
	if sp == nil {
		err = fmt.Errorf("no spawner for agent %q", c.meta.Agent)
	} else {
		var ag agent.Agent
		ag, err = sp.Spawn(opts)
		if err == nil {
			m.attach(c, ag)
			return nil
		}
	}
	m.spawnFailed(c, tr, err, out)
	return err
}

// attach makes ag the chat's process and starts its pump. c.mu held.
func (m *Manager) attach(c *Chat, ag agent.Agent) {
	c.folderMissing = false
	c.errText = ""
	c.gen++
	c.ag = ag
	c.lateEnd = ""
	newBgProcess(c)
	go m.pump(c, ag, c.gen)
}

// newBgProcess forgets what the chat knew of the background work of a process it no longer has:
// a new process has none, and a quiet wait armed for the old one must not end a wait of the new.
// The count of turn signs goes on rather than starting again, so that such a wait can never match
// it. c.mu held.
func newBgProcess(c *Chat) {
	c.bg.report(agent.Background{})
	c.bg.turnSign()
}

// dropProcess takes the chat's process away from it as Stop of a waiting chat does (design D7): the
// pump drops what the old process still says, the chat knows no background work of the process it
// no longer has, and the caller closes the returned process (closeAgents) with everything it
// started. c.mu held.
func dropProcess(c *Chat) agent.Agent {
	ag := c.ag
	c.gen++
	c.ag = nil
	newBgProcess(c)
	return ag
}

// chatBgQuiet is what the quiet wait of the chat's agent does when it is over (armBgQuiet): a chat
// still waiting on background work that has ended, with no turn after it, is done. It becomes idle
// as after a clean turn end, and the results owed to its agent go out. c.mu held.
func (m *Manager) chatBgQuiet(c *Chat) func(out *outbox, aft *after) {
	return func(out *outbox, aft *after) {
		if !waiting(c) {
			return
		}
		c.bg.report(agent.Background{})
		c.tr.SetStatus(model.StatusReady)
		c.meta.TurnActive = false
		if err := c.tr.Flush(false); err != nil {
			log.Printf("chats: flush %s: %v", c.meta.ID, err)
		}
		m.logSave(c)
		out.emitChat(c)
		aft.add(m.deliver(c, out))
		aft.wakePrompts = len(pendingPrompts(c)) > 0
	}
}

// spawnFailed shows on the chat that its agent could not be started. c.mu held.
func (m *Manager) spawnFailed(c *Chat, tr *transcript.Transcript, err error, out *outbox) {
	if errors.Is(err, ErrFolderMissing) {
		c.folderMissing = true
		c.errText = folderMissingText(c.meta.Cwd)
	} else {
		c.errText = err.Error()
	}
	tr.SetStatus(model.StatusError)
	out.emitChat(c)
}

// spawnFork starts the agent of a chat that still has its fork source and no process (D9 of the
// chat forking plan): through the fork capability, with the chat's own session id. Claude then
// makes the forked session again or, when it already exists, resumes it.
//
// Made again, the fork is cut at the id of its point. A fork made at a place no id names (the end
// of a chat whose last turn has no id) can only be made of the whole source session, which is the
// fork's prefix only while the source has said nothing since: once it has, or is gone, the start
// is refused with errForkGone. A fork that was sent a message is not looked at: it has a session
// of its own, which the start resumes.
//
// c.mu is held on entry and on return, but not during the look at the source, which locks that
// chat, or the start: the starting process looks its token up, which locks every chat. Meanwhile
// the chat is busy (thinking), so a second Send gets ErrBusy; a fork is made only at a finished
// boundary, through this chat's fork source (see forkEntry). A failed or refused start
// (accountGate's refusal included) is shown as a failed spawn is. Only Send calls it, after its
// own checks.
func (m *Manager) spawnFork(c *Chat, out *outbox) error {
	tr, err := m.trOf(c, out)
	if err != nil {
		return err
	}
	if err := m.accountGate(c.meta.Agent, c.meta.Cwd); err != nil {
		m.spawnFailed(c, tr, err, out)
		return err
	}
	fk, ok := m.spawner(c.meta.Agent).(agent.Forker)
	if !ok {
		err = errNoForker(c.meta.Agent)
		m.spawnFailed(c, tr, err, out)
		return err
	}
	fs := *c.meta.ForkSource
	_, items := tr.Snapshot()
	whole := fs.Point == "" && !sentPast(items, fs.Items) // made of the whole source, with nothing to cut at
	opts := m.spawnOptions(c)
	was, _ := tr.Status()
	tr.SetStatus(model.StatusThinking)
	out.emitChat(c)
	c.mu.Unlock()
	m.send(*out)
	*out = nil
	var ag agent.Agent
	var sid string
	if whole && !m.sourceKept(fs.Chat, fs.Items) {
		err = errForkGone
	} else {
		ag, sid, err = fk.SpawnFork(opts, agent.ForkSource{ChatID: fs.Chat, Dir: m.chatDir(fs.Chat), SessionID: fs.Session, Point: fs.Point, Next: fs.Next})
	}
	c.mu.Lock()
	if err == nil && (c.deleted || m.parentOf(c).Archived || m.down.Load()) {
		// Deleted or archived during the start, or the server began to shut down and may have
		// been at this chat already: the message goes nowhere.
		go ag.Close()
		if st, _ := tr.Status(); st == model.StatusThinking && !c.deleted {
			tr.SetStatus(was)
			out.emitChat(c)
		}
		if c.deleted {
			return ErrNotFound
		}
		if m.down.Load() {
			return ErrShutdown
		}
		return ErrArchived
	}
	if err != nil {
		if !c.deleted {
			m.spawnFailed(c, tr, err, out)
		}
		return err
	}
	c.meta.SessionID = sid
	m.attach(c, ag)
	return nil
}

// spawnOptions are the options c's agent starts with. c.mu held.
// MCP URL+token and the chat object's folder are set for every chat; board extras only when the
// chat belongs to a board.
func (m *Manager) spawnOptions(c *Chat) agent.SpawnOptions {
	m.ensureToken(c)
	opts := agent.SpawnOptions{ChatID: c.meta.ID, SessionID: c.meta.SessionID, Resume: c.meta.Locked,
		Cwd: c.meta.Cwd, Model: c.meta.Model, Effort: m.effortFor(c.meta.Agent, c.meta.Model, c.meta.Effort),
		MCP: &agent.BoardAccess{MCPURL: m.MCPURL, Token: c.meta.Token}, Preview: m.Preview && c.meta.Cwd != "", BoardID: c.meta.Board,
		Dir: m.chatDir(c.meta.ID)}
	if c.meta.Agent == model.Cursor && !c.meta.Locked {
		opts.SessionID = ""
	}
	depth, _ := subLimits(c)
	opts.NoSpawn = depth == 0 // subagents are off: the agent has no spawn family
	return opts
}

// pump turns one agent process's events into items and chat changes.
//
// A turn that ends cleanly while the process still has background work (background.go) leaves
// the chat waiting, not idle: its status is StatusWaiting, TurnActive stays set and the chat stays
// busy for the person, but no turn runs, so subagent results are delivered to it (deliverable). A
// turn the process then begins by itself shows as working, and the chat is idle only after a turn
// that ends with none of that work left, or once the quiet wait of bgQuietWait is over.
func (m *Manager) pump(c *Chat, ag agent.Agent, gen int) {
	for ev := range ag.Events() {
		var out outbox
		c.mu.Lock()
		if gen != c.gen || c.tr == nil || c.deleted {
			c.mu.Unlock()
			continue // replaced by Stop
		}
		if ev.Kind == agent.EvSteerConsumed {
			m.consumeSteer(c, ev.MsgID, &out)
			c.mu.Unlock()
			m.send(out)
			m.wakePrompts(c)
			continue
		}
		before := view(c)
		wasInTurn := inTurn(c)
		if ev.Sub != "" && !isRequest(ev.Kind) {
			d := m.routeSub(c, ev, &out)
			out.emitCounts(c)
			c.mu.Unlock()
			m.send(out)
			m.handOff(c, d)
			continue
		}
		if late, counts := lateEvent(c, ev); late {
			if counts {
				c.meta.Usage.Turns++
				m.logSave(c)
				out.emitChat(c)
			}
			c.mu.Unlock()
			m.send(out)
			continue
		}
		if c.carry != nil && modelOutput(ev) {
			c.carry.settled = true // the results it carries are delivered
		}
		turnSign := ev.Kind == agent.EvThinking || modelOutput(ev)
		if turnSign {
			c.bg.turnSign() // a turn runs: a quiet wait armed before it is over
		}
		if c.retry != nil && c.retry.started && (modelOutput(ev) || (ev.Kind == agent.EvTurnEnd && !ev.Aborted && ev.Error == "")) {
			m.chatRetryOK(c) // the attempt got a reply: the next temporary error counts from the first
		}
		switch {
		case ev.Kind == agent.EvThinking, isRequest(ev.Kind), ev.Kind == agent.EvTurnEnd,
			ev.Kind == agent.EvExit, modelOutput(ev):
			c.noTurn.Store(false) // the agent is in a turn after all, or ends one (see sendRefused)
		}
		if ev.Kind == agent.EvAskRequest && ev.Sub != "" {
			skipSubAsk(c.ag, ev.PermID) // a subagent's ask never becomes a card
			c.mu.Unlock()
			m.send(out)
			continue
		}
		if isRequest(ev.Kind) && ev.Sub != "" {
			ev.Sub = c.subByTool[ev.Sub] // the perm item names the sid ("" if unknown)
		}
		// A clean turn end with background work left is no end of the chat's turn (background.go).
		waits := ev.Kind == agent.EvTurnEnd && !ev.Aborted && ev.Error == "" && waitsOnBackground(ev.Background)
		// A temporary error with an attempt left (retrychat.go) is applied as a clean end: no error
		// note, no hold, and the turn goes on across the attempts (TurnActive stays set). failed
		// keeps the event as it was.
		temp := ev.Kind == agent.EvTurnEnd && !ev.Aborted && ev.Error != "" && ev.Temporary != ""
		// A plan limit with a known reset is waited out without spending attempts, or, when the
		// reset is too far off, ends the turn with an error that names it (limitwait.go).
		var limit planLimit
		if temp {
			limit = m.planLimitOf(c.meta.Agent, ev)
			if limit.long {
				ev.Error = limit.errorText(ev.Error)
			}
		}
		retried := temp && !limit.long && (limit.waits() || retryLeftChat(c))
		failed := ev
		if retried {
			ev.Error, ev.Temporary = "", ""
		} else if ev.Kind == agent.EvTurnEnd && !temp && c.retry != nil && c.retry.started {
			m.cancelChatRetry(c, "the process ended") // the attempt failed for good: not a temporary error
		}
		switch ev.Kind {
		case agent.EvSession:
			c.meta.SessionID = ev.SessionID
		case agent.EvCatalog:
			if ev.Catalog != nil {
				cat := *ev.Catalog
				if err := m.Store.Update(func(s *model.State) error { s.SetCatalog(c.meta.Agent, &cat); return nil }); err != nil {
					log.Printf("chats: store %s catalog: %v", c.meta.Agent, err)
				}
				out = append(out, map[string]any{"type": "catalog", "agent": string(c.meta.Agent), "catalog": cat})
			}
		case agent.EvUsage:
			u := &c.meta.Usage
			if ev.CtxError != "" {
				u.CtxError = ev.CtxError // the numbers keep their last good values
			} else {
				if ev.CtxIn != 0 {
					u.CtxIn = ev.CtxIn
				}
				if ev.CtxOut != 0 || c.meta.Agent == model.Codex && ev.CtxIn > 0 {
					u.CtxOut = ev.CtxOut
				}
				if ev.CtxWindow != 0 {
					u.CtxWindow = ev.CtxWindow
				}
				u.CtxError = ""
			}
		case agent.EvBackground:
			c.bg.report(ev.Background)
			if waiting(c) && c.bg.idle() {
				m.armBgQuiet(c, &c.bg, m.chatBgQuiet(c))
			}
		case agent.EvTurnEnd:
			u := &c.meta.Usage
			u.Turns++
			c.bg.report(ev.Background)
			c.bg.turnSign()
			if !waits && !retried {
				c.meta.TurnActive = false // a chat that waits on its background work is not done
			}
			if c.sentGen == gen {
				// The forked session has had a turn of its own and can be resumed from now on.
				// A turn end before any Send to this process drops nothing.
				c.meta.ForkSource = nil
			}
		case agent.EvExit:
			c.ag = nil
			m.cancelChatRetry(c, "the process ended")
		}
		ups := c.tr.Apply(ev)
		if ev.Kind == agent.EvTurnEnd {
			// The end mark of the turn, after its "Stopped." or error note.
			ups = append(ups, c.tr.AddEnd(ev.Point)...)
		}
		if turnSign && waiting(c) {
			// A turn the process began by itself, with output that sets no status of its own (a
			// whole text): it works, whatever the event.
			c.tr.SetStatus(model.StatusThinking)
		}
		if waits {
			// Before the view is compared below, so that the chat event says waiting.
			c.tr.SetStatus(model.StatusWaiting)
			if c.bg.idle() {
				m.armBgQuiet(c, &c.bg, m.chatBgQuiet(c))
			}
		}
		if len(c.pendingLinks) > 0 {
			m.reconcileSpawnLinks(c, &out)
		}
		// Ahead of the cards stopSubs closes below: a client drops an update whose version it has.
		out.emitItems(c, ups)
		var toClose []agent.Agent
		if (ev.Kind == agent.EvTurnEnd && ev.Aborted) || ev.Kind == agent.EvExit {
			// An interrupt or cancel stops every subagent; background ones die with the process.
			// A normal turn end leaves them alone: Claude's background subagents outlive it.
			toClose = m.stopSubs(c, endParent, &out)
		}
		if ev.Kind == agent.EvTurnEnd && (ev.Aborted || ev.Error != "") && waitsOnBackground(ev.Background) && c.ag != nil {
			// A turn that does not end cleanly leaves no wait (background.go): the commands it
			// leaves running would begin turns of a chat that shows idle. The process is closed
			// with them, as Stop of a waiting chat does; the chat keeps the note of this end, and
			// the next message resumes the session in a new process.
			toClose = append(toClose, dropProcess(c))
		}
		if retried {
			toClose = append(toClose, m.chatTempFail(c, failed, limit, &out))
		} else if temp {
			m.chatRetryGaveUp(c, failed, limit.long, &out)
		}
		if st, _ := c.tr.Status(); !wasInTurn && inTurn(c) && st != model.StatusApproval && !c.meta.TurnActive {
			// A turn the agent started by itself (Claude, when a background subagent finishes). A
			// waiting chat's TurnActive is still set: its turn goes on, and is not begun again.
			c.meta.TurnActive = true
			m.logSave(c)
		}
		switch ev.Kind {
		case agent.EvTurnEnd, agent.EvToolResult, agent.EvToolDenied, agent.EvExit, agent.EvSession:
			if err := c.tr.Flush(false); err != nil {
				log.Printf("chats: flush %s: %v", c.meta.ID, err)
			}
			m.logSave(c)
		}
		if view(c) != before {
			out.emitChat(c)
		}
		var d *carry
		if (ev.Kind == agent.EvTurnEnd && !retried) || ev.Kind == agent.EvExit {
			m.finishPromptTurn(c, ev, &out)
			d = m.turnOver(c, ev, &out)
		}
		out.emitCounts(c)
		wake := len(pendingPrompts(c)) > 0
		c.mu.Unlock()
		m.send(out)
		closeAgents(toClose)
		m.handOff(c, d)
		if wake {
			m.wakePrompts(c)
		}
	}
}

// Send posts one user turn, starting (or resuming) the agent if it has no process. refs are the
// parts of earlier messages the user quoted: the agent gets them as <reference> blocks in front of
// the text, and the user item keeps them. The message goes to the chat's current branch, the one
// a message last got onto: the other branches of the chat are not looked at, busy or not. An
// accepted Send releases that branch's hold and carries the subagent results the agent is owed,
// unless their delivery failed before: their rows go ahead of the user item and their block ahead
// of the text, after a board chat's context. With nothing owed the message is what it always was.
func (m *Manager) Send(id, text, context string, refs []model.Reference) error {
	_, err := m.SendBranch(id, text, context, refs)
	return err
}

// SendBranch is Send, and returns the id of the branch the message was put on ("main" for main):
// the one that was current when it was sent. It is "" with an error.
func (m *Manager) SendBranch(id, text, context string, refs []model.Reference) (branch string, err error) {
	return m.SendMessage(id, nil, Message{Text: text, Context: context, References: refs})
}

// Message is a person's message as a Send takes it: its text, the context sent with it, the
// quotes it carries and the images attached to it. Of an image only the id and the name are
// looked at; its type and size are the store's (see takeImages).
type Message struct {
	Text, Context string
	References    []model.Reference
	Images        []model.Image
}

// SendMessage sends msg to the chat id: with no target on its current branch, as SendBranch
// does, else to the point t names, as SendToBranch does. It returns the id of the branch the
// message was put on.
//
// The images of the message must be ones the chat holds, within the limits of one message, and
// the model the message goes to must take images (ErrImageID, a *MissingImages, ErrImageLimit,
// ErrImageModel; for a target that names a model, that model is the one asked). A message that
// is refused, for these or for any other reason, leaves nothing: no item, and the images as they
// were in the store. The agent gets each image as an image block directly before the block of
// the message's text, with bytes read for this Send alone; the user item holds the images by id,
// name, type and size, and from the moment it is in the thread they count as sent.
func (m *Manager) SendMessage(id string, t *Target, msg Message) (branch string, err error) {
	var imgs *takenImages
	if len(msg.Images) > 0 {
		top, err := m.topChat(id)
		if err != nil {
			return "", err
		}
		if imgs, err = m.takeImages(top, id, msg.Images); err != nil {
			return "", err
		}
		defer m.releaseImages(imgs)
	}
	if t != nil {
		return m.sendToBranch(id, *t, msg.Text, msg.Context, msg.References, imgs)
	}
	// A message that starts the process on a Claude account waits for the account's container
	// first, with no lock held (see prepare); a refusal there leaves nothing.
	if err := m.prepareOf(func() (*Chat, error) { return m.lockCur(id) }, noProcess); err != nil {
		return "", err
	}
	c, err := m.lockCur(id)
	if err != nil {
		return "", err
	}
	_, branch = splitID(c.meta.ID)
	if _, err := m.sendOn(c, msg.Text, msg.Context, msg.References, imgs); err != nil {
		return "", err
	}
	return branch, nil
}

// sendOn is Send on the chat object c, which may still be unlisted. c.mu is held on entry and
// released. Whether the message may go is decided here: ErrBusy says that c is busy, whatever the
// chat's other branches do, and ErrChatCap or ErrAppCap that too many chat objects work already
// (see cap.go). The first message of a chat is refused too while the server cannot use the chat's
// agent (a *usable.MissingError), or the chat has none (usable.ErrNone, or usable.ErrUnchosen
// when one can be chosen); and any message that would start a process on a Claude account, while
// the account cannot be used or does not have the chat's folder (accountGate's refusal, as it
// came). Its callers have made the account's container ready before they took c.mu (prepare),
// and refused the message with the reason it could not be. A message
// refused so leaves nothing: no item, the draft and what c owes its agent as they were. On a
// branch and on a fork the first-send effects on the group's defaults never run, and on a branch
// the auto-naming does not either. The draft cleared is c's own alone, and only the one the
// message was taken from (see dropDraft): another branch's stays, and so does one saved while the
// agent was started.
//
// imgs are the images of the message, checked and held by the caller (takeImages), nil for none.
// A model that takes no images refuses them (ErrImageModel), and their bytes are read before any
// process is started. They are recorded as sent in the hold of c.mu that puts the message in the
// thread, ahead of it: an image a message holds is never one the cleanup may take.
//
// on says that the message is in c's thread. It is false with every error but the refusal of the
// agent's own Send, which leaves the message there as a turn that failed (see sendRefused).
func (m *Manager) sendOn(c *Chat, text, context string, refs []model.Reference, imgs *takenImages) (bool, error) {
	return m.sendOnPrompt(c, text, context, refs, imgs, "")
}

// sendOnPrompt also consumes a queued prompt and preserves any newer composer draft.
func (m *Manager) sendOnPrompt(c *Chat, text, context string, refs []model.Reference, imgs *takenImages, pendingID string) (on bool, err error) {
	var out outbox
	if m.down.Load() {
		// In the hold of c.mu that would start the process (see Manager.down).
		c.mu.Unlock()
		return false, ErrShutdown
	}
	p := m.parentOf(c)
	if p.Archived {
		c.mu.Unlock()
		return false, ErrArchived
	}
	if p.InstructionsSent {
		c.mu.Unlock()
		return false, ErrLegacy
	}
	// A chat not read since the app started has no transcript loaded yet; the checks read it.
	if _, err := m.trOf(c, &out); err != nil {
		c.mu.Unlock()
		m.send(out)
		return false, err
	}
	// The four refusals below leave nothing, but the load above may have: out holds what it sends.
	if busy(c) || (pendingID == "" && promptOwnsTurn(c)) {
		c.mu.Unlock()
		m.send(out)
		return false, ErrBusy
	}
	if !validReferences(c.tr, refs) {
		c.mu.Unlock()
		m.send(out)
		return false, ErrBadReference
	}
	// A chat that has not started starts only with an agent the server can use now: its program
	// may have gone since the chat was made, and a chat made when none was there has no agent.
	if !c.meta.Locked {
		if err := m.canStart(c.meta.Agent); err != nil {
			c.mu.Unlock()
			m.send(out)
			return false, err
		}
	}
	// A message that starts a process (c has none: a new chat, a resume, a fork's first start)
	// on a Claude account starts it only while the account can be used and has c's folder, locked
	// or not (accountGate). A fixed kind is never refused here.
	if c.ag == nil {
		if err := m.accountGate(c.meta.Agent, c.meta.Cwd); err != nil {
			c.mu.Unlock()
			m.send(out)
			return false, err
		}
	}
	// The images go only to a model that takes them, and their bytes are read here, for this
	// Send alone and before a process is started for it.
	var pictures []agent.ContentBlock
	if imgs != nil {
		err := m.noImagesFor(c.meta.Agent, c.meta.Model)
		if err == nil {
			pictures, err = m.imageBlocks(imgs)
		}
		if err != nil {
			c.mu.Unlock()
			m.send(out)
			return false, err
		}
	}
	// The cap, last of the refusals that leave nothing: no process is started for a turn that
	// may not run. The slot is reserved until c shows as working, below.
	if err := m.reserveTurn(c); err != nil {
		c.mu.Unlock()
		m.send(out)
		return false, err
	}
	// A message between the attempts of a retry (retrychat.go) is the next turn: the retry is cancelled
	// and the message starts the session in a new process, as after any closed process.
	wasRetrying := c.retry != nil
	m.cancelChatRetry(c, "a message of the user")
	// The message is taken here: the draft it was typed as is the one of this counter. The start
	// below may release c.mu (spawnFork), and a branch's draft is under its top-level chat's mu
	// anyway, so a draft may be saved before the drop at the end.
	draftRev := m.draftRevOf(c)
	if c.meta.ForkSource != nil && c.ag == nil {
		err = m.spawnFork(c, &out)
	} else {
		err = m.spawn(c, &out)
	}
	if err != nil {
		m.releaseTurn(c) // no turn: c shows what the failed start left, which is not working
		if wasRetrying {
			c.meta.TurnActive = false // the turn of the retry is over, and no other began
			m.logSave(c)
		}
		c.mu.Unlock()
		m.send(out)
		return false, err
	}
	releaseHold(c)
	first := !c.meta.Locked && c.top == nil
	if first && c.meta.ForkedFrom == "" {
		// Sending the first message confirms the chat's settings as chosen, changed or not. Not
		// a fork's, also one made at the start: its settings are its source's, and what was
		// chosen for it since was recorded when it was chosen (Configure).
		sub := c.meta.SubLimits()
		m.recordDefaults(c, c.meta.Agent, c.meta.Cwd, model.ModelChoice{Model: c.meta.Model, Effort: c.meta.Effort}, &sub, &out)
	}
	c.meta.Locked = true
	c.meta.Fresh, c.meta.SourceCtx = false, 0 // a fork has its own message from here, also one its agent refuses
	c.meta.TurnActive = true                  // in the hold of c.mu that started the process: its first tools/list finds a running turn
	var blocks []agent.ContentBlock
	context = m.promptContext(c, context)
	if c.meta.Board != "" {
		if c.meta.Agent == model.Cursor && !c.meta.McpInstructionsSent && !c.meta.InstructionsSent {
			// Cursor has no system-prompt slot; inject the same whiteboard body Claude and pi get,
			// and the ask steering (Cursor asks through the board's ask_user).
			blocks = append(blocks, agent.ContentBlock{Text: prompts.Claude() + "\n\n" + agent.AskInstructions})
			c.meta.McpInstructionsSent = true
		}
		blocks = append(blocks, agent.ContentBlock{Text: context})
	}
	notice, told := c.meta.NoticeOwed, false
	if notice {
		// A copy's first message: its agent is told what was running in the source and is not here.
		c.meta.NoticeOwed = false
		if gone := notCarried(c); len(gone) > 0 {
			blocks = append(blocks, agent.ContentBlock{Text: notCarriedBlock(gone)})
			told = true
		}
	}
	d, taken, ups := m.carryOwed(c, true, &out)
	if d != nil {
		blocks = append(blocks, agent.ContentBlock{Text: subResultsBlock(taken, runningKids(c, ""), true)})
		c.carry = d
	}
	if subs := pausedOrStopped(c, ""); len(subs) > 0 {
		blocks = append(blocks, agent.ContentBlock{Text: pausedListBlock(subs, true)})
	}
	// the questions of subagents that still wait for its answer
	blocks = append(blocks, m.takeAskBlocks(c, "", true, &out)...)
	blocks = append(blocks, pictures...) // directly before the block of the user's text
	blocks = append(blocks, agent.ContentBlock{Text: withReferences(refs, text)})
	m.markSent(imgs) // ahead of the message: from here on it stays, whatever the agent answers
	ups = append(ups, c.tr.AddPendingUser(pendingID, text, context, refs, imgs.images(), true)...)
	if pendingID != "" {
		m.changePrompt(c, pendingID, "", true)
	}
	if told {
		// A copy cut before this point is forked from the session as it was before the notice.
		_, items := c.tr.Snapshot()
		c.meta.NoticeAt = len(items)
	}
	if err := c.tr.Flush(false); err != nil {
		log.Printf("chats: flush %s: %v", c.meta.ID, err)
	}
	if pendingID == "" {
		m.dropDraft(c, draftRev) // the message is the draft, sent
	}
	if first && c.meta.Name == "" && !c.meta.UserNamed && strings.TrimSpace(text) == "" && len(imgs.images()) > 0 {
		// A first message of images alone has no words to name the chat by, and no name is asked
		// for: the one fixed word is the chat's name until the user gives it one, also where the
		// thread is not at hand to make a title of (a sidebar row of a chat that is not open).
		c.meta.Name = model.ImageWord
	}
	m.logSave(c)
	name, userNamed := c.meta.Name, c.meta.UserNamed
	id, kind := c.meta.ID, c.meta.Agent
	ag := c.ag
	c.sentGen = c.gen
	sent, turns := c.tr.Sent(), c.meta.Usage.Turns
	out.emitItems(c, ups)
	out.emitChat(c)
	m.releaseTurn(c) // c shows as working: the mirror holds the slot from here
	c.mu.Unlock()
	m.send(out)
	// No name is asked for from empty text: a message of images alone has no words to name.
	if first && name == "" && !userNamed && strings.TrimSpace(text) != "" {
		if namer := m.namer(kind); namer != nil {
			m.naming.Add(1)
			go func() {
				defer m.naming.Done()
				if t, err := namer.Name(PlainText(text)); err == nil {
					m.Rename(id, t, false)
				}
			}()
		}
	}
	err = ag.Send(blocks)
	if err != nil {
		m.sendRefused(c, d, sent, turns, notice)
	}
	return true, err
}

// Configure changes the agent, folder, model or effort before the first message; after it, only a
// new folder for a chat whose folder is missing, and the model or effort of a fork that has had no
// message of its own, whose process is then started again (see configureFresh): it returns once
// that start is over. It acts on the chat's current branch. A new folder for a missing one is the
// chat's: it is also written to every other branch that has the missing folder (see fixFolder). A
// branch with another folder keeps it.
//
// The agent is a chat's that has not started and is neither a fork nor a branch: for any other
// chat a request that names one is refused with ErrAgentFixed, whatever else it holds. An agent
// must be one the server can use (a *usable.MissingError otherwise). Another agent than the
// chat has gives the chat that agent's model and effort (startChoice), which a model or effort in
// the same request then changes, and a
// session id of its own or, for Cursor, none; the error of a start that failed with the agent
// before is taken back, but not that of a missing folder. The folder, token, id and name stay.
// The chat's own agent changes nothing. Everything is checked before anything is written.
//
// The subagent settings (req.SubDepth, req.SubCap) are, like the agent, a chat's that has not
// started and is neither a fork nor a branch: for any other chat a request that names either is
// refused with ErrSubFixed, whatever else it holds, a fork that has had no message of its own
// included. A value outside the range is refused (ErrSubRange), never brought into it.
func (m *Manager) Configure(id string, req ConfigReq) error { return m.ConfigureOf(id, "", req) }

// ConfigureOf is Configure for a branch of the chat; branch "" is the current one. All of req is
// the branch's: the chat's name and group are not in it (see Rename and Move).
func (m *Manager) ConfigureOf(id, branch string, req ConfigReq) error {
	var out outbox
	// A fresh fork's change of model starts its process again (configureFresh): on a Claude
	// account the container is made ready first, with no lock held (see prepare).
	if req.Model != "" || req.Effort != "" {
		lock := func() (*Chat, error) { c, _, err := m.lockBranch(id, branch); return c, err }
		if err := m.prepareOf(lock, func(c *Chat) bool { return c.meta.Fresh }); err != nil {
			return err
		}
	}
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return err
	}
	unlock := func() { c.mu.Unlock(); m.send(out) }
	fail := func(err error) error { unlock(); return err }
	p := m.parentOf(c)
	if p.Archived {
		return fail(ErrArchived)
	}
	if p.InstructionsSent {
		return fail(ErrLegacy)
	}
	if a := req.Agent; a != "" && !model.ValidKind(a) {
		return fail(fmt.Errorf("unknown agent %q", a))
	}
	if req.Agent != "" && (c.meta.Locked || c.top != nil || c.meta.ForkedFrom != "") {
		return fail(ErrAgentFixed)
	}
	named := req.SubDepth != nil || req.SubCap != nil
	if named && (c.meta.Locked || c.top != nil || c.meta.ForkedFrom != "") {
		return fail(ErrSubFixed)
	}
	onlyFolderFix := c.meta.Locked && c.folderMissing && req.Model == "" && req.Effort == "" && req.Cwd != ""
	if c.meta.Fresh && !onlyFolderFix {
		// A fork that has had no message of its own: its model and effort can still be changed.
		return fail(m.configureFresh(c, req, &out))
	}
	if c.meta.Locked && !onlyFolderFix {
		return fail(ErrLocked)
	}
	next := c.meta
	abs := ""
	if req.Cwd != "" {
		if abs, err = m.workDir(req.Cwd); err != nil {
			return fail(err)
		}
	}
	// The agent the chat is given: another than it has.
	var changed model.AgentKind
	if req.Agent != "" {
		if err := m.Agents.Check(req.Agent); err != nil {
			return fail(err)
		}
		if req.Agent != c.meta.Agent {
			changed = req.Agent
			_, mc := m.startChoice(m.GroupOf(c.meta), changed)
			// As a new chat's: no session of the agent before is resumed.
			next.Agent, next.Model, next.Effort, next.SessionID = changed, mc.Model, mc.Effort, sessionFor(changed)
		}
	}
	if abs != "" {
		next.Cwd = abs
	}
	if next.Agent == "" && (req.Model != "" || req.Effort != "") {
		return fail(badChoice{errors.New("the chat has no agent: choose one before a model or effort")})
	}
	mc, _, err := m.choose(next.Agent, model.ModelChoice{Model: next.Model, Effort: next.Effort}, req.Model, req.Effort)
	if err != nil {
		return fail(err)
	}
	next.Model, next.Effort = mc.Model, mc.Effort
	var chosen *model.SubLimits // the settings the request named, as the chat has them after it
	if named {
		sub, err := subChoice(next.SubLimits(), req.SubDepth, req.SubCap)
		if err != nil {
			return fail(err)
		}
		next.Subagents, chosen = &sub, &sub
	}
	// The folder fix: a new folder for the missing one, gone.
	fix, gone := req.Cwd != "" && c.folderMissing, c.meta.Cwd
	c.meta = next
	if fix || changed != "" && !c.folderMissing && c.errText != "" {
		// An agent change takes back the error of a start that failed with the agent before.
		c.folderMissing = false
		c.errText = ""
		if tr, err := m.trOf(c, &out); err == nil {
			tr.SetStatus(model.StatusReady)
		}
	}
	if err := m.save(c); err != nil {
		return fail(err)
	}
	m.recordDefaults(c, changed, abs, defaultsChoice(c, model.ModelChoice{Model: req.Model, Effort: req.Effort}), chosen, &out)
	out.emitChat(c)
	unlock()
	if fix {
		m.fixFolder(c, gone, abs)
	}
	return nil
}

// fixFolder gives the folder cwd to every branch of c's chat, other than c, whose folder is the
// missing one, gone, and takes back the error a failed start for that folder left on it. Nothing
// else of the branch is touched: a process it has runs on where it is, and the folder is used
// when the branch next starts. Each branch changed sends its state record, and the chat's view
// when it is the current branch (c is not, when Configure named another). One branch is locked
// at a time; no chat's mu may be held.
func (m *Manager) fixFolder(c *Chat, gone, cwd string) {
	for _, b := range m.branchesOf(topOf(c)) {
		if b == c {
			continue
		}
		var out outbox
		b.mu.Lock()
		if !b.deleted && b.meta.Cwd == gone {
			b.meta.Cwd = cwd
			if b.folderMissing {
				b.folderMissing = false
				b.errText = ""
				if b.tr != nil {
					b.tr.SetStatus(model.StatusReady)
				}
			}
			m.logSave(b)
			out.emitChat(b)
		}
		b.mu.Unlock()
		m.send(out)
	}
}

// recordDefaults stores what was chosen in c as the defaults of c's group, and queues a defaults
// event: a as the agent a new chat of the group starts with, cwd and mc as the folder and, for
// c's agent, the model and effort, and sub as the subagent settings, both of them. Empty fields
// and a nil sub are left alone. c.mu held.
func (m *Manager) recordDefaults(c *Chat, a model.AgentKind, cwd string, mc model.ModelChoice, sub *model.SubLimits, out *outbox) {
	group := m.GroupOf(c.meta)
	var defs json.RawMessage
	if err := m.Store.Update(func(s *model.State) error {
		defaults.RecordAgent(&s.Defaults, group, a)
		defaults.RecordChange(&s.Defaults, group, c.meta.Agent, cwd, mc)
		if sub != nil {
			defaults.RecordSub(&s.Defaults, group, *sub)
		}
		defs, _ = json.Marshal(s.Defaults) // a copy, taken under the store's lock
		return nil
	}); err != nil {
		log.Printf("chats: record defaults: %v", err)
	}
	if defs != nil {
		*out = append(*out, map[string]any{"type": "defaults", "defaults": defs})
	}
}

// defaultsChoice is what recordDefaults gets of the choice mc made on c: nothing for a branch and
// for a fork, whose model and effort are never a new chat's defaults. c.mu held.
func defaultsChoice(c *Chat, mc model.ModelChoice) model.ModelChoice {
	if c.top != nil || c.meta.ForkedFrom != "" {
		return model.ModelChoice{}
	}
	return mc
}

// canStart says whether a chat of agent a may be started now: a *usable.MissingError for an agent
// whose program is not found, and for a chat that has no agent usable.ErrNone while the server
// can use none and usable.ErrUnchosen (which is ErrNone to errors.Is) once it can use one. It
// looks the programs up, and sends nothing: it is safe with a chat's mu held.
func (m *Manager) canStart(a model.AgentKind) error {
	if err := m.Agents.Check(a); err != nil || a != "" {
		return err
	}
	return usable.ErrNone // also with no look-up: nothing starts without an agent
}

// findModel looks id up in cat. A nil catalog (Cursor's, Codex's or pi's list not known yet) accepts any
// model.
func findModel(cat *model.Catalog, id string) (*model.CatalogModel, error) {
	if cat == nil {
		return nil, nil
	}
	for i := range cat.Models {
		if cat.Models[i].ID == id {
			return &cat.Models[i], nil
		}
	}
	return nil, fmt.Errorf("unknown model %q", id)
}

// expandDir resolves ~ and relative paths and checks the result is a directory (prototype).
func expandDir(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, _ := os.UserHomeDir()
		p = filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		return "", fmt.Errorf("%s is not a directory", abs)
	}
	return abs, nil
}

// ---- other changes --------------------------------------------------------

// Rename sets the chat's name. An automatic name never overwrites the user's.
func (m *Manager) Rename(id, name string, byUser bool) error {
	var out outbox
	c, err := m.lockTop(id)
	if err != nil {
		return err
	}
	if !byUser && c.meta.UserNamed {
		c.mu.Unlock()
		return nil
	}
	c.meta.Name = strings.TrimSpace(name)
	c.meta.UserNamed = c.meta.UserNamed || byUser
	err = m.save(c)
	out.emitIdentity(c)
	c.mu.Unlock()
	m.send(out)
	return err
}

// validReferences reports whether every quote is non-empty and points to a user message or an
// agent reply in the chat's thread.
func validReferences(tr *transcript.Transcript, refs []model.Reference) bool {
	if len(refs) == 0 {
		return true
	}
	_, items := tr.Snapshot()
	return refsIn(items, refs)
}

// refsIn is validReferences for an item list: the thread, or the part of it a new branch keeps.
func refsIn(items []model.Item, refs []model.Reference) bool {
	for _, r := range refs {
		if strings.TrimSpace(r.Quote) == "" || r.Item < 0 || r.Item >= len(items) {
			return false
		}
		if k := items[r.Item].Kind; k != "user" && k != "text" {
			return false
		}
	}
	return true
}

var xmlEscape = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// withReferences is the message the agent gets: a <reference> block for each quote, in order,
// then the text. It has no positions, and no <comment> for a quote without one.
func withReferences(refs []model.Reference, text string) string {
	var parts []string
	for _, r := range refs {
		b := "<reference>\n<quote>" + xmlEscape.Replace(r.Quote) + "</quote>\n"
		if strings.TrimSpace(r.Comment) != "" {
			b += "<comment>" + xmlEscape.Replace(r.Comment) + "</comment>\n"
		}
		parts = append(parts, b+"</reference>")
	}
	if text != "" || len(parts) == 0 {
		parts = append(parts, text)
	}
	return strings.Join(parts, "\n\n")
}

// SetDraft stores the message typed in the composer of the chat's current branch; empty text, no
// quotes and no images clear it. base, rev and stored are SetDraftOf's.
func (m *Manager) SetDraft(id string, base int64, d model.Draft) (rev int64, stored *model.Draft, err error) {
	return m.SetDraftOf(id, "", base, d)
}

// SetDraftOf is SetDraft for the branch named ("" = the current one): each branch has its own
// draft, and all of them are kept with the top-level chat. The branch's state record is sent, then
// the chat's view.
//
// base is the counter of the draft the caller typed on (ChatMeta.DraftRevs; 0 for a branch whose
// draft never changed) and rev the counter after the write. When base is not the stored counter
// the draft was changed elsewhere since: nothing is written, and the answer is ErrStaleDraft with
// the stored counter and the stored draft (nil for none).
func (m *Manager) SetDraftOf(id, branch string, base int64, d model.Draft) (rev int64, stored *model.Draft, err error) {
	rev, stored, _, err = m.SaveDraft(id, branch, base, d)
	return rev, stored, err
}

// SaveDraft is SetDraftOf, and says which of the images the draft named were left out of it.
//
// A draft carries its images by id, name, type and size, and one that has images and no text is
// a draft. Of what the save says of an image only the id and the name are taken: the name is
// cleaned, the type and size are the store's. An image the chat does not hold, an id of the
// wrong form among them, is left out and its id is in missing; the rest of the draft is saved
// (see draftImages).
func (m *Manager) SaveDraft(id, branch string, base int64, d model.Draft) (rev int64, stored *model.Draft, missing []string, err error) {
	top, err := m.topChat(id)
	if err != nil {
		return 0, nil, nil, err
	}
	b := m.current(top)
	if branch != "" {
		if b, err = m.branchObj(id, branch); err != nil {
			return 0, nil, nil, err
		}
	}
	bid := model.MainBranch
	if b != top {
		bid = b.branch
	}
	if _, err := m.lockTop(id); err != nil { // top, locked
		return 0, nil, nil, err
	}
	if rev = top.meta.DraftRevs[bid]; rev != base {
		stored = top.meta.Drafts[bid]
		top.mu.Unlock()
		return rev, stored, nil, ErrStaleDraft
	}
	d.Images, missing = m.draftImages(top, id, top.meta.Drafts[bid], d.Images)
	var draft *model.Draft
	if d.Text != "" || len(d.References) > 0 || len(d.Images) > 0 {
		draft = &d
	}
	setDrafts(top, withDraft(top.meta.Drafts, bid, draft))
	rev = top.meta.DraftRevs[bid]
	err = m.save(top)
	top.mu.Unlock()
	m.emitState(b)
	m.emitView(top)
	return rev, nil, missing, err
}

// withDraft is the drafts ds with d as the draft of branch, or with none for it when d is nil: a
// new map, since one that is in a chat's meta is never changed (see ChatMeta.Drafts), and nil
// when no draft is left.
func withDraft(ds map[string]*model.Draft, branch string, d *model.Draft) map[string]*model.Draft {
	if _, has := ds[branch]; d == nil && !has {
		return ds
	}
	out := make(map[string]*model.Draft, len(ds)+1)
	for b, x := range ds {
		if b != branch {
			out[b] = x
		}
	}
	if d != nil {
		out[branch] = d
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// draftSet is what a top-level chat publishes of its drafts (Chat.drafts): its meta.Drafts and
// its meta.DraftRevs as of one assignment. Neither map is changed afterwards.
type draftSet struct {
	drafts map[string]*model.Draft
	revs   map[string]int64
}

// setDrafts makes ds the drafts of the top-level chat top: in its meta, which is what is saved,
// and published for its branches' views (see Chat.drafts). Every assignment of a chat object's
// meta.Drafts goes through it. top.mu held, or top is not shared yet.
//
// It is also the one place that counts: the counter (meta.DraftRevs) of every branch whose draft
// in ds is not the one top has goes up by one, in a new map. So a call with the drafts top's meta
// already has (a chat that was just loaded or made) only publishes them and counts nothing, and
// a branch whose draft is removed keeps its entry.
func setDrafts(top *Chat, ds map[string]*model.Draft) {
	old, revs, copied := top.meta.Drafts, top.meta.DraftRevs, false
	raise := func(branch string) {
		if !copied {
			revs, copied = make(map[string]int64, len(top.meta.DraftRevs)+1), true
			for b, n := range top.meta.DraftRevs {
				revs[b] = n
			}
		}
		revs[branch]++
	}
	for b, d := range ds {
		if old[b] != d {
			raise(b)
		}
	}
	for b := range old {
		if _, has := ds[b]; !has {
			raise(b)
		}
	}
	top.meta.Drafts, top.meta.DraftRevs = ds, revs
	top.drafts.Store(&draftSet{drafts: ds, revs: revs})
}

// draftsOf is the drafts the top-level chat top publishes: its meta.Drafts as of the last
// assignment, never changed afterwards (see withDraft). No lock is needed.
func draftsOf(top *Chat) map[string]*model.Draft {
	if p := top.drafts.Load(); p != nil {
		return p.drafts
	}
	return nil
}

// draftAt is the draft of one branch and its counter as the top-level chat top publishes them:
// both from one assignment. No lock is needed.
func draftAt(top *Chat, branch string) (*model.Draft, int64) {
	if p := top.drafts.Load(); p != nil {
		return p.drafts[branch], p.revs[branch]
	}
	return nil, 0
}

// draftRevOf is the counter of the draft of the branch c is, as its top-level chat publishes it;
// 0 for a branch that is still unlisted, which has no draft. c.mu held.
func (m *Manager) draftRevOf(c *Chat) int64 {
	if c.top == nil {
		return c.meta.DraftRevs[model.MainBranch]
	}
	if c.unlisted {
		return 0
	}
	_, rev := draftAt(c.top, c.branch)
	return rev
}

// dropDraft removes the stored draft of the branch c is: a message was sent on it. rev is the
// draft's counter when the message was taken (draftRevOf): a draft whose counter is another was
// saved since, so it is a new draft and not the message, and it stays with its counter. Main's is
// in its own meta, which the caller saves. Another branch's is in its top-level chat's, which is
// locked for it (a branch's mu, then its top-level chat's) and saved here; a branch that is still
// unlisted has none. c.mu held.
func (m *Manager) dropDraft(c *Chat, rev int64) {
	if c.top == nil {
		if c.meta.DraftRevs[model.MainBranch] == rev {
			setDrafts(c, withDraft(c.meta.Drafts, model.MainBranch, nil))
		}
		return
	}
	if c.unlisted {
		return
	}
	top := c.top
	top.mu.Lock()
	defer top.mu.Unlock()
	if _, has := top.meta.Drafts[c.branch]; top.deleted || !has || top.meta.DraftRevs[c.branch] != rev {
		return
	}
	setDrafts(top, withDraft(top.meta.Drafts, c.branch, nil))
	m.logSave(top)
}

// Interrupt asks the running agent to stop its turn, and holds the chat: the app starts no turn on
// it until the user sends. App-spawned subagents are terminated immediately; native ones wait for
// the aborted turn end, as they always have. With no turn running no aborted end follows, so the
// "Stopped." note for the subagents it stopped is written here. A turn carrying subagent results
// is marked as stopped by the human: if it ends with no model output, they are owed again.
//
// While subagent results are being handed to the agent (handOff), the agent is signalled only once
// it has the message, and Interrupt does not wait for that.
//
// An agent that has background work (background.go), or a chat that waits on it, is not only
// interrupted: an interrupt ends the turn and leaves the commands running, and the process would
// begin turns of its own for them. Its process is closed instead, with everything it started, as
// stopping a branch does (stopLocked): the chat is idle and held, with a "Stopped." note, and the
// next message resumes the session in a new process.
//
// It acts on the chat's current branch.
func (m *Manager) Interrupt(id string) error { return m.InterruptOf(id, "") }

// InterruptOf is Interrupt for a branch of the chat; branch "" is the current one.
func (m *Manager) InterruptOf(id, branch string) error {
	var out outbox
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return err
	}
	if pausePrompts(c) {
		m.logSave(c)
		out.emitChat(c)
	}
	noted := false // the "Stopped." note of a retry that waited
	if c.retry != nil && !c.deleted && !c.unlisted && c.tr != nil {
		// Between the attempts there is no process and no turn to end: the chat is stopped here. An
		// attempt that runs is interrupted below as any turn is, and its aborted end writes the note.
		wait := c.retry.started
		m.cancelChatRetry(c, "stopped")
		if !wait {
			c.meta.TurnActive = false
			c.tr.SetStatus(model.StatusReady)
			out.emitItems(c, c.tr.AddNote("muted", "Stopped."))
			if err := c.tr.Flush(false); err != nil {
				log.Printf("chats: flush %s: %v", c.meta.ID, err)
			}
			m.logSave(c)
			out.emitChat(c)
			noted = true
		}
	}
	if c.ag != nil && !c.deleted && !c.unlisted && (c.bg.holds() || waiting(c)) {
		toClose := m.stopLocked(c, &out)
		newBgProcess(c) // the closed process's work ends with it
		c.mu.Unlock()
		m.send(out)
		closeAgents(toClose)
		return nil
	}
	setHold(c)
	ag := c.ag
	stopped := runningAppSubs(c)
	toClose := m.stopAppSubs(c, endPerson, &out)
	if stopped > 0 && c.tr != nil {
		if !noted && !turnRunning(c) {
			out.emitItems(c, c.tr.AddNote("muted", "Stopped."))
		}
		if err := c.tr.Flush(false); err != nil {
			log.Printf("chats: flush %s: %v", c.meta.ID, err)
		}
	}
	late := false
	if d := c.carry; d != nil {
		d.human = true
		if late = d.handing; late {
			d.stop = true
		}
	}
	out.emitCounts(c)
	c.mu.Unlock()
	m.send(out)
	closeAgents(toClose)
	if ag == nil || late {
		return nil
	}
	return ag.Interrupt()
}

// Decide answers a permission request. The request is named by who asked together with its id:
// asker is the subagent on its card, "" for the chat's own agent. The answer goes to the asker's
// process and to that request's card, and to nothing when the request is not open (ErrNoRequest).
// It acts on the chat's current branch.
func (m *Manager) Decide(id, asker, requestID string, allow bool) error {
	return m.DecideOf(id, "", asker, requestID, allow)
}

// DecideOf is Decide for a branch of the chat; branch "" is the current one.
func (m *Manager) DecideOf(id, branch, asker, requestID string, allow bool) error {
	var out outbox
	var d *carry
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return err
	}
	defer func() { c.mu.Unlock(); m.send(out); m.handOff(c, d) }()
	tr, err := m.trOf(c, &out)
	if err != nil {
		return err
	}
	if !tr.PermOpen(asker, requestID) {
		return ErrNoRequest
	}
	ag := permAgent(c, asker)
	if ag == nil {
		return errors.New("the agent is not running")
	}
	if err := ag.Decide(requestID, allow); err != nil {
		return err
	}
	before := view(c)
	if m.permsClosed(c, before, tr.Decided(asker, requestID, allow), &out) {
		d = m.deliver(c, &out)
	}
	return nil
}

// permAgent is the process that holds asker's permission requests: an app-spawned subagent's own,
// else the chat's, which holds its own and its native subagents'. nil when that process is gone.
// c.mu held.
func permAgent(c *Chat, asker string) agent.Agent {
	if s := c.subs[asker]; s != nil && s.app {
		return s.ag
	}
	return c.ag
}

// permsClosed writes and sends ups, the thread's changes after permission requests were answered
// (Decide) or closed because the subagent that asked reached a final status (endSub), and the
// chat's view when that changed it; before is the view from before. These two are how a chat
// leaves approval while no turn of its own agent is running; it reports whether the chat left
// approval, which is when a caller that may start a turn checks for owed results (deliver).
// c.mu held.
func (m *Manager) permsClosed(c *Chat, before model.ChatView, ups []transcript.Update, out *outbox) bool {
	if len(ups) == 0 {
		return false
	}
	if err := c.tr.Flush(false); err != nil {
		log.Printf("chats: flush %s: %v", c.meta.ID, err)
	}
	out.emitItems(c, ups)
	now := view(c)
	if now != before {
		out.emitChat(c)
	}
	return before.Status == model.StatusApproval && now.Status != model.StatusApproval
}

// Move puts a plain chat in another group. Its settings are unchanged.
func (m *Manager) Move(id, group string) error {
	if !m.groupExists(group) {
		return fmt.Errorf("no such group %q", group)
	}
	var out outbox
	c, err := m.lockTop(id)
	if err != nil {
		return err
	}
	if c.meta.Board != "" {
		c.mu.Unlock()
		return errors.New("a board chat moves with its board")
	}
	c.meta.Group = group
	err = m.save(c)
	out.emitIdentity(c)
	c.mu.Unlock()
	m.send(out)
	return err
}

// Stop ends the chat's agent (archive, delete, board delete): every branch of the chat that is
// loaded or has a process is stopped, main included (see stopOne).
func (m *Manager) Stop(id string) {
	if top, err := m.topChat(id); err == nil {
		m.stopAll(top)
	}
}

// stopAll stops every branch of the top-level chat top.
func (m *Manager) stopAll(top *Chat) {
	for _, c := range m.branchesOf(top) {
		m.stopOne(c)
	}
}

// SetArchive sets the chat's archive state, which is the top-level chat's alone: its branches
// read it from there.
func (m *Manager) SetArchive(id string, a model.Archive) error {
	var out outbox
	c, err := m.lockTop(id)
	if err != nil {
		return err
	}
	c.meta.Archive = a
	err = m.save(c)
	out.emitIdentity(c)
	c.mu.Unlock()
	if a.Archived && m.StopPreviewsForChat != nil {
		m.StopPreviewsForChat(id)
	}
	m.send(out)
	return err
}

// Delete stops the chat and removes it and its history, its branches and all its images
// included: each branch is stopped and taken out of the manager, then the whole folder goes and
// one chat_removed is sent. The agent CLIs' own session files are left alone.
func (m *Manager) Delete(id string) error {
	return m.remove(id)
}

// remove is what Delete does.
//
// It holds the creation lock of the id from before the chat leaves the map until chat_removed is
// sent: a creation with the same id (CreateChat) waits, and then finds the id free and its folder
// gone. The lock is taken after the chat was stopped.
func (m *Manager) remove(id string) error {
	top, err := m.topChat(id)
	if err != nil {
		return err
	}
	m.stopAll(top)
	defer m.ids.lock(id)()
	top, err = m.lockTop(id)
	if err != nil {
		return err
	}
	top.mu.Unlock()
	if !m.retire(top) {
		return ErrNotFound // deleted meanwhile
	}
	m.mu.Lock()
	var branches []*Chat // the registered ones, and one a Send is still making
	for _, b := range m.chats {
		if b.top == top {
			branches = append(branches, b)
		}
	}
	m.mu.Unlock()
	for _, b := range branches {
		m.retire(b)
	}
	if m.StopPreviewsForChat != nil {
		m.StopPreviewsForChat(id)
	}
	m.closeImages(top) // its images go with the folder: nothing is written there from here on
	// The clones of its Git workers go with it when the switch of Settings says so. Those whose
	// imports are still to come are removed by the import (importWorker). They are read before the
	// folder goes: an unloaded chat's records are only there.
	clones := m.workerClonesOf(append([]*Chat{top}, branches...))
	if err := os.RemoveAll(m.chatDir(id)); err != nil {
		return err
	}
	m.Bridge.Forget(editorbridge.Chat(id))
	top.goneMu.Lock() // what is still queued for the chat is dropped from here on (see cast)
	m.Bridge.SendChat(id, map[string]any{"type": "chat_removed", "id": id})
	top.goneMu.Unlock()
	for _, b := range clones {
		removeClone(m.Store.P.Root, b)
	}
	return nil
}

// ChatsOfBoard lists the top-level chats of a board.
func (m *Manager) ChatsOfBoard(boardID string) []model.ChatMeta {
	var out []model.ChatMeta
	for _, c := range m.all() {
		if c.top != nil {
			continue
		}
		c.mu.Lock()
		meta, unlisted := c.meta, c.unlisted
		c.mu.Unlock()
		if boardID != "" && meta.Board == boardID && !unlisted {
			out = append(out, meta)
		}
	}
	return out
}

// GroupOf is the board's group for board chats, else meta.Group.
// A chat whose board is gone counts as ungrouped. A branch's meta has no group: it is its
// top-level chat's (whose mu must not be held).
func (m *Manager) GroupOf(meta model.ChatMeta) string {
	if meta.Board != "" {
		if bd, ok := m.Boards.Get(meta.Board); ok {
			return bd.Group
		}
		return model.Ungrouped
	}
	if chat, branch := splitID(meta.ID); branch != model.MainBranch {
		if top, err := m.get(chat); err == nil {
			top.mu.Lock()
			defer top.mu.Unlock()
			return top.meta.Group
		}
	}
	return meta.Group
}

// Busy reports whether the agent of the chat's current branch is thinking, writing, running a
// tool or waiting for approval. It says nothing of the chat's other branches, each of which may
// be working: BusyOf asks for one of them, and the chat's view counts them (ChatView.Working).
func (m *Manager) Busy(id string) bool { return m.BusyOf(id, "") }

// BusyOf is Busy for a branch of the chat; branch "" is the current one. It is false for a branch
// the chat does not have.
func (m *Manager) BusyOf(id, branch string) bool {
	c, _, err := m.lockBranch(id, branch)
	if err != nil {
		return false
	}
	defer c.mu.Unlock()
	return busy(c)
}

// Shutdown writes everything still open and ends every agent without waiting (the caller then
// ends what is left with agent.EndAll). A running turn keeps TurnActive, so the chat shows as
// Stopped next time. A turn carrying subagent results is settled here, as stopped by the human, so
// the closing process's exit, handled or not before the server ends, changes nothing. Every chat is
// held: a turn end the closing process still reports starts no delivery, and what is owed stays
// owed for the next run.
//
// From its first step on no process is started (see Manager.down): a message, a fork or a
// subagent that comes later is refused with ErrShutdown, and a process whose start had the chat's
// lock first is on the chat when Shutdown gets to it. It can be called again.
func (m *Manager) Shutdown() {
	m.down.Store(true) // before the chats are listed: see Manager.down
	for _, c := range m.all() {
		var out outbox
		c.mu.Lock()
		setHold(c)
		m.cancelChatRetry(c, "shutdown") // TurnActive stays set: the next load shows the chat as stopped
		if c.tr != nil && !c.unlisted {  // nothing is written for an unlisted chat; its process is still closed
			if c.carry != nil {
				c.carry.human = true
				m.endCarry(c, false, &out)
			}
			if err := c.tr.Flush(true); err != nil {
				log.Printf("chats: flush %s: %v", c.meta.ID, err)
			}
			for _, s := range c.subs {
				m.flushSub(c, s, true) // native running ones stay running; the next load marks them stopped
			}
			m.logSave(c)
		}
		// A subagent that is being retried was doing no work a stop loses: it is paused, with its
		// session and the reason, for its parent to resume after the next start (design D11). No
		// turn may start now, so its parent is not told.
		var aft after
		for _, s := range c.subs {
			if w := s.retry; w != nil && w.limit && s.app && s.meta.Status == model.SubRunning {
				// It waits for a plan limit: the wait goes on after the next start (limitwait.go).
				w.cancel(m.retryGate)
				s.retry, s.limitHeld = nil, true
				m.saveSub(c, s)
			} else if w != nil && s.app && s.meta.Status == model.SubRunning {
				m.cancelSubRetry(c, s, "shutdown")
				m.pauseSub(c, s, w.reason, w.kind, model.CauseRetryingAtStop, false, &out, &aft)
			}
		}
		toClose := append(aft.close, m.stopAppSubs(c, endShutdown, &out)...) // app-spawned processes must not outlive the server
		m.revokeChatExtras(c.meta.ID)
		if c.ag != nil {
			go c.ag.Close() // Cursor's Close waits for the process, forever when its children hold its output
		}
		out.emitCounts(c)
		c.mu.Unlock()
		m.send(out)
		closeAgents(toClose)
	}
	m.waitImports() // the Git workers whose runs ended here are imported before the server goes (gitimport.go)
}

func uuid() string {
	b := make([]byte, 16)
	rand.Read(b)
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
