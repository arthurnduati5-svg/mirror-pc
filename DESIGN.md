# Mirror — let web AIs work on your real Windows PC, safely

**One line:** a small program you install once. After that, ChatGPT, Claude (and DeepSeek through a built-in runner) can read files, edit files and run PowerShell *on your real machine*, only while you have a task open, inside zones you control. You get a "ding" only for the few things that really matter.

## 1. Key decision: a bridge, not a copy

A literal copy ("mirror") of the PC would be a second machine that drifts out of date and could not test your real setup. Instead Mirror is a **live bridge to the real machine**. The AI's actions land on your real files and your real PowerShell, so "it works on the mirror" means "it works on my PC". Safety comes from *zones, tasks, backups and approvals*, not from copying.

```
 ChatGPT / Claude (cloud)                      YOUR PC
 ───────────────────────                ─────────────────────────────────────────────
   custom connector  ──HTTPS──►  tunnel ──►  :7777  PUBLIC API (secret URL, MCP + REST)
                                              │         │
   DeepSeek / any OpenAI-compatible           ▼         ▼
   model ──► `mirror chat` ───────────►  Policy engine ─ zones, task scope, command classifier
                                              │
                                    Tasks (leases) ─ Approvals ─► ding + toast + phone push
                                              │
                          Tools: files · PowerShell · undo      Backups (copy-before-write)
                                              │
                                   Audit log (hash-chained)
                                              ▲
   You ───────────────────────────►  :7778  DASHBOARD (localhost only, never tunneled)
```

Two listeners on purpose: the public one is exposed through the tunnel; the dashboard/approval one is bound to `127.0.0.1` and is never tunneled.

## 2. Goals / non-goals / anti-goals

**Goals**
- Install once, runs at logon, restarts itself, no daily babysitting.
- AI gets *real* access (real files, real PowerShell, real results) so it stops saying "I can't access your machine".
- Works with ChatGPT and Claude custom connectors; works with DeepSeek and any OpenAI-compatible model through `mirror chat`.
- Approval only at crucial moments; one approval covers a whole task, not each command.
- Everything the AI does is undoable (files) and auditable (all).

**Non-goals (v1)**
- No full-desktop video/mouse control (the Claude desktop app already has computer use).
- No multi-user or cloud-hosted service. Everything stays on your PC.
- Not a malware sandbox. See §6 for the honest limits.

**Anti-goals (would make it a failure even if it "works")**
- The AI watching your files or the machine when no task is open. Mirror has **no file watchers, no polling, no screenshots**. Nothing runs between calls.
- A "gate blocked" experience. Refusals are written as instructions the AI can act on ("call start_task with folders X"), and read-only work starts instantly.
- The AI approving itself.

## 3. The core idea: Tasks (leases)

Every tool except `start_task` needs an **active task**: goal + folders + read-or-write + time limit. This is the "only when given a task" rule.

| Request | What happens |
|---|---|
| Read-only task on any non-secret folder | **Starts instantly, no ding** |
| Write task inside a `work` zone | **Starts instantly, no ding** (you pre-approved that zone by marking it work) |
| Write task in `prod` zone, or any folder you never listed | **Ding** → you approve once → AI works uninterrupted until the task ends |
| Write task touching `locked` (Windows, Program Files) or `secret` zones | **Refused**, no approval can override it |

Approvals never block the AI call: the AI is told "owner notified", can keep working on other things and polls `task_status` (long-poll). You can walk away; if you haven't answered after 5 minutes it dings again; after 30 minutes the request expires safely.

## 4. Zones (the "protected work" + dev/test/prod idea)

| Zone | AI can read | AI can write | Typical use |
|---|---|---|---|
| `secret` | no | no | `.ssh`, browser profiles, Mirror's own data, `.env`/key files (by name) |
| `locked` | yes | **never** | `C:\Windows`, `Program Files` |
| *(unlisted)* | yes | with a ding | everything else |
| `work` | yes | yes, automatically | your dev/test folders, `~\MirrorWork` by default |
| `prod` | yes | with a ding **every task**, plus snapshot | real production folders |

The longest matching path wins (so `System32\config` stays secret inside locked `C:\Windows`). Symlinks are resolved so a link cannot escape a zone.

## 5. Approvals: the ding

