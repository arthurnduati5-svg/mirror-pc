# Mirror

Lets web AIs (Claude, ChatGPT, DeepSeek...) work on your real Windows PC: files, PowerShell, tests.
You approve the few important things with a Yes/No box and a ding; everything else runs by itself.

## Install
Open PowerShell, paste the one install command, press Enter. Click Yes on the Windows prompt.
It builds Mirror from source on your PC, tests it, installs it and starts it. No zip files, no clicking installers.

* Protected mode (default, needs the Windows prompt): a Guardian (administrator) holds every secret and every approval; a Worker (normal rights) does the work. The AI cannot approve itself.
* Standard mode (if you click No): same features, everything runs with your normal rights.

## Using it
* Claude: Settings > Connectors > Add custom connector > paste the connector line the installer printed.
* ChatGPT: Developer mode connector with the same line (read-only tools work on Plus), or a Custom GPT using `/openapi.json` and `/gpt-instructions`.
* DeepSeek and others: `mirror chat`.

Zones (secret, locked, ask, work, prod), backups, undo and the audit log are in the dashboard. See DESIGN.md.

## Remove
`powershell -File "C:\Program Files\Mirror\uninstall.ps1" -All` (as administrator)

## Developing
`go test -race ./...`, `python3 scripts/pack.py dist` builds the one-paste installer.
