# Architecture

## Idea

Mirror is a live bridge to the real PC, not a copy of it. A copy would drift out of date and could not test your real setup. Safety comes from folder levels, jobs, backups and approvals instead.

```
ChatGPT / Claude (cloud)                           THIS PC
 custom connector --HTTPS--> Tailscale Funnel --> :7777 public AI interface (secret link)
                                                      |
                                              policy engine: levels, job scope, command checks
                                                      |
                                  Guardian (higher rights)   <--private channel-->   Worker (your rights)
                                  secrets, approvals, box on PC                      files, PowerShell, backups
                                                      |
                                              audit log (hash chain)

You --> http://127.0.0.1:7778 dashboard (this PC only; optional private tailnet-only copy on :8443)
```

## Parts

| Part | What it does |
|---|---|
| `mirror.exe` / `mirrord.exe` | One Go program (standard library only). `mirrord` runs hidden at sign-in. |
| Guardian | Scheduled task `MirrorGuardian`. Holds the config, secrets, approvals and audit log. Shows the Yes/No boxes. |
| Worker | Scheduled task `MirrorWorker`. Runs the AI's file and shell work. Also runs the tunnel loop. |
| Policy | Resolves a path to a level (deepest folder wins, Private wins always), decides if a job starts, asks, or is refused. |
| Jobs | A lease with goal, folders, read or write, minutes. Needed for every tool except starting one. |
| Background commands | A command waits up to 40 s, then returns `running` with a job id. The AI polls `run_result`. Jobs are killed on end or pause. |
| Backups | Per-file copies before write or delete, plus a folder snapshot before a write job's first shell command. |
| Audit | Append-only, hash-chained. Verified from the dashboard. |
| Dashboard | One embedded page (plain JavaScript, no outside files). Passcode sign-in, session cookie, rate-limited. |
| Tunnel | Modes: `tailscale` (current), `quick` (temporary Cloudflare address), `token` (named Cloudflare tunnel), `external`, `none`. Changing the mode takes effect within seconds. |

## Ports

| Port | Who can reach it |
|---|---|
| 7777 | Internet, but only with the secret link (through the Funnel) |
| 7778 | This PC only |
| 8443 | Your own Tailscale devices only, only if you enabled phone access |

## Tools the AI sees (19)

`start_task`, `start_readonly_task`, `task_status`, `end_task`, `undo_task`, `list_dir`, `read_file` (returns `text`), `search_files`, `write_file`, `edit_file`, `make_dir`, `delete_path`, `run_powershell`, `run_readonly_command`, `run_result`, `system_info`, `list_processes`, `stop_process`, `start_program`.

## Live control (0.5.0)

The Guardian asks the Worker for the list of running commands and programs, so the dashboard shows what is really running. Stopping a program uses the same protected list for the AI and for the owner. A whole-PC session is an ordinary task whose folders are every drive, flagged so the dashboard can show it. It always needs a Yes, is capped at 2 hours, and skips the folder snapshot (a whole drive cannot be copied), so commands in it cannot be undone. File-tool changes still have per-file backups.

## Folder levels in config

`secret`, `locked` (Read only), `gate` (Approval, the default for unlisted paths), `ask` (Read free), `work`, `prod`. Widening a level needs a Yes on the PC. The default level for unlisted folders is set in Folders under "Other folders".

## The "always allow" follow-up (0.4.0)

After you approve a job, if its folders are Approval or Read free, at least two levels below the drive, and not your home folder, a second box offers to make them Work folders. It is the same trusted box, so the AI cannot answer it. Each case has a test.

## Installer

One PowerShell command pastes a self-contained installer file. It embeds a zip with the source and prebuilt programs, runs a self-test, installs the scheduled tasks and shortcuts, creates the dashboard passcode once (shown once at the end of the first install), and starts Mirror. Each version has its own file name, `install-mirror-vX.Y.Z.txt`, so an old file is never run by mistake. Re-running it updates in place and keeps your settings.

## Tests

`go test -race ./...` covers policy, approvals, the Yes/No flows, the dashboard endpoints, background jobs, file reading, the tunnel loop, and the installer self-test. Windows builds are vetted with `GOOS=windows go vet`.

## Roadmap

Sign-in for the AI link beyond the secret URL (OAuth), a separate low-rights Windows account for AI shells, a signed installer or winget package, a usage report per AI app, and a Claude connector (needs a Claude account that can add custom connectors).
