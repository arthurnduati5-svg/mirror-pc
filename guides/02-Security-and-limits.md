# Security and limits

## What protects you

1. **Folder levels.** The AI can only touch folders you made Work, or ones you approve for a job. Private folders (SSH, cloud keys, browser profiles, Windows credentials, Mirror's own data) are invisible. System areas (Windows, Program Files) are read only.
2. **Jobs ("tasks").** Every action happens inside a job with a goal, folders, read or write, and a time limit. Nothing runs between jobs. Mirror has no file watchers and takes no screenshots.
3. **The box on the PC.** Approvals and any change that gives the AI more access appear as a Yes/No box owned by the protected service (the Guardian), which runs with higher rights than programs started by the AI. Windows stops lower-rights programs from clicking it, so the AI cannot approve itself.
4. **Protected mode.** The Guardian holds every secret and approval. The Worker does the work with your normal rights. They talk over a private loopback channel with a key only the Worker can read.
5. **Backups and undo.** Before a write job's first shell command Mirror snapshots the job folders. File writes and deletes are backed up per file. Undo from Activity. Backups are kept 14 days by default (Settings, Backups).
6. **Command checks.** Dangerous PowerShell is blocked or asks: encoded commands, download and run, disabling antivirus or the firewall, disk formatting, credential dumping, and touching Mirror itself.
7. **Activity log.** Every call is recorded in a hash chain. Dashboard, Activity, Verify log tells you if anything was altered.
8. **Links.** Each AI link contains a 256-bit secret. You can create one per AI app with an expiry and remove it alone. Removing a link ends that app's running jobs at once.
9. **Repeat approvals.** Only for the same app, the same folders and the same read or write level, for a limited time you set (or never). Whole-PC access and dangerous commands always ask.
10. **Secret link (Main).** The AI link contains a 256-bit secret. "Reset AI link" in Settings replaces it (then re-add the connector in each AI app).

## What is exposed to the internet

Only the AI interface on port 7777, through Tailscale Funnel at `<your-pc>.<your-tailnet>.ts.net`, and only for requests that carry the secret link. The dashboard (port 7778) is never put on the public internet. If you enable "Allow my phone", the dashboard is published on port 8443 **inside your own Tailscale network only**, so only your devices signed in to your tailnet can open it, and it still needs your passcode.

## Honest limits

- **A whole-PC session is the widest access Mirror gives.** The AI sees every drive except Private folders and can run programs. Commands cannot be undone automatically (a drive cannot be copied). It always asks first, lasts at most 2 hours, and you can end it from Live.
- **Programs Mirror will not stop:** Windows core programs, Mirror, Tailscale and Cloudflare (Mirror's internet link), and the security service. This holds for the AI and for the dashboard.

- **The AI's shell runs as you.** A determined, obfuscated command could try things a text check does not recognise. The checks are layers, not a sandbox. The planned fix is running AI shells under a separate low-rights Windows account.
- **Work folders are trusted.** In a Work folder the AI can change or delete files without asking. Backups and undo are the safety net, not a promise nothing can go wrong. Do not make your whole home folder or a whole drive a Work folder (Mirror will not offer it).
- **Anyone with the AI link can start jobs.** Starting a job outside a Work folder still needs your Yes, but inside a Work folder it does not. Keep the link private and reset it if it leaks.
- **Approving "always allow" is a permanent decision** for that folder until you remove it (Folders, Work folders, Remove).
- **Tailscale and ChatGPT are third parties.** Content the AI reads goes to the AI provider. Keep sensitive material in Private folders or outside Work folders.
- Not verified at the time of writing: phone access to the dashboard on port 8443, and the PC staying awake during long jobs (the code is in place and tested on the build machine, not watched live on this PC).

## If something looks wrong

1. Flip **AI access** off (Overview, top right). Running jobs stop at once.
2. Dashboard, Activity, check what ran.
3. Settings, **Reset AI link**, then change your passcode.
4. Undo any job from Activity.
