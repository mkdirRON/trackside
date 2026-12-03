# Security

Trackside edits AI agents' settings (to add its hooks), runs agents of its
own, and answers their permission prompts. If you find a way it could run
something without the person's say-so, record more than labels, or be
reached by another user on the same machine, please report it privately.

## Reporting a problem

Use GitHub's private vulnerability reporting: open the repository's
**Security** tab and choose **Report a vulnerability**. Please don't open a
public issue for a security problem.

## What's in scope

- The hook commands Trackside adds, and the settings files it edits.
- The crew: its permission handling, its worktrees, and the local socket the
  Conductor uses (`~/.trackside/crew-<pid>.sock`).
- What reaches `~/.trackside/events.jsonl` and `~/.trackside/live-<pid>.json`.