When an approval is needed, Mirror (a) plays a two-note system sound and shows a Windows toast with a **Review** button, (b) shows it on the dashboard (which also dings in-browser), and (c) optionally pushes to your phone via ntfy (vibrates, works when you're away from the PC). The link opens a page with **Approve / Deny** buttons. A one-time nonce is required, and approval is a POST, so a link-preview bot cannot approve by "visiting".

Per-command approvals exist only for dangerous commands inside an already-approved task (see classifier below).

**Trust mode** (dashboard): `cautious` (ask for every write task), `balanced` (default, table in §3), `hands-off` (also auto-approves *risky* commands inside approved tasks; *danger* and *blocked* never auto-approve).

## 6. Shell safety, honestly

PowerShell can do anything, so a text classifier cannot be a perfect sandbox. Mirror uses layers:

1. **File tools** are strict: they enforce zones and task scope exactly.
2. **Command classifier** → `block` / `ask` / `ok`:
   - *block*: encoded/obfuscated commands, download-and-execute, disabling Defender/firewall, disk format/bcdedit/shadow-copy deletion, credential dumping, touching Mirror itself or its ports, reading process command lines (snooping approval links).
   - *ask (danger)*: services, scheduled tasks, HKLM registry, new users, shutdown, elevation, installs via winget/choco/msiexec, uploading files.
   - *ask (risky, skipped in hands-off)*: recursive deletes, downloads to disk, HKCU registry, force-kill, `git push/reset --hard`.
   - *scope*: any absolute path in the command outside the task's folders is refused with a hint; `secret` paths always blocked.
   - Read-only tasks may only run an allowlist of read-only commands.
3. **Snapshot + undo**: before the first shell command in a write task, Mirror snapshots the task folders (size-capped). `undo_task` restores them. File-tool writes and deletes are backed up per file (deletes go to the backup area, not the void).
4. **Runs as you, not admin.** No elevation, ever.
5. **Audit log**: every call, hash-chained so tampering is detectable (`mirror` dashboard → Verify).

**Known limit (v1):** the AI's shell runs as your Windows user, so a determined, obfuscated command could in theory read Mirror's files. Mitigations: the admin token is stored only as a hash; approvals need a one-time nonce that is delivered out-of-band (toast/phone); loopback calls to Mirror's ports are blocked; `reset-admin` needs a real terminal. **v2 plan:** run AI shells under a separate low-privilege Windows account so this class of attack is impossible by OS permissions, and use Windows Sandbox for the dev tier.

## 7. Connecting each AI

| AI | How | Notes |
|---|---|---|
| **Claude** | Settings → Connectors → Add custom connector → paste URL | Remote MCP, Streamable HTTP. Anthropic's cloud calls your URL, so the tunnel is required. |
| **ChatGPT** | Settings → Connectors/Plugins → add custom MCP server → URL, auth "None" | Supports Streamable HTTP/SSE with OAuth or no auth. **Write-capable tools depend on your plan** (OpenAI has limited full write MCP to some plans), so check yours. |
| **DeepSeek** | `mirror chat --base https://api.deepseek.com --model <model>` with your API key | DeepSeek's web chat has no connector slot; its API supports OpenAI-style tool calling, so Mirror ships a tiny terminal runner. Works for any OpenAI-compatible API (Gemini compat endpoint, Ollama, etc.). |
| Anything else | REST: `POST /s/<token>/api/<tool>`, plus `/tools` (OpenAI function schema) and `/openapi.json` (Custom GPT Actions) | |

Authentication of the public URL: the connector URL contains a 256-bit secret (`/s/<token>/mcp`), because both ChatGPT and Claude accept "no auth" connectors. Rotate it any time from the dashboard (then re-paste the URL). Rate limiting and constant-time compare are applied. OAuth is a v2 item.

## 8. Tunnel (the part that needs to stay stable)

Cloud AIs must reach your PC, so Mirror manages an **outbound-only** tunnel (no router ports, no firewall changes):

- `quick` — Cloudflare quick tunnel, zero setup, **but the URL changes on restart** (you would have to re-paste it). Good for trying it out.
- `token` — Cloudflare named tunnel (stable hostname). **Recommended for "install once"**.
- `tailscale` — Tailscale Funnel (stable `*.ts.net` address, no domain needed).
- `external` — you run your own tunnel and set `public_url`.

If the URL ever changes, Mirror pushes a notification so a silent break never happens.

## 9. Reliability, backup, recovery

- Starts at logon via Task Scheduler (not admin), restarts itself on failure; tunnel supervised with back-off.
- State written atomically; config keeps rolling `.bak` copies.
- `Pause everything` in the dashboard ends every task instantly (resume when ready); the **Mirror - STOP** desktop shortcut kills the agent and its tunnel entirely.
- File undo per task; backups auto-purged after 14 days.
- `mirror backup` / `mirror restore` for Mirror's own config + state + audit.
- `mirror rotate-token`, `mirror reset-admin` for lost or leaked secrets.

## 10. Tools exposed to the AI

`start_task`, `task_status`, `end_task`, `undo_task`, `list_dir`, `read_file`, `search_files`, `write_file`, `edit_file`, `make_dir`, `delete_path`, `run_powershell`, `system_info`. Each carries read-only/destructive hints so clients can label them.

## 11. Decisions I made for you (change any of them)

| Decision | Why |
|---|---|
| Go, one `mirror.exe` + hidden `mirrord.exe` | Single file install, no runtime, easy to audit |
| Bridge to the real PC, not a copy | Real results, no drift |
| Secret-URL auth | Only thing both ChatGPT and Claude accept without OAuth |
| Task approval, not per-command | Your "approve once, stop managing" requirement |
| Sound + toast + optional phone push | Your ding/vibrate requirement |
| Default work zone `~\MirrorWork`; everything else needs one ding | Safe default that is still smooth |
| Default tunnel `quick`, recommend `token` | Works in 1 minute, upgrade for stability |
| Secret file names (`.env`, `*.pem`, `id_rsa*`, `*.kdbx`…) unreadable by default | Prevents leaking credentials to an AI provider |

## 12. Roadmap

v1.1 OAuth for the connector URL · v2 separate low-privilege account for AI shells · Windows Sandbox dev tier · signed installer / winget package · per-AI usage report · optional "approve from the AI chat" using a PIN you type on the phone.
