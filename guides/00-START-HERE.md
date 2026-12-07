# Mirror: start here

Mirror lets a web AI (Claude or ChatGPT today, others through a small runner) work on this PC: read and write files, run PowerShell, run tests. You stay in control through folder levels, a Yes/No box on the PC, backups with undo, and a tamper-evident activity log.

Version when this was written: **0.7.0** (7 December 2026). 

## The few things to know

| What | Where |
|---|---|
| Dashboard | `http://127.0.0.1:7778`. Desktop shortcut "Mirror dashboard" (also in the Start menu). Opens only on this PC. |
| Pause button | Desktop shortcut **Pause Mirror**: one click turns AI access off. Switch it on again from the dashboard. |
| Your AI links | Dashboard, **Connect**. The Main link, plus one link per AI app if you want (each can expire, each can be removed alone). A link contains a secret. Never post it in chats or screenshots. |
| Permanent address | `<your-pc>.<your-tailnet>.ts.net` (Tailscale Funnel). It does not change when Mirror or the PC restarts. |
| Program files | `C:\Program Files\Mirror` (also holds `uninstall.ps1`) |
| Mirror's private data | `C:\ProgramData\Mirror` (config, audit log, backups). Hidden from every AI. |
| Install log | `%USERPROFILE%\MirrorWork\mirror-install.log` |
| These guides | `Documents\Mirror PC`. Every install puts a fresh copy there. |

## Signing in to the dashboard

You can never get locked out. On the sign-in page either type your passcode, or press **Sign in with a box on this PC** and click **Yes** in the box that appears. The AI cannot click that box.

## Daily use

1. Leave the PC on and signed in. Mirror starts at sign-in and restarts itself if it stops (a check every 2 minutes), including after sleep, hibernate and restart.
2. Open a chat in Claude or ChatGPT, turn on **Mirror PC**, describe the job and name the folder.
3. If the folder is a **Work** folder, the job starts at once. If not, a Yes/No box appears on the PC. Click **Yes** to allow that job.
4. After Yes, a second box may ask "Stop asking about this folder?". **Yes** makes it a Work folder for good. **No** means only this time.
5. The same AI app repeating the same job within the **remember time** (default 1 hour, change it in Settings, Repeat approvals) starts without asking again. Whole-PC access always asks.
6. Watch a job, end it, or undo what it changed in the dashboard under **Activity**. **Live** shows what the AI is doing right now. **Stop everything** switches AI access off.
7. **Overview, Health** checks that Mirror is running, reachable from the internet, fast, and set to start by itself. **Repair** fixes the common problems in one click and keeps your settings.

For work across the whole PC (all drives, programs, settings) tell the AI: "Use Mirror PC, start a whole-PC task to <goal>". A box on the PC spells out what it grants. It lasts up to 2 hours and cannot be undone automatically.

## Folder levels

| Level | The AI may | Use it for |
|---|---|---|
| **Work** | read and change freely, with backups and undo | your projects |
| **Approval** | nothing until you say Yes (read or write) | the default for every folder you never listed |
| **Read free** | read freely, ask before changing | reference material |
| **Read only** | read, never change | system areas |
| **Production** | read freely, every change asks | anything live |
| **Private** | nothing, it is invisible | keys, browser profiles, Mirror's own data |

The deepest matching folder wins. Private always wins. Change levels in the dashboard under **Folders**.

## Who can do what

- The **AI** can only act inside a task you (or a Work folder) allowed. It can never click the Yes/No box.
- **You** change anything that gives the AI more access, and each such change needs a Yes on the PC. Narrowing access needs no confirmation.
- Mirror never changes its own safety settings.

## Where to go next

- `01-Troubleshooting.md` when something does not work.
- `02-Security-and-limits.md` for what is protected and what is not.
- `03-Architecture.md` for how it is built.
- `04-Changelog.md` for version history.
- `05-Update-reinstall-remove.md` for updating and uninstalling.
- `06-Live-control.md` for the Live page, whole-PC sessions and the process tools.
- `07-Daily-updates.md` for the 4:30 am update, rollback and the daily review file.
