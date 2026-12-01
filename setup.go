package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// hookAgent is an agent whose hooks Trackside can set up. Claude Code and
// Codex keep hooks in the same shape of JSON — event, matcher groups, then
// handlers — so one set of careful editing code serves both.
type hookAgent struct {
	name        string // the word after "trackside hook" and "trackside setup"
	product     string // "Claude Code"
	short       string // "Claude"
	source      string // what its events say they're from ("claude-code")
	command     string // the command that starts it ("claude")
	events      []string
	entry       func(bin, event string) map[string]any
	userFile    func(home string) string
	projectFile func(dir string) string
	projectHelp string // what -project does
	after       string // what to do once the hooks are saved
}

// marker identifies Trackside's own hook entries for this agent, so setup can
// find, skip and remove them without touching anyone else's.
func (ag hookAgent) marker() string { return "hook " + ag.name }

func hookAgentNamed(name string) (hookAgent, bool) {
	switch name {
	case "claude":
		return claudeAgent, true
	case "codex":
		return codexAgent, true
	}
	return hookAgent{}, false
}

// The Claude Code hook events Trackside listens to.
var claudeEvents = []string{
	"SessionStart", "UserPromptSubmit", "PreToolUse", "PostToolUse", "PostToolUseFailure",
	"PermissionRequest", "Notification", "Stop", "StopFailure", "SessionEnd",
}

// hookMarker identifies Trackside's own Claude Code hook entries.
const hookMarker = "hook claude"

var claudeAgent = hookAgent{
	name: "claude", product: "Claude Code", short: "Claude", source: "claude-code", command: "claude",
	events: claudeEvents, entry: hookEntry,
	userFile:    func(home string) string { return filepath.Join(home, ".claude", "settings.json") },
	projectFile: func(dir string) string { return filepath.Join(dir, ".claude", "settings.local.json") },
	projectHelp: "add the hooks to this project only (its .claude/settings.local.json) instead of every project",
	after:       "Start (or restart) Claude Code; it will appear in Trackside as a new line.",
}

func installedBinary() string { return filepath.Join(dataDir(), "bin", "trackside") }

// setupClaude sets up Claude Code's hooks (see setupHooks).
func setupClaude(args []string, in io.Reader, out io.Writer) error {
	return setupHooks(claudeAgent, args, in, out)
}

// setupHooks adds (or with --remove, takes out) Trackside's hooks in an
// agent's settings file. It shows the change and asks before saving, keeps a
// backup, leaves every other setting and hook as it was, and running it twice
// changes nothing more.
func setupHooks(ag hookAgent, args []string, in io.Reader, out io.Writer) error {
	fs := flag.NewFlagSet("setup "+ag.name, flag.ContinueOnError)
	fs.SetOutput(out)
	project := fs.String("project", "", ag.projectHelp)
	remove := fs.Bool("remove", false, "take Trackside's hooks out again")
	yes := fs.Bool("yes", false, "save without asking")
	printOnly := fs.Bool("print", false, "only print the hook settings, change nothing")
	if err := fs.Parse(args); err != nil {
		return err
	}
	home, _ := os.UserHomeDir()
	path := ag.userFile(home)
	if *project != "" {
		path = ag.projectFile(*project)
	}
	bin := installedBinary()
	if *printOnly {
		b, _ := json.MarshalIndent(map[string]any{"hooks": hookBlockFor(ag, bin)}, "", "  ")
		fmt.Fprintln(out, string(b))
		return nil
	}

	c, err := planHooks(ag, path, *remove)
	if err != nil {
		return err
	}
	changed := c.events
	if len(changed) == 0 {
		if *remove {
			fmt.Fprintf(out, "No Trackside hooks in %s — nothing to remove.\n", path)
		} else {
			fmt.Fprintf(out, "Trackside's hooks are already in %s — nothing to change.\n", path)
			fmt.Fprintf(out, "(Run setup again after rebuilding Trackside to refresh %s.)\n", bin)
			if err := installSelf(bin); err != nil {
				return err
			}
		}
		return nil
	}

	verb := "Add"
	if *remove {
		verb = "Remove"
	}
	fmt.Fprintf(out, "%s Trackside hooks in %s\n", verb, path)
	fmt.Fprintf(out, "  events:  %s\n", strings.Join(changed, ", "))
	if !*remove {
		fmt.Fprintf(out, "  command: '%s' %s   (runs in the background; never blocks or changes %s)\n", bin, ag.marker(), ag.short)
		fmt.Fprintf(out, "  records: session id, folder name, tool name and a short label (file name or command's first word)\n")
		fmt.Fprintf(out, "           — never your prompts, commands, file contents or %s's replies.\n", ag.short)
	}
	if len(c.old) > 0 {
		fmt.Fprintf(out, "  backup:  %s\n", c.backup)
	}
	if note := ag.note(path); note != "" && !*remove {
		fmt.Fprintf(out, "  note:    %s\n", note)
	}
	if !*yes {
		fmt.Fprint(out, "Save these changes? [y/N] ")
		line, _ := bufio.NewReader(in).ReadString('\n')
		if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
			fmt.Fprintln(out, "Nothing changed.")
			return nil
		}
	}
	if err := c.apply(); err != nil {
		return err
	}
	if *remove {
		fmt.Fprintln(out, "Done. Trackside's hooks are gone.")
	} else {
		fmt.Fprintln(out, "Done. "+ag.after)
	}
	return nil
}

