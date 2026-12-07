# Troubleshooting

Start at the dashboard Overview. The top card says one of: **Ready**, **Starting**, **Waiting for you**, **Paused**, **Needs attention**, **Local only**. The **Health** card lists what is wrong.

## The AI says it cannot reach the PC

| Check | Fix |
|---|---|
| Overview says Starting | Wait a minute. After a restart the internet link takes a moment. |
| Overview says Needs attention with "Open Tailscale from the Start menu" | Open Tailscale and make sure it says connected. Mirror reconnects within 20 seconds. |
| "Sign in to Tailscale" | Sign in from the system tray icon. |
| "Turn on Funnel for this PC in Tailscale" | In the Tailscale admin page for your tailnet, enable HTTPS certificates and Funnel for this device. |
| Paused | Switch **AI access** back on (top right of Overview). |
| The PC is asleep or off | Wake it. Mirror keeps the PC awake while a job is running but cannot wake a sleeping PC. |
| The link in ChatGPT is old | Dashboard, Connect, Copy link, then remove and re-add the connector in ChatGPT (Plugins, Add, Add custom MCP server, authentication "No authentication"). If the name is taken, use another such as "Mirror PC". |

## The job is stuck "waiting for approval"

A Yes/No box is waiting on the PC. It is always on top, but check the taskbar. If it was missed, the AI can start the job again. Approvals expire after 30 minutes and a reminder rings after 5.

## A command takes a long time

Commands run as background jobs. After about 40 seconds the AI is told the job is still running and polls for the result with `run_result`. There is no hard timeout apart from the job limit (10 minutes by default, up to 1 hour). Pausing access or ending the task stops running jobs.

## ChatGPT asks permission for every tool call

That is ChatGPT's own setting, not Mirror's. In ChatGPT go to Settings, Plugins, Mirror PC and choose **Always allow**. Mirror's box on the PC is the real approval step.

## The AI says a file is empty or unreadable

Known cause fixed in 0.4.2: file contents are returned in a field called `text`. If you ever see this again, check `read_file` in the Activity log first (it shows whether Mirror read the file) and tell the AI to read the file with PowerShell `Get-Content` as a workaround.

## Wrong or lost dashboard passcode

Open `http://127.0.0.1:7778` and press **Sign in with a box on this PC**. A Yes/No box appears on the PC. Click **Yes**. Then set a new passcode in Settings if you want one. You never need a command line for this.

If you are on your phone, the box only works on the PC itself. Use your passcode, or sign in on the PC and use **Allow my phone** on the Connect page.

## Something is not working and I do not know what

Dashboard, Overview, **Health**. Anything red says what is wrong. Press **Repair**. It publishes the address again and restarts the helper, and keeps your settings. If Repair does not clear it, run the installer again: it repairs the start-up tasks and prints a self-check.

## Dashboard will not open

1. Open `http://127.0.0.1:7778`. It only works on the PC itself.
2. If the page says Mirror is not responding, wait: Mirror restarts by itself. If it stays down, sign out and in again, or reboot.
3. Still down: run the installer again (see `05-Update-reinstall-remove.md`). It keeps your settings.

## Useful facts when asking for help

- Version: shown at the bottom of the dashboard sidebar.
- Install log: `%USERPROFILE%\MirrorWork\mirror-install.log`.
- Activity log: dashboard, Activity, Timeline. "Verify log" confirms nothing was altered.

## Claude or ChatGPT says the connector failed (404, 502, "could not connect")
Mirror repairs itself within about 2 minutes of sign-in, wake-up or a crash (0.5.5). If it does not:
1. Check it is running: `Invoke-RestMethod http://127.0.0.1:7777/healthz` should print `ok`.
2. If not, start it: `Get-ScheduledTask Mirror* | Start-ScheduledTask`
3. 502 means Mirror was starting or the internet address was not published yet. 404 means the link in the AI app is old or wrong: open the Mirror dashboard (Desktop shortcut "Mirror dashboard"), go to Connect, copy the link again.
4. After an update, ChatGPT may keep the old tool list: Settings, Plugins, Mirror PC, Refresh tools.
5. Never run a bare `mirror ...` command from a terminal: another program on this PC uses that name.
