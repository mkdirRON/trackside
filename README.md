# Trackside

Watch your AI agents run like trains. Each agent is a line on a subway map in
your terminal, and its train moves as the agent works.

![Trackside in pixel mode, in the dark theme, showing eight agents: most working, one waiting for approval, one resting and one disconnected](docs/trackside.png)

Trackside is early. It works with Claude Code and Codex, and anything else
that can run a command can join through `trackside emit`. It has been tested
on macOS, in Ghostty (pixels) and Terminal (braille).

## Reading the map

| On the map | Means |
| --- | --- |
| A pale line with an outlined train | An agent is connected and resting |
| The line in full colour, its train filled in and moving one station per step | The agent is working (a step is one tool call) |
| Candy-cane stripes crawl along the line | The agent is waiting for you to approve something |
| A dashed line with no train | The agent disconnected. Its line is kept for 15 minutes, so it comes back to the same one |
| A faint dotted line | A free line, with no agent on it |

Each line starts with a route bullet, a solid circle in its colour with a
letter, like a subway map's, and the name of its agent (its folder's name)
in the line's colour. The box
under the map lists every line, and adds a word when something needs saying:
*connected* (new on the map), *prompted*, *needs approval*, *disconnected*
or *reconnected*.

## What you need

- **Go 1.27 or later**, to build it.
- **A terminal with the Kitty graphics protocol**, such as Ghostty or Kitty,
  for the full map in pixels. Other terminals get a rougher version drawn in
  braille characters (see [Pixels and braille](#pixels-and-braille)).
- **macOS** for the map's text in Menlo, the Mac's terminal font, drawn so
  it sits in the map. Elsewhere, and in braille mode, text is ordinary
  terminal text.
- macOS or Linux.

## Pixels and braille

Trackside draws the map two ways:

- **Pixels**, the full map, in terminals with the Kitty graphics protocol,
  such as Ghostty and Kitty. The map is drawn as real images at your
  screen's resolution: smooth lines, trains with windows, and labels that
  sit in the map.
- **Braille**, in any other terminal. Each character holds a 2 × 4 grid of
  braille dots, so the map is drawn in dots. How it looks depends on how
  your terminal draws braille. macOS Terminal draws it with its braille
  font, whose dots sit well inside each character, so lines come out as
  small clusters of dots with gaps between them.

![The same map in braille mode, as macOS Terminal draws it: each line is a row of small clusters of dots](docs/trackside-braille.png)

*Braille mode in macOS Terminal, in the same size window as the picture at
the top.*

Trackside checks what your terminal can do when it starts and picks pixels
if it can. To switch at any time, choose **Display** on the main menu, or
press `m`. In braille mode, the box under the map shows `m pixels` whenever
your terminal can show the pixel map. `-mode pixel` or `-mode braille` picks
one when you start Trackside.

## Install and run

With Go 1.27 or later:

```bash
go install github.com/mkdirRON/trackside@latest
trackside
```

Or build it from a clone:

```bash
git clone https://github.com/mkdirRON/trackside
cd trackside
go build -o trackside .
./trackside
```

The commands below use `./trackside`; if you installed it with `go install`,
leave off the `./`.

Trackside opens on its menu. Behind it is your live map, dimmed, when agents
are connected, or a running demo when none are. Press Enter to open the live
map. To go straight to the demo instead:

```bash
./trackside -demo
```

## Connect an agent

Choose **Connect an agent** on the menu. If no agent was set up when
Trackside started, it's the first item. The screen lists Claude Code and
Codex, and how each stands on your Mac.

1. **Pick one and press `enter`.** The card says what connecting it changes:
   which settings file gets Trackside's hooks, and what they record. `v`
   shows the details. Nothing is saved yet.
2. **Press `y` to save.** Only `y` saves. A backup of the settings file is
   kept next to it, and every other setting and hook is left alone. Trackside
   also copies itself to `~/.trackside/bin/trackside`, which is what the hooks
   run.
3. **Start the agent in any folder.** The card waits for its first signal,
   so you know it works, then `enter` opens the live map with the new line
   marked *connected*. Each session gets its own line. For Codex, first
   trust the hooks in Codex (see below).

On an agent that's already set up, `enter` checks everything works: it
refreshes Trackside's copy and waits for a signal. `d` disconnects an agent,
again only after `y`. **Disconnect all agents**, at the end of the list, takes
the hooks out of every agent that has them, with a backup of each file.

You don't need to refresh the copy after rebuilding Trackside: when you start
a newer build, it replaces the copy itself.

The Connect screen sets up hooks for every project. The `setup` command below
does the same from a terminal, and can also set up just one project.

## Connect Claude Code from a terminal

```bash
./trackside setup claude
```

This adds Trackside's hooks to your Claude Code settings
(`~/.claude/settings.json`). It shows you the change and asks before saving,
keeps a backup of the old file, and leaves every other setting and hook alone.
It also copies Trackside to `~/.trackside/bin/trackside`, which is what the
hooks run. When you start a newer build, Trackside refreshes that copy itself.

Then start Claude Code in any folder. Each session gets its own line.

- **Try it on one project first:** `./trackside setup claude -project DIR`
  puts the hooks in `DIR/.claude/settings.local.json` instead.
- **See the hooks without changing anything:** add `-print`.
- **Take them out again:** add `-remove` (with the same `-project`, if you
  used one).

## Connect Codex from a terminal

```bash
./trackside setup codex
```

This adds Trackside's hooks to `~/.codex/hooks.json` (or `$CODEX_HOME`), in
the same careful way as for Claude Code. Then:

1. Open Codex and run `/hooks`. Codex skips new hooks until you review and
   trust them there, and it asks again if they ever change.
2. Start Codex in any folder. Each session gets its own line.

`-project DIR`, `-print` and `-remove` work as they do for Claude Code. With
`-project`, the hooks go in `DIR/.codex/hooks.json`, which Codex reads only in
a project you've trusted.

## What the hooks record

For each event, only:
- The agent's session ID and process ID.
- The agent's name: the name of the folder it runs in.
- The tool's name, plus a short label: a file's name, a command's first word,
  or a website's host.

Never your prompts, commands, file contents or the agent's replies.

Events are appended to `~/.trackside/events.jsonl`, which only your user can
read, and the file is rotated at 4 MB. The hooks run in the background, print
nothing and always succeed, so they can't change what Claude does.

## Other agents

Any agent that can run a command when something happens can appear on the
map:

```bash
trackside emit -agent my-session -name myproject -kind hello -pid 4242
trackside emit -agent my-session -kind prompt
trackside emit -agent my-session -kind step -label "Edit · main.go"
trackside emit -agent my-session -kind rest
trackside emit -agent my-session -kind bye
```

| Kind | When to send it |
| --- | --- |
| `hello` | The agent started |
| `prompt` | It was given work |
| `step` | It started a step (a tool call, say) |
| `step_done` | A step finished. Use `-reason interrupt` if it was cut short |
| `held` | It's waiting for approval |
| `rest` | It finished and is waiting for its next prompt |
| `bye` | It ended |

`-agent` is any ID that stays the same for the whole session. With `-pid`,
Trackside notices if the agent's process dies without sending `bye`. Keep
secrets out of labels. `trackside emit -help` lists everything.

## The Conductor

Press `c` on the live map to open the Conductor: a chat down the right of the
map where you can ask about your agents, such as "who needs approval?" or "what
has coder been doing?". Type, press `enter` to send, and `esc` to close it.

The answers come from Claude Code, which Trackside runs in the background
with your own Claude Code login, so it needs the `claude` command, signed in.
Each question counts as Claude Code use. How Anthropic meters that (your
plan's limits, or a separate allowance for programmatic use) depends on
their current terms; the drawer shows the usage Claude Code reports.

The Conductor itself only looks and asks. Its tools are Trackside's own
(served by `trackside mcp`): `agents` and `activity` to see the live map, and
four for its crew. It has no tools to read files, edit them or run commands,
and it can't message or steer the sessions you start yourself. It knows what
the hooks record: labels like `Edit · main.go`, never your prompts or
replies. It starts with an empty conversation each time you open Trackside.

### The crew

Ask the Conductor for work ("fix the failing tests in ~/code/app") and it
can start a **crew member**: an agent that does that one task in its own git
worktree, a separate copy of the repo on a branch of its own
(`trackside/<name>`, in `~/.trackside/worktrees`). Your own checkout is
never touched.

- **You say yes first.** A card shows the agent, repo, branch, worktree and
  the exact task; `y` starts it, `n` doesn't. The worktree starts from the
  last commit, so uncommitted work isn't in it.
- **It asks before anything risky.** Without asking it may change files in
  its worktree and run read-only commands. Anything else (other commands,
  writing outside its worktree, the network, `git push`) shows a card: `y`
  allows it, `n` refuses. Waiting questions show along the top of every
  screen; `c` opens the whole card.
- **It's on the map** as `crew·<name>`, with the same labels-only steps as
  any agent.
- **When it's done** it commits on its branch, and the Conductor tells you
  what it did. Merging the branch is up to you. Worktrees and branches are
  never deleted.
- **One at a time,** and quitting Trackside stops it.

**Which agents can be crew.** Claude Code, with your own login (used as for
the Conductor, above),
and any agent that speaks the [Agent Client Protocol](https://agentclientprotocol.com)
(ACP): Gemini CLI, Goose, OpenCode, Cursor, Copilot and others, or Codex and
Claude through their ACP adapters. List them in `~/.trackside/agents.json`,
each with the command that starts it in ACP mode (each agent's docs give its
flag), for example:

```json
{"agents": {"gemini": ["gemini", "--experimental-acp"]}}
```

## Keys

| Key | On the map |
| --- | --- |
| `esc` | Back to the menu |
| `c` | Open the Conductor (on the live map) |
| `t` | Switch theme (light "day" or dark "cyber") |
| `m` | Switch between pixels and braille |
| `space` | Pause |
| `a` | Approve the demo's waiting agent |
| `q` | Quit |

On the menu, use `↑` `↓` (or `j` `k`) and `enter`, or press `1` to `6`.
**Display** on the menu switches between pixels and braille too.
**Clear the live map** takes every agent's line off the live map, and they
stay off when Trackside starts again. It asks first. Hooks stay set up, so an
agent that's still running comes back the next time it does something.

On the Connect screen, `↑` `↓` choose an agent, `enter` connects it (or
checks it, if it's set up already), `d` disconnects it, `y` saves, `v` shows
the details of a change, and `esc` goes back.

## Options

| Option | Does |
| --- | --- |
| `-theme cyber` or `-theme day` | Pick the theme to start with: dark "cyber" (the default) or light "day" |
| `-calm` | Reduce motion: no pulsing rings, and the stripes stand still |
| `-mode pixel` or `-mode braille` | Force a renderer (the default, `auto`, picks for you) |
| `-demo` | Open straight on the demo |
| `-fps 60` | Frames per second |
| `-inline` | Send images inline instead of through temporary files |

**Snapshots.** To render one frame to a file without a terminal (handy for
checking the look):

```bash
./trackside -snapshot map.png -at 8 -size 1600x952 -cell 16x34
```

That's the demo 8 seconds in, laid out as a 1600 × 952 pixel window with
16 × 34 pixel character cells. Add `-mode braille` for a picture of braille
mode as macOS Terminal draws it (in its braille font, so the picture matches
what you'd see there), or use a `.txt` file to get the braille as text. Set `TRACKSIDE_SNAPSHOT=live` to render the live map rather than the
demo.

**Environment variables:**
- `TRACKSIDE_DEBUG=1` logs which fields each hook received, and which process
  was picked, to `~/.trackside/hook-keys.log`. It never logs the values.
  (Codex's hooks run in its background process, which doesn't see variables
  you set when starting a Codex window.)
- `TRACKSIDE_FONT=terminal` draws the map's text as ordinary terminal text.

## How it works

Agents never talk to Trackside directly. Their hooks append events to
`~/.trackside/events.jsonl`, and Trackside follows that file. On launch it
replays recent events, so agents already running show up straight away. Each
agent's events drive a small state machine (resting, working, needs approval,
disconnected), and every couple of seconds Trackside checks that each agent's
process is still alive.

The map is drawn once, at your window's real pixel size, and sent to the
terminal as a single image. Trains, rings, stripes and labels are small
images, each made the first time it's needed and then only moved, so a frame costs about a millisecond.

| File | What's in it |
| --- | --- |
| `scene.go` | The map: lines, stations, river and parks |
| `live.go` | Agent states, and how events move the trains |
| `events.go`, `emit.go` | The events file and the `emit` command |
| `claude.go`, `codex.go` | The Claude Code and Codex hooks |
| `setup.go` | Adding and removing hooks in an agent's settings |
| `connect.go` | The Connect screen |
| `render.go`, `raster.go` | Drawing the map, in pixels and in braille |
| `textscreen.go`, `termsim.go` | Braille: sending only the cells that changed, and pictures of it |
| `stripes.go` | Candy-cane stripes for agents waiting for approval |
| `font.go`, `text.go` | The map's text, route bullets and status box |
| `terminal.go` | The Kitty graphics protocol |
| `main.go`, `menu.go`, `demo.go` | The program, its menu, and the demo |
| `conductor.go`, `mcp.go` | The Conductor's chat and its brain, and the tools it uses |
| `crew.go`, `backends.go` | The crew, and the Claude Code and ACP drivers behind it |

Run the tests with `go test ./...`.

## Known gaps

- If you press Esc while Claude is replying, Claude Code doesn't report it.
  The train can keep showing "working" for up to about a minute, until Claude
  reports that it's idle. (Codex does report it.)
- Codex runs its hooks in a background process that its windows share, so
  Trackside relies on Codex saying goodbye when a window closes. It does on a
  normal quit, but it sometimes also closes an idle session behind a window
  that's still open. That line shows as disconnected until your next prompt,
  when it comes back as *reconnected*.
- The menu card still uses the terminal's font.
- After you connect an agent, a session of it that was already open may need
  restarting before it shows up. This hasn't been checked yet.
- Pasting several lines into the Conductor sends the message at the first
  line break.
- The Conductor's drawer covers the right-hand side of the map while it's
  open.
- Crew members work only while Trackside runs. The ACP driver is tested
  against a stand-in agent, not yet against a real one.
- So far tested by hand only on macOS, in Ghostty and Terminal. It builds on
  Linux, and its tests run there in CI, but nobody has used it there yet.

## Contributing

Issues and pull requests are welcome: see [CONTRIBUTING.md](CONTRIBUTING.md).
To report a security problem, see [SECURITY.md](SECURITY.md).

## License

Apache License 2.0. See [LICENSE](LICENSE).