// hookChange is a planned change to an agent's settings file: Trackside's
// hooks put in, or taken out.
type hookChange struct {
	ag      hookAgent
	path    string
	remove  bool
	old     []byte   // the file as it is (nil: there isn't one yet)
	updated []byte   // the file as it will be
	events  []string // the events whose hooks change; none means nothing to do
	backup  string   // where the file as it is will be kept
}

// planHooks works out the change to an agent's settings file at path,
// without changing anything. A file Trackside can't read safely (not valid
// JSON, say) is an error, and is left alone.
func planHooks(ag hookAgent, path string, remove bool) (hookChange, error) {
	old, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return hookChange{}, err
	}
	c := hookChange{ag: ag, path: path, remove: remove, old: old, backup: backupPath(path)}
	if remove {
		c.updated, c.events, err = removeHooksFor(ag, old)
	} else {
		c.updated, c.events, err = addHooksFor(ag, old, installedBinary())
	}
	if err != nil {
		return hookChange{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// apply saves the change: when adding, first Trackside's own copy for the
// hooks to run; then a backup of the file as it was; then the file.
func (c hookChange) apply() error {
	if !c.remove {
		if err := installSelf(installedBinary()); err != nil {
			return err
		}
	}
	if len(c.old) > 0 {
		if err := os.WriteFile(c.backup, c.old, 0o600); err != nil {
			return err
		}
	}
	return writeAtomic(c.path, c.updated)
}

func backupPath(path string) string {
	return path + ".trackside-backup-" + time.Now().Format("20060102-150405")
}

// refreshHookCopy keeps the copy of Trackside that agents' hooks run up to
// date. When an agent's hooks are set up and this program is a newer build
// than the copy, it replaces the copy, so a rebuild reaches the hooks
// without running setup again. An older build never replaces a newer copy.
// It reports whether it replaced the copy.
func refreshHookCopy() (bool, error) {
	setUp := false
	for _, ag := range connectAgents {
		if ag.installed() {
			setUp = true
		}
	}
	if !setUp {
		return false, nil
	}
	dst := installedBinary()
	src, err := os.Executable()
	if err != nil {
		return false, err
	}
	if src, err = filepath.EvalSymlinks(src); err != nil || src == dst { // running the copy itself
		return false, err
	}
	si, err := os.Stat(src)
	if err != nil {
		return false, err
	}
	if di, err := os.Stat(dst); err == nil { // no copy at all: put one there
		if !si.ModTime().After(di.ModTime()) {
			return false, nil // the copy is as new
		}
		a, errA := os.ReadFile(src)
		b, errB := os.ReadFile(dst)
		if errA == nil && errB == nil && bytes.Equal(a, b) {
			return false, nil
		}
	}
	return true, installSelf(dst)
}

// installSelf copies this program to a fixed place for the hooks to run, so
// moving or renaming the folder Trackside was built in can't break them.
func installSelf(dst string) error {
	src, err := os.Executable()
	if err != nil {
		return err
	}
	if src, err = filepath.EvalSymlinks(src); err != nil {
		return err
	}
	if src == dst {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, data, 0o755); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

func writeAtomic(path string, data []byte) error {
	if real, err := filepath.EvalSymlinks(path); err == nil { // write through a symlinked settings file
		path = real
	}
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".trackside-tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// hookEntry is one matcher group holding Trackside's handler for an event.
// Every event runs in the background except SessionEnd: Claude Code may
// cancel background hooks while it exits, so that one runs in place — it
// only appends one line, well inside Claude's 1.5-second budget.
func hookEntry(bin, event string) map[string]any {
	h := map[string]any{"type": "command", "command": "'" + bin + "' " + hookMarker, "timeout": 10}
	if event == "SessionEnd" {
		h["timeout"] = 5
	} else {
		h["async"] = true
	}
	return map[string]any{"hooks": []any{h}}
}

func hookBlockFor(ag hookAgent, bin string) map[string]any {
	m := map[string]any{}
	for _, ev := range ag.events {
		m[ev] = []any{ag.entry(bin, ev)}
	}
	return m
}

// --- Editing settings JSON without disturbing it. Objects are handled as
// ordered key/value lists, values kept as written, so the only change is the
// one Trackside makes.

type kv struct {
	key string
	val json.RawMessage
}

func parseObject(data []byte) ([]kv, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, errors.New("not a JSON object")
	}
	var out []kv
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return nil, err
		}
		key, _ := t.(string)
		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return nil, err
		}
		out = append(out, kv{key, val})
	}
	return out, nil
}

