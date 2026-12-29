# Changelog and lessons

## 0.7.4 (29 Dec 2026): clearer read-only command guidance
- The AI now gets concrete safe command examples, is directed to scoped file tools for file inspection, and is told not to retry refused commands with superficial rewrites. This targets the review's 73 failures in 211 `run_readonly_command` calls without changing the tool surface or safety rules.

## 0.7.3 (8 Dec 2026): updates wait until you stop working
- **No restart while you work:** the automatic install now also waits until there has been no key press or mouse movement for 10 minutes, on top of waiting for every AI task to finish. The Install now button still goes ahead at once.
- **The tool list is frozen:** tool names and their parameters are locked by a test (and the snapshot file is on the protected list), so the nightly improvement cannot change what ChatGPT or Claude have cached. No more "Refresh tools".
- **Nightly job:** runs at 10:00 now, reads the review from the full folder path, and the setup guide lists the GitHub app access it needs.

## 0.7.2 (8 Dec 2026): first real update, two fixes
- **Lesson from the first update (0.7.0 to 0.7.1):** the installer ran as the SYSTEM account, where the machine name Windows reports is `WORKGROUP`, so it tried to register the start-up tasks for `WORKGROUP\HP`, which does not exist, and stopped. The installer now tries the sign-in domain, then this PC's name, then the bare user name, and keeps the first one Windows can resolve.
- **Rollback fixed:** the 2-minute watchdog restarted Mirror while the old files were being copied back, so the copy failed. Rollback now switches the Mirror tasks off first, copies with retries, then switches them on.

## 0.7.1 (8 Dec 2026): first self-update
- Same program as 0.7.0. Published to prove the full path: signed release on GitHub, download, install when idle, self-check, and rollback if it fails.

## 0.7.0 (7 Dec 2026): daily signed updates, Live page upgrade, daily review file
- **Daily update at 4:30 am** (or when the PC wakes after missing it): downloads the latest signed release from your GitHub repository, installs it when nothing is running, rolls back by itself if the new version fails its self-check. Only builds signed with your key are accepted. Dashboard, Settings, Updates. See `07-Daily-updates.md`.
- **Live page:** a summary strip (AI sessions, commands, programs, memory), sorting programs by memory, name or copies, and a per-copy view with Stop for each copy.
- **Daily review file** (`MirrorWork\mirror-review.json`, hourly): privacy-safe counts, timings, generic failure reasons and hints, for the AI you connect to learn from.
- Tool calls now record how long they took.
- Release tooling: `scripts/release.py` (make a key, sign a bundle) and a GitHub release workflow.
- **Not tested on Windows yet:** the apply and rollback script. Watch the first update.

## 0.6.0 (7 Dec 2026): one link per AI, never locked out, checks itself
- **Health card and Repair:** Overview shows whether Mirror is running, the internet address answers, programs list quickly, and the start-up tasks are right. **Repair** publishes the address again and restarts the helper, and keeps all settings.
- **Installer self-check:** after installing, it runs those same checks and prints `[ok]` lines or exactly what is wrong and how to fix it.
- **Sign-in never dead-ends:** the sign-in page offers the passcode and **Sign in with a box on this PC**. No command line, no lockout. The box is owned by the protected service, so the AI cannot click it.
- **A link per AI app** (Connect): name it, give it an expiry (1 hour to 30 days, or none), copy it, remove it. Removing one link ends that app's running jobs and only that app loses access. The Live page and Activity show which link a job came through, and when an app connects or comes back.
- **Repeat approvals:** after you say Yes, the same app repeating the same job within the remember time (default 1 hour; Always ask, 15 min, 1 hour, 4 hours) starts without asking. Whole-PC access never repeats. Pause, Stop everything and removing a link forget them.
- **Clearer refusals to the AI:** when Mirror refuses something it says what to do instead, so the AI adapts rather than retrying.
- **Guides inside the installer:** a fresh copy lands in `Documents\Mirror PC` on every install.
- **Pause Mirror** Desktop shortcut. **Get started** checklist on Overview.
- **Lesson:** three guides (start here, update/reinstall, live control) had been emptied by an earlier edit and went unnoticed in the zip. They were rewritten, and the build now refuses to pack an empty guide.

## 0.5.5 (3 Dec 2026): stays connected through sleep and restart
- **Self-check:** every 30 seconds Mirror calls its own internet address from outside, the way an AI app does. Two misses in a row, or a wake-up from sleep/hibernate (it notices the clock jump), and it publishes the address again within seconds. Before, it only looked every 5 minutes, so Claude/ChatGPT saw 404/502 errors after the PC slept.
- **Watchdog:** Windows now starts Mirror at sign-in **and every 2 minutes if it is not running**. A crash, a stopped task or a restart is repaired by itself. No double copies (a copy already running is left alone).
- **Fixed a race:** an old "MirrorStandard" task from a previous install also started at sign-in and could grab Mirror's ports before the protected service. The installer now removes the task of the mode you are not using.

