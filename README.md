<p align="center">
  <img src="assets/icon/AppIcon.png" width="96" alt="AI Whiteboard icon">
</p>

# AI Whiteboard

**Excalidraw whiteboards that your coding agents can read and draw on.**

AI Whiteboard is an app that puts [Excalidraw](https://excalidraw.com) boards and coding-agent
chats in one window. Claude Code, Cursor, Codex and pi work on the board with you. Select a few shapes
and ask "explain this", or ask for "the request flow between these services", and the agent draws
it on the board while you watch. The agents run on your own machine, or on another one you own,
using the agent logins you already have. The app is one
codebase (React Native) that runs on a Mac as a desktop app, and on an iPhone, an iPad and an
Android phone or tablet.

![The AI Whiteboard window: the sidebar with groups, whiteboards and chats, an architecture diagram on the board, and beside it the chat in which the agent was asked to draw and explain it](docs/screenshots/hero.png)

## What you can do with it

### Work on a board together with an agent

Every whiteboard has its own chats, and the agent of such a chat has tools for the board.

- **It reads what you drew.** The agent gets the board as text (shapes, labels, what each arrow
  connects) and can ask for a picture of it, to see colours, layout and overlaps.
- **It knows what you are looking at.** It can see which board is on screen, the visible area and
  your selection. Press ⌘L to put the selected shapes into your message, or ⌘⇧L and click to
  point at a spot on the board.
- **It draws directly on the board.** New and changed elements appear as the agent works,
  marked with the agent's name. When your window is editing the board, each change the agent makes is
  one undo step, so ⌘Z takes it back; a change it made with no window editing has none.
- **It works across boards.** When you ask for it, an agent creates a new board or brings a
  board to your screen.

You keep drawing while the agent works, and a pill on the board says which agent is working on it.

### Chat with Claude Code, Cursor, Codex and pi

A chat belongs to a whiteboard or stands alone: a plain chat is a coding-agent chat without a
board. Either way you pick the agent, its model, the effort, and the folder it works in, per chat.

![A coding-agent chat: the user's message, the agent's answers, shell runs and a file edit shown as cards with a red and green diff, and the composer with the chat's folder, model and effort](docs/screenshots/chat.png)

- **Tool calls are cards** in the thread, with the command or the diff of the edit. When an agent
  asks for permission, the request is a card you answer with **Allow** or **Don't**.
- **Images in a message.** Paste an image or attach a file (PNG, JPEG, GIF, WebP) and the agent
  gets it with your text.
- **Quote and comment.** Select a passage of an answer, press ⌘L, and write your comment on
  exactly that passage. A message can carry several.
- **Context and plan usage.** A ring in the composer shows how full the context window is. A
  click opens the context breakdown and shows available plan limits for Claude Code, Cursor and
  Codex. Codex reports input and output token counts. The sidebar gauge shows the tightest limit
  on this computer. Open it or choose **Plan usage** in Settings to see every agent’s limits and
  reset times on connected servers. Every row says how old its own number is: a number the agent
  sent on its own during a turn updates only the rows it carried, so a row from a check hours ago
  shows as “as of 3h ago”.
- **Agents read usage and wait out a plan limit.** Every chat’s agent and every subagent has the
  board tool `get_usage`: every agent and Claude account with each limit’s share used, reset
  time, age and which limit binds now (it runs a check when the newest is older than a minute; a
  failed check answers with the last reading and the reason). When a turn of a chat or subagent
  fails at a plan limit and the reset of the binding limit is known, the app does not spend its
  retries: it shows “Waiting for the usage limit” with the time, waits for the reset plus 30
  seconds and carries on, also after the server restarts. Stop cancels the wait; `POST
  /api/chats/{id}/retry-now` (with `?sid=` for a subagent) tries at once. A reset more than 12
  hours away is not waited for: a subagent is paused and a chat’s turn ends, with the reset time
  in the message. The reset time comes from the agent’s plan usage that the app holds (Claude and
  Codex); Cursor and pi report none when a limit is reached, so for them, and when no reset is
  known, retries go on as for any temporary error.
- **Several chats at once.** Chats keep working while you look at another one. The sidebar marks
  the ones that are working, and drafts of unsent messages are kept.

<p>
  <img src="docs/screenshots/composer-images.png" width="49%" alt="A new chat with two images attached to the message, and the composer's chips for agent, folder, model, effort and subagents">
  <img src="docs/screenshots/permission-card.png" width="49%" alt="A chat in which the agent asks to run git push: a card with the command and the buttons Allow and Don't">
</p>

### Use several Claude accounts

Besides the computer's own Claude Code login, you can add Claude accounts in **Settings › Claude
accounts**, log each into a different Claude subscription, and pick one per chat like any other
agent. Each account runs in a Docker container of its own and sees only the folders you give it,
so a chat on an account works in one of those folders; the computer's own `~/.claude` is never
mounted.

### Test a web app with Browser Preview

Open **Preview** from the project chat header, or from **Chat info** on a phone. Pick a named
server from the workspace’s `.claude/launch.json`, enter a launch command, or attach to an app
that is already running. Preview shows the command or origin when it needs your approval.

Ask Claude Code, Codex, Cursor, or pi to navigate, interact, inspect the DOM and console, and
capture evidence. The **Phone** preset uses a 375 × 812 CSS viewport, touch input, and device
pixel ratio 3. Agent screenshots appear on the screenshot tool card. In the live preview, use
**Take control** to interact with the same page, then release control so the agent can continue.
The **Tools** view shows connection and runtime status, including reasons a browser check is blocked.

Claude Code also gets `/tandem-preview:run` and `/tandem-preview:verify`. In other agents, ask for
the same workflow or call the Preview MCP tools in a project skill. Explicit verification can
run at any time. Set `autoVerify` to `true` in the launch file to request a browser check after web
edits when the agent can verify the change.

For example, this configuration starts `npm run dev` from `apps/web`.

```json
{
  "version": "0.0.1",
  "configurations": [
    {
      "name": "web",
      "runtimeExecutable": "npm",
      "runtimeArgs": ["run", "dev", "--", "--port", "5173"],
      "cwd": "apps/web",
      "port": 5173,
      "autoPort": true
    }
  ]
}
```

The browser runs on the chat’s Tandem server. Open **Install Chromium** in Preview to prepare the
managed browser, or use a compatible Chrome, Chromium, or Edge installation on that server.
The desktop bundle supplies the worker runtime. Standalone servers need a supported Node runtime.
Docker-backed Claude accounts use a separate browser container that can reach the app on the
account’s loopback interface. A preview on a remote server can be viewed from desktop or mobile.

### Talk to your chats

With your own [ElevenLabs](https://elevenlabs.io) key, you can speak to the app and have it speak back. The key is yours, is
typed once in **Settings** (the gear at the foot of the sidebar), stays on the device that you typed it on (in the Keychain
or Keystore of a phone, in a file only the desktop app's main process reads) and goes to ElevenLabs and nowhere else. Voice
is off until you add a key, and the app does not touch the microphone until you press a voice control.

- **Dictate.** Press the microphone next to the box and speak: your words appear in the box as you say them, and nothing is
  sent until you press Send.
- **Speech mode.** Talk to a chat turn by turn. Your words are sent as an ordinary message after a pause (or when you press
  Send, if you switch **Auto-send** off), and the agent's reply is spoken sentence by sentence as it is written. Mute and End
  are in the speech bar; a tap on its waveform interrupts the reply. While the reply is spoken the app does not listen; it
  listens again when the reply is over.
- **Read aloud.** Any message has a **Read aloud** action; it skips code blocks unless you switch that off in Settings.
- **The pill on a board.** A small control at the bottom of a board: speak to the board's chats without opening one, with the
  selection on the board added to what you say. On a desktop, hold Space to talk and let go to send.
- **Your voice.** Pick one of ElevenLabs' voices (each has a preview that costs nothing), the speed, the language and the
  models in Settings. A message you sent by voice has a small microphone mark, on the device that sent it.

If the key is missing, refused or out of credits, or the microphone is blocked, a popover next to the control says so and offers
the fix; the chat keeps working in text.

### Branch and fork a chat

A chat is a tree, not a line. From any message you can **Branch** (continue from that point on a
new branch, the old one stays), **Branch and edit** (the same, with the message back in the
composer to change), or **Fork to new** (copy the chat up to there into a new chat). The chat
tree (⌘⇧B) shows every branch and fork, can be searched, and lets you label messages as
bookmarks. Branches of one chat can work at the same time.

![The chat tree popup: the messages of a chat as a tree with three branches, the current message marked](docs/screenshots/chat-tree.png)

### Let an agent hand work to subagents

An agent can start subagents and carry on when their results come back. A subagent can be another
agent or another model than the chat's own, so a Claude Code chat can hand a task to Cursor, Codex or pi.

![A chat whose agent started subagents: one row per subagent with its model, tool count, time and context use, two of them done, one waiting on a subagent of its own that is still working](docs/screenshots/subagents.png)

Each subagent is a row in the thread that shows what it is doing; a click opens its own thread.
Before the first message you set two limits for the chat: the **depth** (off, or one to three
levels of subagents starting subagents) and how many may **run at once** (up to 100).

Ask the orchestrator to set `git: true` on `spawn_subagent` when you want the worker to commit.
It works with every agent: Claude, Cursor, pi and Codex. Tandem clones the chat's repository at its current commit, so commit
any changes the worker needs before spawning it. The worker can create branches, stage files, and
commit inside its clone using the server user's Git author identity or one supplied with the task.
When the worker's run ends (it finishes, fails, is stopped or is paused), Tandem imports each branch
the worker committed on into the chat's repository as `tandem/<subagent id>/<branch>`. These are
ordinary local branches: `git branch` lists them, and you can check them out, diff them or merge
them. The result the orchestrator gets names each branch, its tip and its number of commits, so the
orchestrator reads and merges them in the repository itself and never reaches into the clone. Tandem
never deletes a branch, and never moves the checked-out branch, the index or the working tree of the
repository: a branch under `tandem/` that is checked out there is refused, not moved. A worker that is
resumed and ends again is imported again, and a branch the worker deletes later stays as it was last
imported. Uncommitted changes in the clone are not imported, and the result says so. Removing the
imported branches is up to you.

Tandem pre-approves its own board tools in Codex, including subagent tools where the chat permits
them. When Codex offers a Git worker approval card, **Allow** with session approval also
covers later `spawn_subagent` calls from the same running Codex session. This covers both Git and
ordinary workers. Session approval lasts until the Codex process restarts.

A Git worker may not write to the chat's repository or touch its Git folder. For Codex that is
its sandbox. For Claude, Cursor and pi it is a check of what a tool call names, as strong as the
check that keeps agents out of Tandem's own folder and no stronger: a call that names the
repository's Git folder, or names the repository with a tool that is not a read, is refused
without a card. Reading the repository's files is allowed. It is not a wall around the process:
a shell command can still reach the repository by a path it does not spell out. Only the import
above puts commits there.

**Network for Codex workers.** A Codex subagent has no network: it cannot install a package or upload
what it made. An orchestrating agent can ask for one with network (`network: true` on `spawn_subagent`),
and **Settings > Codex worker network** decides whether Tandem honours it: **Never** (the default)
refuses the spawn, **Any host** lets that worker's commands reach any host, with no per-host limit.
Network never widens what the worker can read or write. The setting covers subagents only, never a
chat's own Codex agent, and affects workers started after you change it; a worker keeps the network it
was started with, and a resume is refused once the setting no longer allows it. A worker with network
can send away anything it can read, and text it reads that tricks it could make it do so. A Git worker
with network may also be able to add a remote and push with your own Git credentials, if they are
reachable from its sandbox (an SSH agent, a credential helper): Tandem does not keep it from them.

On a Claude account, which runs in a Docker container, the folder of the clones is mounted in
every container without you adding it, and is not listed among the account's folders. A container
made before this needs one restart (the account shows "Restart needed") before it can run a Git
worker, and a Git worker started sooner is refused with the restart message. Any chat on that
account can read the clones too: they are copies of your own repositories.

Tandem keeps the clone under the directory `tandem-worker-clones`, beside the Whiteboard state
directory, for resume. Its name has none of the state directory's name, which the guards refuse in
any path an agent names. Clones that Codex workers made earlier, under
`<Whiteboard state directory>-workers`, stay where they are and still resume and import. Clones are kept by default. Under **Settings › Agents › Git worker clones**, turn on
**Remove clones when their chat is deleted**: a clone then goes with its chat, once its branches
were imported. A clone whose last import failed is kept, and the imported branches stay in the
repository.

### Keep your prompts in a library

The prompt library holds the texts you type often, in nested groups. In any chat, ⌘P opens a
search over the library and Enter inserts the prompt at the cursor, as plain text you can edit.

![The prompt library popup: the tree of groups and prompts on the left, the editor for the chosen prompt on the right](docs/screenshots/prompt-library.png)

### Run agents on another machine

The app is the client of every AI Whiteboard server, the one on your own computer included. Your
computer is the first section of the sidebar, and a server on another computer, a workstation, a
build machine, a box with the repositories on it, is a section below it. Each section has its
groups, whiteboards and chats, and all of them behave alike. What you make in a section runs on
that machine, with its agents and folders, and you draw on its boards from your own window. When
a server is down, its section says so and the others keep working.

![The sidebar with three sections: this computer and two remote servers, one connected with its own groups, whiteboards and chats and one that is unreachable; the open chat runs on one of the remote servers](docs/screenshots/remote-servers.png)

Servers are meant for a private network or a VPN, not for the open internet: the secret that
connects an app gives access to everything on that server.

### Stay organised, and stay local

- **Groups and archive.** Sort whiteboards and chats into nested groups by drag and drop. Archive
  what is done: it becomes read-only and leaves the sidebar until you switch on **Show archived**.
- **Your data stays on your disk.** Boards and chats are files in `~/.ai-whiteboard`; a board is
  an ordinary `.excalidraw` file. There is no account and no cloud service of the app's own.
  Agents run through their own CLIs, with the logins and plans you already have.
- **A desktop app, and a phone and tablet app.** On macOS the app is an Electron window. The server
  runs on its own: quitting the app does not stop it or the chats that are working; open the app
  again and they are there. There is no page to open in a browser tab. On an iPhone, an iPad or
  an Android device it is the same app with the layout of its screen: the sidebar and the chat are
  screens one after the other on a phone, side by side on a tablet and a desktop. A phone or
  tablet has no server of its own: it connects to the servers you add, each one on
  another machine (the form takes the output of the server's set-up
  script, or the code the script draws, which the camera scans).
- **Themes.** Light, dark, follow the system, or one of the four Catppuccin flavours. The board's
  canvas follows the theme too, and the board file does not change.

![The same window in the dark theme](docs/screenshots/hero-dark.png)

| Shortcut | What it does |
| --- | --- |
| ⌘L | Put the board's selection, or the text selected in an answer, into the message |
| ⌘⇧L | Click a point on the board to put it into the message |
| ⌘P | Insert a prompt from the library |
| ⌘⇧B | Open the chat tree |
| ⌘J | Show or hide the chat beside the board |
| ⌘B | Show or hide the sidebar |
| ⌘N | New chat |
| Esc | Stop the agent |

Outside macOS the shortcuts use Ctrl in place of ⌘.

## Run it on your own computer

There is no download: you build AI Whiteboard from source.

**You need**

- macOS to build the macOS desktop app; macOS or Linux to build the Windows one. The server alone
  builds for Linux too.
- Go 1.25+. Check with `go version`: a Go older than 1.21 on your `PATH` (for example an old
  `/usr/local/go`) does not download the newer toolchain that `go.mod` asks for, and the build fails.
  On a Mac, `brew install go` and put `/opt/homebrew/bin` before the old Go on your `PATH`.
- Node.js 22.19+ and npm
- At least one agent CLI, installed and logged in:
  [Claude Code](https://claude.com/claude-code) (`claude`), the
  [Cursor CLI](https://cursor.com/cli) (`agent`),
  [Codex CLI](https://learn.chatgpt.com/docs/codex/cli) 0.170.0 or later (`codex`), or pi (`pi`), on your `PATH`
- Codex uses the server user’s existing CLI login and configuration. Select **Codex** in the chat
  composer. To use a binary outside the server’s PATH, pass `-codex /path/to/codex`.
  Codex protects Tandem’s data folder in its workspace sandbox. Tandem uses Codex Auto-review
  to decide eligible requests for access outside the sandbox.
- For Claude accounts only: [Docker](https://docs.docker.com/get-docker/) (Docker Desktop on a Mac),
  running. Without it everything else works, and the accounts are listed greyed with the reason.

**Build and install the app.** From the repo root:

```sh
scripts/build-app.sh    # makes bin/AI Whiteboard.app
scripts/install-app.sh  # copies it to ~/Applications, so Spotlight finds it
```

On a Mac, `scripts/build-app.sh` with no argument makes the macOS app for the Mac's own processor. The
other processor, and the Windows app (an unpacked folder, `bin/windows-<arch>/AI Whiteboard/`, built on
a Mac or on Linux), are named with `--os macos|windows` and `--arch arm64|x64`; the Windows app is not
tested on a Windows computer yet.

**Set the server up, once.** The app starts the server of your computer itself, but the server
does not start until it has been set up: set-up makes its certificate and its secret. Run it once
in a terminal, before the first start or when the first section of the sidebar says that the
server was not started and names this command:

```sh
~/Applications/AI\ Whiteboard.app/Contents/MacOS/ai-whiteboard remote setup
```

Then press **Retry** in the section, or wait a few seconds: the app starts the server and the
section fills. Create a whiteboard, open a chat next to it and start asking.

**Put the app on a phone or tablet.** One script builds the app from the current code and installs
it on an iPhone, an iPad or an Android device that is connected (no store, no account of the
app's own; an iOS install needs an Apple Account signed in to Xcode, a free one is enough):

```sh
node app/scripts/install.mjs --platform android
node app/scripts/install.mjs --platform ios --device "Ana's iPhone"
```

For an iPhone or iPad, the script also needs:

- **Xcode and CocoaPods** (`brew install cocoapods`).
- **The id of the team that signs it**, in the environment: `export AIWB_IOS_TEAM_ID=ABCDE12345`.
  Xcode › Settings › Accounts lists your teams. This command prints every team Xcode knows, with
  its id and whether it is the free personal team:

  ```sh
  defaults read com.apple.dt.Xcode IDEProvisioningTeamByIdentifier | grep -E 'isFreeProvisioningTeam|teamID|teamName' | paste - - - | sort -u
  ```

  A free personal team's install expires after 7 days; run the script again then. A paid team's
  lasts about a year, and the first build registers the device and the bundle id with that team.
- **The device on a cable, unlocked, for the whole run.** Xcode mounts its developer disk image on
  the device before it builds, and it cannot while the device is locked: the build then stops with
  "The developer disk image could not be mounted on this device". Unlock it and run again. The first
  time, answer "Trust This Computer", and turn on Developer Mode (Settings › Privacy & Security)
  if asked. `node app/scripts/install.mjs --platform ios --check` checks all of this without building.

If iOS says "Untrusted Developer" when the app opens: Settings › General › VPN & Device Management ›
your Apple Development entry › Trust.

**Connect the phone to your Mac's server.** The app on a phone adds a server by scanning a QR code
that holds the server's addresses, the fingerprint of its certificate and its secret.
`scripts/server-code.sh` draws it with `qrencode` (`brew install qrencode`). With the Mac app
installed and its server set up, run this from the repo root (it uses the set-up script of the
app in `~/Applications` or `/Applications`):

```sh
sh scripts/server-code.sh
```

In the app on the phone open **Servers**,
**Add server**, **Scan QR code**, and accept the fingerprint only when it is the one printed under the
code. Then clear the terminal (Cmd-K): whoever has the code has the server. The phone must reach the
Mac on its network or a VPN, on port 4748; with the macOS firewall on, allow `ai-whiteboard` when
macOS asks.

## How it works

```mermaid
flowchart LR
  subgraph DESK["Desktop app (Electron)"]
    UI["The app, web build<br/>React Native + Excalidraw"]
    M["Main process<br/>server list and secrets"]
    UI <-->|"IPC"| M
  end
  subgraph MOB["iPhone, iPad, Android"]
    UN["The app, native<br/>React Native, Excalidraw in a web view"]
    NM["Native module<br/>server list in secure storage"]
    UN <--> NM
  end
  S["Go server of this computer<br/>HTTPS, port 4748"]
  R["Go server of another machine<br/>HTTPS, port 4748"]
  A["Agent CLIs<br/>claude, agent, codex, pi"]
  D[("~/.ai-whiteboard<br/>boards and chats")]
  M <-->|"HTTPS and the secret"| S
  M <-->|"HTTPS and the secret"| R
  NM <-->|"HTTPS and the secret"| R
  S -->|"starts and talks to"| A
  A -->|"board tools over MCP<br/>localhost:6006"| S
  S <--> D
```

- The **server** is one Go program. It stores boards and chats and starts the agent processes. It
  serves no page: it has one API, over HTTPS behind a secret, for its clients.
- The **app** is one React Native codebase (Expo), with Excalidraw for the board. On the desktop
  it is built for the web and ships inside an **Electron** app that is the client of every server:
  the app's main process holds the list of servers with their secrets and keeps one connection to
  each, and the screens talk to the main process only. The desktop app starts the server of your
  computer, or finds the one already running, and connects to it as to any other. On an iPhone,
  an iPad or an Android device the screens are native, the board runs in a web view, and a small
  native module makes the connections: it trusts a server's certificate by its fingerprint, the
  same rule as the desktop's, and the list of servers and their secrets stay in the device's
  secure storage.
- Agents reach the board through **MCP tools** (read the board, get a picture, apply changes,
  delete elements, and more) on a second local port, 6006. The window that is editing the board
  carries out the edits, which is how they become undo steps. When no window is, the server's
  headless writer does, with no screen.
- **Voice** does not go through the server. The app itself talks to ElevenLabs with your key: on a phone the app's code does, and on
  the desktop the main process does, so the key stays out of the page. A spoken turn reaches the server as the ordinary
  message that a typed one is.

## Good to know

- **One writer per board.** Any number of windows can show a board and follow it live, but one
  changes it; the others are read-only until you press **Edit here**, which makes that window the
  writer. A window never becomes the writer by itself, only by that button (or by making the board).
- **Agents can edit a board with no window open.** When no window is editing the board an agent
  works on, the server's headless writer, a Node process that runs the app's board engine, does it
  and saves each change, so the board shows it the next time you open it. It needs Node 22 or
  later on the server's machine, or the desktop app's own, and the files that come in the server's
  folder (`headless/`) or in the Mac app; without them, the server works as before and the agent is
  told that no board is open. Text in Excalidraw's own fonts is laid out as a window lays it out; Chinese,
  Japanese, Korean and emoji text uses the machine's fonts, so a Linux server wants Noto CJK and Noto
  Color Emoji installed. Showing the board to you, your selection and your
  view need a window, so the agent cannot use them while it works away.
- **Voice needs ElevenLabs and your key.** The audio of dictation, speech mode and Read aloud goes to ElevenLabs under your
  own account and plan (it uses credits), and the key never goes to a server of AI Whiteboard. On the desktop the main
  process makes the calls, so the key never enters the page. Pressing a voice control without a key opens a popover, not
  a microphone.
- **One instance per machine.** The MCP port is fixed at 6006, so a second AI Whiteboard server
  on the same machine does not start.
- **A server's secret is all or nothing.** Whoever has a server's secret reads and changes every
  chat, whiteboard and group on it. Every server that runs listens on its network, so keep its
  port inside a network you trust.
- **Claude accounts need Docker.** Each account is a container, `aiwb-alias-<id>`, made from the
  image `aiwb/claude:<version>`, which the server builds on first use (about 1 GB, a minute or so;
  the account shows "Preparing" meanwhile) and builds again after an app update, when the
  container is next made. The server finds `docker` on its `PATH`; `-docker /path/to/docker`
  names another program. An account's container keeps running when the server stops, and an
  account can be given its own image (Advanced): it must have `claude` on its `PATH` and
  `/bin/sh`, and `setsid` and `script` are recommended. On Docker Desktop, a folder you give an
  account must be in the folders Docker shares (Settings › Resources › File sharing). Claude
  Code in an account is the image's version: it does not update itself. A development build's
  image is `aiwb/claude:dev`, which is never built again by itself: `docker rmi aiwb/claude:dev`
  gets a newer Claude Code at the next start. Accounts need a macOS or Linux server.
- **pi runs its tools without asking.** pi chats show no permission cards; only access to the
  app's own data folder is refused, and that guard is not a sandbox.
