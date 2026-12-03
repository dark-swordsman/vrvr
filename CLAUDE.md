@AGENTS.md

## Claude Code

- If `~/.claude-workspace/CLAUDE.md` exists, follow its User, Responses and Working rules sections here too: short replies, `pkexec` instead of `sudo`, and asking before root, bootloader or partition changes. Its task board, Layout and `.project.toml` rules belong to that workspace and don't apply to this repo.
- Review with a subagent before committing new features and notable bug fixes (anything major: proxy/SABR/token server behaviour, setup and repair, the update check, Windows paths, the scrubber). Spawn it with `model: "sonnet"`, give it the diff and what the change is meant to do, and ask for correctness bugs only. Fix what holds up, or say why not. Skip this for UI tweaks, docs and small fixes.
- Changes to this PC (installing a build with `setup`, units, files outside the repo) get a `CHANGELOGS/` entry in `~/.claude-workspace` as its CLAUDE.md describes. Releases get one too, with the `gh release delete` undo line.
- The Windows 10 test VM lives in `~/.claude-workspace/configs/win10-vrvr-vm/` (README has the test recipe). Run the app there like a user (`run-limited.ps1`), not over SSH, because admin SSH sessions are elevated.