## 0.5.4 (2 Dec 2026): no more flashing windows
- **Fixed:** small black windows flashed on screen and vanished. Cause: Mirror's background program has no window of its own, and every time it ran a console program without the "hidden" flag (the Tailscale address checks every few minutes, three at a time), Windows opened a visible console for it. Every program Mirror starts now goes through one helper that hides the window.
- **Cannot return:** a build test fails if any code starts a program any other way.

## 0.5.3 (2 Dec 2026): tested end to end
Every dashboard page and button was exercised against the real server, in light and dark, on desktop and phone. Fixes found that way:
- **Phone layout:** the Jobs table and the timeline tabs on the Activity page ran off the screen. Jobs now stack as cards; tabs scroll.
- **Long folder paths** now wrap at the slashes instead of in the middle of a name.
- **Stop from the dashboard** now works on programs that refuse a polite close: you are the owner, so Stop escalates to a forced stop by itself. The AI still has to ask you first.
- **Stopping a group** (for example "chrome x8") no longer reports an error if one of the copies had already closed.
- **Timeline** now says "You stopped a program", "You stopped a command", "Started a whole-PC session" in plain words.
- Whole-PC drive list uses Windows' own drive list and never touches network drives.
- The AI's Start program action now appears in the timeline by name.

## 0.5.2 (2 Dec 2026)
- The real cause of the slow Programs list: Mirror asked Windows for its own parent process once per program, and each ask walks the whole process table, which took about 20 seconds on this PC. It is now looked up once. Listing programs is instant. (0.5.1's change to how the list is read stays, because `tasklist` is slow too.)

## 0.5.1 (2 Dec 2026)
- The Programs list on the Live page loaded in half a minute on this PC because Windows' `tasklist` was slow. Mirror now reads the process list directly from Windows, which is instant.

## 0.5.0 (2 Dec 2026): Live control
- **Live page** in the dashboard: the AI's open sessions (End), the commands it is running (Stop), and every program on the PC grouped by name with memory use (Stop, then Force stop). **Stop everything** turns AI access off and ends all running commands.
- **Whole-PC session.** The AI can ask for `paths: ["PC"]`. One box on the PC spells out exactly what it grants (all drives except Private folders, programs, commands that cannot be undone). Maximum 2 hours, always asks, whatever your folder levels are.
- **Three new tools** for the AI: `list_processes`, `stop_process`, `start_program`. Windows core programs and Mirror (and its internet link) can never be stopped, by the AI or from the dashboard. A hard stop asks you first unless you chose hands-off mode.
- **Fixed:** changing "Other folders" from Read only to Approval did not ask for a Yes on the PC, although it lets the AI change files. Any change that gives the AI more reach now asks.
- **Fixed:** the guard that keeps the AI away from Mirror also blocked ordinary commands that mentioned a folder called "Mirror PC" or "Mirror-PC" (it stopped a zip job). Now only running or stopping Mirror itself is blocked.

## 0.4.2 (2 Dec 2026)
- `read_file` returns the file in a field called `text`. ChatGPT reported empty reads while Mirror's log showed success; renaming the field fixed it (confirmed live).

## 0.4.1
- Limits of 0 or blank mean "use the default" (some AI apps send 0 for unset options). Before, a read limit of 0 returned nothing.
- Files saved by Windows PowerShell as UTF-16 are shown as text; a leading UTF-8 byte-order mark is removed.

## 0.4.0
- "Stop asking about this folder?" box after you approve a job.
- Fixed: the protected service rejected the permanent Tailscale address, so Mirror said "connected" but showed no link.
- Approval box now shows the goal, folders, access, time and reason on separate lines.
- Shorter wording in the health checks.

## 0.3.3
- Folders page rebuilt: click through the PC, one **Make Work** button per folder, quick access to Desktop, Documents, Downloads and drives. No typed paths.
- Settings: **Generate** button for the phone alert code.

## 0.3.2
- One clear status for the internet link: Online, Starting, Needs attention, Local only. Less text on every screen.

## 0.3.1
- Mirror follows a changed tunnel setting within seconds (before, it stayed on the old tunnel until restart).

## 0.3.0
- Full dashboard redesign: Overview, Folders, Activity, Connect, Settings. Light and dark, works on a phone.
- Passcode sign-in (no changing links), login rate limit, passcode change in Settings.
- Unlisted folders now need approval for reading as well as writing. Renamed "Other folders".
- Commands run as background jobs with `run_result`, so long commands no longer time out.
- Permanent Tailscale address support, keep-awake while jobs run.

## 0.2.x
- Installer: prebuilt programs inside the installer (no Go download), self-test fix (a pass was reported as a failure), install log, versioned file names.

## 0.1
- First version: zones, jobs, approvals, backups and undo, audit log, protected Guardian and Worker.

## Lessons worth remembering

- When something is slow, time each step before blaming the obvious one. The slow `tasklist` was only part of it.
- A safety rule that matches words instead of actions will block honest work. Test it with the names you really use.
- A permission change must be judged by what the AI can then do, not by an order of levels.

- A "connected" status is not proof of a working link. Check what the dashboard shows and test through the real AI app.
- Test with the real AI app, not only with local tests. The empty-read bug only showed up with ChatGPT.
- Keep each installer version in its own file name.
- Do not leave a secret link in screenshots or chats.
