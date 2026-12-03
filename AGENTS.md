# AGENTS.md

Instructions for coding agents working in this repo. The README is for users; [CONTRIBUTING.md](CONTRIBUTING.md) covers building and testing, [docs/dev/architecture.md](docs/dev/architecture.md) how it works and the layout.

This repo is the source of truth. (Until December 2026 work happened in a private repo and was exported here for each release; that is over.) It uses SHA-256 git objects.

## Build, install, check

- Build: `./build.sh` puts `vrvr.exe` (Windows), `vrvr` (Linux) and the stub into `dist/`. The Linux window needs `gcc` and `webkit2gtk-4.1`; without them the build makes a browser-only app.
- Tests: `go test ./...`
- Install on a Linux dev PC: `./build.sh && dist/vrvr setup -yes` (close the installed app first).
- Checks: `python3 scripts/vrvr-check.py` (and `python3 scripts/vrvr-check.py sabr`).
- To look at the page without touching the real window: `dist/vrvr -browser -no-open -listen 127.0.0.1:9799`.
- `pkill -f vrvr` also matches the shell that runs it. Use a `'[v]rvr'` pattern and run pkill as its own command.

## Code rules

- Every new failure or warning log line (proxy, SABR worker, token server, app setup/update) gets an alert in `dash/alerts.go` in the same change. The alert needs a plain title and says what to do.
- Changes that affect users get the matching help page in `dash/help/` and the README updated in the same commit.
- New features and notable bug fixes get a second review for correctness before they're committed. UI tweaks, docs and small fixes don't need one.
- User-facing text (the page, alerts, help pages, README, release notes) describes effects generically: "noticeably less CPU at high resolutions", not "about 1.8 cores at 4K60". Numbers measured on one PC belong in developer docs and issues, with the setup they came from.
- Anything that could leak into a report goes through the scrubber in `dash/report.go` (`Scrub`, tested in `report_test.go`).

## Issues and public text

- Planned work lives in GitHub issues (labels: `enhancement`, `bug`, `testing`, `ui`, `linux`, `windows`, `priority: high`, `priority: low`). New ideas and deferred work become issues; a finished one is closed by its commit (`Fixes #N` is fine in the message) or with a comment.
- To pick what's next, start from `gh issue list`: `priority: high` first, then bugs, then the rest; `priority: low` is someday. No priority label means normal. Check whether an issue is already partly done before starting it.
- Everything public is generalized: issues, comments, commits, release notes, README, help pages and code comments. Leave out personal data (home paths, real names, user names, emails, hostnames, IPs, Steam/VRChat ids, tokens) and private context (who reported something, someone's PC or setup). Write "a tester on Windows" rather than naming them, and quote logs only after scrubbing them.

## Commits

- Commit as you go: one commit per finished piece of work, on `main`.
- Messages are one plain line that says what changed and why it matters to a user. Separate several items with `;`. Don't use conventional-commit prefixes (`feat:`, `fix:`) or a body unless one is really needed.
  - e.g. `Throttle: token challenges at most once a minute; SABR retries back off 0/5/10/20/30 s`
- Release commits start with the version: `0.1.0-alpha.5: CA bundle on Windows (fresh installs failed every lookup); token challenges at most once a minute`.
- Never commit `dist/`, built binaries, logs, cookies, or anything with personal data (home paths, real names, emails, hostnames, tokens).
- **Ask before every `git push` and every release.** Approval for one push doesn't cover the next.

## Releasing

Versions are `0.1.0-alpha.N` for now and are published as GitHub **pre-releases**. The app's update check lists every release, pre-releases included (`cmd/vrvr/updates.go`).

1. Bump `const version` in `cmd/vrvr/main.go`. `scripts/package-linux.sh` reads it from there.
2. `go test ./...`, and the checks for what changed since the last release ([CONTRIBUTING.md](CONTRIBUTING.md#checks-by-kind-of-change)). Build once from a clean checkout to catch uncommitted files: `git worktree add /tmp/vrvr-clean HEAD && (cd /tmp/vrvr-clean && ./build.sh && go test ./...); git worktree remove --force /tmp/vrvr-clean`.
3. Build the assets:
   ```sh
   ./build.sh && scripts/package-linux.sh
   (cd dist && rm -f vrvr-<old version>-* && sha256sum vrvr.exe > vrvr.exe.sha256)
   ```
4. Scan the tree for personal data before committing, e.g. `grep -rnI -E '/home/[a-z]' . --exclude-dir=.git` plus your own name, email and hostname.
5. Commit (`<version>: <summary>; <summary>`), `git tag v<version>`, and after approval `git push origin main v<version>`.
6. After approval:
   ```sh
   gh release create v<version> --prerelease \
     --title "VR Video Resolver <version> (alpha)" --notes-file <notes.md> \
     dist/vrvr.exe dist/vrvr.exe.sha256 \
     dist/vrvr-<version>-linux-x86_64.tar.gz dist/vrvr-<version>-linux-x86_64.tar.gz.sha256
   ```
   Undo: `gh release delete v<version>`.

Release notes follow the earlier ones (`gh release view v0.1.0-alpha.6`). Draft them from `git log v<previous>..main` and the issues closed since; there is no changelog file. Leave out internal commits (AGENTS.md, developer docs).

- Start with the alpha banner: **Alpha: an early test build.** Expect things to break, plus the Report a problem… / issue pointer.
- Then `### Fixed`, `### Changed` and `### Added` as needed. Each item says what the user saw and what happens now, not how the code changed.
- One line on what was tested (Linux daily use, the Windows 10 VM, in-game).
- `### Updating`: how to move from the previous version, and anything the app does at its first start.
- `### First install`: Windows and Linux, copied from the previous release unless something changed.
- End with `Checksums: the .sha256 files.`

Don't publish a release whose Windows changes haven't run on real Windows (a VM counts). If they haven't, say so in the notes.