func encodeObject(obj []kv) []byte {
	var b bytes.Buffer
	b.WriteString("{")
	for i, p := range obj {
		if i > 0 {
			b.WriteString(",")
		}
		k, _ := json.Marshal(p.key)
		b.WriteString("\n  ")
		b.Write(k)
		b.WriteString(": ")
		var ind bytes.Buffer
		if json.Indent(&ind, p.val, "  ", "  ") == nil {
			b.Write(ind.Bytes())
		} else {
			b.Write(p.val)
		}
	}
	b.WriteString("\n}\n")
	return b.Bytes()
}

func get(obj []kv, key string) (json.RawMessage, int) {
	for i, p := range obj {
		if p.key == key {
			return p.val, i
		}
	}
	return nil, -1
}

func set(obj []kv, key string, val json.RawMessage) []kv {
	if _, i := get(obj, key); i >= 0 {
		obj[i].val = val
		return obj
	}
	return append(obj, kv{key, val})
}

// isOurs reports whether a hook command runs Trackside's Claude Code adapter.
func isOurs(cmd []byte) bool { return isOursFor(claudeAgent, cmd) }

// isOursFor reports whether a hook command runs Trackside's adapter for this
// agent — both the trackside binary and "hook <agent>", so another tool's
// hook can't match.
func isOursFor(ag hookAgent, cmd []byte) bool {
	return bytes.Contains(cmd, []byte(ag.marker())) && bytes.Contains(cmd, []byte("trackside"))
}

// withoutOurs returns a matcher group with Trackside's handlers taken out,
// and whether anything is left in it. Other handlers in the same group stay.
func withoutOurs(ag hookAgent, group json.RawMessage) (json.RawMessage, bool, bool) {
	var g map[string]any
	if json.Unmarshal(group, &g) != nil {
		return group, true, false
	}
	hs, _ := g["hooks"].([]any)
	var keep []any
	for _, h := range hs {
		m, _ := h.(map[string]any)
		cmd, _ := m["command"].(string)
		if !isOursFor(ag, []byte(cmd)) {
			keep = append(keep, h)
		}
	}
	if len(keep) == len(hs) {
		return group, true, false
	}
	if len(keep) == 0 {
		return nil, false, true
	}
	g["hooks"] = keep
	b, _ := json.Marshal(g)
	return b, true, true
}

