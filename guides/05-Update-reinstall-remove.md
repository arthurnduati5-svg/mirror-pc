# Update, reinstall, remove

## Update or reinstall

1. Save the newer `install-mirror-vX.Y.Z.txt` to Downloads.
2. Open PowerShell and run (replace the version):

```
iex (Get-Content "$env:USERPROFILE\Downloads\install-mirror-v0.6.0.txt" -Raw)
```

3. Click Yes on the Windows prompt. The installer prints its version, repairs the start-up tasks, starts Mirror, then runs a **self-check** and prints `[ok]` for each thing that works, or exactly what is wrong. It ends with "All checks passed." and refreshes these guides in `Documents\Mirror PC`.

It keeps your passcode, folders, settings and AI links. The links do not change, so Claude and ChatGPT stay connected. Mirror restarts during the update, so wait for running jobs to finish first.

After an update, ChatGPT may keep showing the old tool list. Fix: ChatGPT, Settings, Plugins, Mirror PC, **Refresh tools**.

## Lost passcode

You do not need it. Open `http://127.0.0.1:7778`, press **Sign in with a box on this PC**, click Yes, then set a new passcode in Settings.

## Reset the AI link (if it leaked)

Dashboard, Settings, **Reset AI link** replaces the Main link. Links you created on the Connect page are removed one by one with **Remove**, and only that app loses access. After a reset, add the connector again in each AI app with the new link.

## Back up Mirror's settings

Dashboard, Settings, **Back up settings** downloads a copy of the configuration.

## Remove Mirror

Administrator PowerShell:

```
powershell -ExecutionPolicy Bypass -File "C:\Program Files\Mirror\uninstall.ps1"
```

Add `-All` to also delete Mirror's data (settings, backups, activity log). It removes the Desktop shortcuts too. Then remove the Mirror connector in each AI app. Tailscale and its Funnel are separate: run `tailscale funnel reset` if you want the public address closed.
