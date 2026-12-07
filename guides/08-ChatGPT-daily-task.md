# Daily improvement from your ChatGPT account

ChatGPT cannot be set up from outside your account, so you create one scheduled task there, once. After that it runs by itself every night.

## Before you start (once)
1. In ChatGPT: Settings, Apps (Plugins): connect **Mirror PC** (already done) and **GitHub**, and give GitHub access to your Mirror repository. Check it on GitHub: Settings, Applications, Installed GitHub Apps, ChatGPT Codex Connector, Configure: the Mirror repository must be in its repository list, or every write fails with HTTP 403 "Resource not accessible by integration". Also turn on "Automatically delete head branches" in the repository settings, because the GitHub connector can create branches but not delete them.
   Use the full path of your MirrorWork folder in step 1 below (written for Windows user HP).
2. In the GitHub repository: Settings, Branches, protect `main` so pull requests must pass the **ci** check. The ci check runs the full tests and refuses any change to protected files (security rules, approvals, sign-in, links, updates, the installer).
3. Put your private update key in the repository secret `MIRROR_UPDATE_KEY` (see `07-Daily-updates.md`).

## Create the task
ChatGPT, **Scheduled**, New task, every day at **03:00** (Nairobi time), and paste everything in the box below.

```
You improve the Mirror PC project a little every night. Work carefully; small, tested changes only.

1. Using Mirror PC, start a read-only task on the absolute folder C:\Users\HP\MirrorWork (use this path exactly; do not look up or search for the user folder) and read C:\Users\HP\MirrorWork\mirror-review.json. Then end the task.
   It lists how the system was used in the last 24 hours: failures and their generic reasons, slow tools, health problems, update events, and hints.
2. Choose at most TWO improvements that the review supports: clearer messages to the AI, a faster path, a reliability fix, a clearer dashboard page.
   If the review shows nothing worth changing, change nothing and say so.
3. Using GitHub, create a branch named daily/YYYY-MM-DD in the Mirror repository and make the change. Rules, no exceptions:
   - Never touch policy.go, paths.go, confirm_*.go, signin.go, links.go, update*.go, admin.go, admin2.go, server.go, config.go, hidden.go, anything in install/, scripts/ or .github/. The ci check will reject it anyway.
   - Never add, remove or rename a tool, and never change a tool's parameters or required fields. Connected AIs cache that list and the owner would have to refresh the connector by hand. You may improve a tool's description and what it does inside. The test TestToolSurfaceFrozen enforces this; never regenerate tools.golden.json yourself.
   - Never make anything easier for the AI to access, approve, bypass or delete. Never remove or weaken a test.
   - Add or update a test for every behaviour you change.
4. Open a pull request to main. Wait for the ci check. If it is red, fix it once; if still red, close the pull request and stop.
5. If ci is green: merge it, raise the version number in main.go by 0.0.1, add one line to guides/04-Changelog.md saying what got better, then push the tag vX.Y.Z (the same number). The release workflow signs and publishes it; the PC installs it at 04:30.
6. Reply with 3 lines: what you changed, why (which line of the review), and the version.
```

## If it stops
- Scheduled tasks that need an approval pause. Open Scheduled and approve once; Mirror's own Yes/No boxes on the PC are separate and still come from the PC.
- If Mirror PC is not available to scheduled tasks on your plan, open a normal chat once a day and paste the same text. Everything else is the same.
- The PC rolls back an update by itself if it fails its self-check, and a version that failed is not tried again.
