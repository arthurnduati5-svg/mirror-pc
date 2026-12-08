# Daily updates and daily improvement

Version 0.7.0. Mirror can fetch a new signed version every day at 4:30 am, install it when nothing is running, and put the old version back by itself if the new one fails its self-check.

## How an update travels

1. Improvements are written, tested (`go test -race`, `go vet` for Windows too) and committed to your GitHub repository.
2. Pushing a version tag (for example `v0.7.1`) starts the **release** workflow in that repository. It runs the tests again, builds the installer bundle, **signs it with your private update key** (stored as the repository secret `MIRROR_UPDATE_KEY`) and publishes a release with `mirror-bundle.zip` and `mirror-bundle.zip.sig`.
3. At 4:30 am your PC asks GitHub for the latest release. If the PC was asleep or off, it checks as soon as it is awake again. A version that is not newer, is a pre-release, or points anywhere except your repository is ignored.
4. The download is checked against the **public key you saved in the dashboard** (Settings, Updates). A build not signed with your key is refused and logged, whatever GitHub says.
5. If nothing is running (no open or waiting jobs) and nobody has touched the keyboard or mouse for 10 minutes, the apply script installs it: it first copies the current program files aside, runs the normal installer, then waits for Mirror's own self-check. If the new version does not pass, the saved files go back, Mirror restarts on the old version, and that version is not tried again. Activity says what happened.

An update never changes your folders, links, passcode or any access setting.

## One-time setup

1. Link GitHub to Claude (claude.ai, Settings) and tell Claude the repository name, for example `yourname/mirror-releases`.
2. Make the key: `python3 scripts/release.py --gen update.key`. It prints the **public key**. Keep `update.key` private; paste its contents into the repository secret `MIRROR_UPDATE_KEY`.
3. Dashboard, Settings, **Updates**: enter the repository and the public key, click Save, and click Yes in the box on your PC (changing where updates come from always asks).
4. Press **Check now**. The first time, press **Install now** yourself and watch it. When that has worked, turn **Install by itself** on (this also asks for a Yes). It is off until you do.

## The daily improvement loop

Mirror writes a privacy-safe summary of the last 24 hours to `MirrorWork\mirror-review.json` every hour: how often each tool was used, how many failed and why (generic reasons only), how long they took, approvals, which AI apps connected, health failures, update events, and a short list of hints. It contains no file names, folder paths, commands, goals or secrets.

Any AI you connect (ChatGPT with your Evolution core, Claude) can read that one file through Mirror, decide what to improve (messages, UI, speed, reliability), make the change in the repository, run the tests, and push a version tag. The PC then picks it up the next morning. The dashboard's Live page and Updates card show what is running and what is coming.

## What is checked and what is not (honest)

- Tested here: version comparison, signature checking (including a signature made by the Python release script), refusing foreign or tampered downloads, the daily schedule including catching up after sleep, install rules, rolled-back versions not retried, settings needing a Yes on the PC, the review file's privacy.
- **Not tested on Windows yet:** the apply script itself (installing as a one-off scheduled task, then rolling back). The first real update must be watched: **Install by itself** is off until you turn it on, so the first install is the one you start with **Install now**.
- The release workflow has not run on GitHub yet.