// addHooks adds Trackside's Claude Code hooks (see addHooksFor).
func addHooks(data []byte, bin string) ([]byte, []string, error) {
	return addHooksFor(claudeAgent, data, bin)
}

// addHooksFor returns the settings with Trackside's hook added to each event
// that doesn't have it yet, and which events changed. An entry that's already
// there is left exactly as it is (Codex trusts hooks by their exact text).
func addHooksFor(ag hookAgent, data []byte, bin string) ([]byte, []string, error) {
	root, err := parseObject(data)
	if err != nil {
		return nil, nil, err
	}
	hooksRaw, _ := get(root, "hooks")
	hooks, err := parseObject(hooksRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("hooks: %w", err)
	}
	var changed []string
	for _, ev := range ag.events {
		var groups []json.RawMessage
		if raw, _ := get(hooks, ev); raw != nil {
			if err := json.Unmarshal(raw, &groups); err != nil {
				return nil, nil, fmt.Errorf("hooks.%s: %w", ev, err)
			}
		}
		found := false
		for _, g := range groups {
			found = found || isOursFor(ag, g)
		}
		if found {
			continue
		}
		entry, _ := json.Marshal(ag.entry(bin, ev))
		groups = append(groups, entry)
		arr, _ := json.Marshal(groups)
		hooks = set(hooks, ev, arr)
		changed = append(changed, ev)
	}
	if len(changed) == 0 {
		return data, nil, nil
	}
	root = set(root, "hooks", encodeObject(hooks))
	return encodeObject(root), changed, nil
}

// removeHooks takes out Trackside's Claude Code hooks (see removeHooksFor).
func removeHooks(data []byte) ([]byte, []string, error) { return removeHooksFor(claudeAgent, data) }

// removeHooksFor takes out every hook entry that runs Trackside's adapter for
// this agent, dropping events and the hooks setting itself only if Trackside
// was all they held.
func removeHooksFor(ag hookAgent, data []byte) ([]byte, []string, error) {
	root, err := parseObject(data)
	if err != nil {
		return nil, nil, err
	}
	hooksRaw, hi := get(root, "hooks")
	if hi < 0 {
		return data, nil, nil
	}
	hooks, err := parseObject(hooksRaw)
	if err != nil {
		return nil, nil, fmt.Errorf("hooks: %w", err)
	}
	var changed []string
	var kept []kv
	for _, p := range hooks {
		var groups, keep []json.RawMessage
		if json.Unmarshal(p.val, &groups) != nil {
			kept = append(kept, p)
			continue
		}
		touched := false
		for _, g := range groups {
			rest, left, changedGroup := withoutOurs(ag, g)
			touched = touched || changedGroup
			if left {
				keep = append(keep, rest)
			}
		}
		if touched {
			changed = append(changed, p.key)
		}
		if len(keep) > 0 {
			arr, _ := json.Marshal(keep)
			kept = append(kept, kv{p.key, arr})
		}
	}
	if len(changed) == 0 {
		return data, nil, nil
	}
	if len(kept) == 0 {
		root = append(root[:hi], root[hi+1:]...)
	} else {
		root[hi].val = encodeObject(kept)
	}
	return encodeObject(root), changed, nil
}

// hooksInstalled reports whether the user's Claude Code settings already
// run Trackside (for the Connect screen).
func hooksInstalled() bool { return claudeAgent.installed() }

// installed reports whether the agent's user-wide settings file names
// Trackside's hooks. (For Codex that doesn't mean they're trusted yet.)
func (ag hookAgent) installed() bool {
	home, _ := os.UserHomeDir()
	b, err := os.ReadFile(ag.userFile(home))
	return err == nil && isOursFor(ag, b)
}

// note is anything worth knowing before saving: so far only Codex's warning
// about hooks defined in two formats in one folder.
func (ag hookAgent) note(path string) string {
	if ag.name != "codex" {
		return ""
	}
	return codexTOMLNote(filepath.Join(filepath.Dir(path), "config.toml"))
}
