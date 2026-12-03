# Contributing to Trackside

Thanks for helping. Trackside is small, and the aim is to keep it that way.

## Build and test

```bash
go build -o trackside .
go test -race ./...
```

To check how a change looks without a terminal, render one frame to a
picture:

```bash
./trackside -snapshot map.png -size 1600x952 -cell 16x34                # pixel mode
./trackside -snapshot map.png -size 1600x952 -cell 16x34 -mode braille  # braille mode
```

## Ground rules

- **Privacy first.** What Trackside records about an agent is a session id,
  a folder's name, a tool's name and a short label (a file's base name or a
  command's first word). Never prompts, commands, file contents or replies.
  A change that records more won't be merged.
- **Ask before changing anyone's settings.** Anything that edits an agent's
  settings shows the change first, keeps a backup, and saves only on yes.
- **Crew safety.** A crew member works only in its own worktree, and
  anything risky asks the person first. Don't add ways around that.
- **Small changes, with a test.** A bug fix comes with a test that fails
  without it. For a bigger change, open an issue first so we can agree on
  the approach.

## Adding an agent

- **To drive it as crew:** if it speaks the [Agent Client
  Protocol](https://agentclientprotocol.com), an entry in
  `~/.trackside/agents.json` is all it needs. Otherwise, a backend in
  `backends.go`.
- **To watch its own sessions:** an adapter like `claude.go` or `codex.go`
  that turns its hooks into Trackside's `Event`s. Any agent that can run a
  command can also report through `trackside emit`.
