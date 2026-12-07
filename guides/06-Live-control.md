# Live control

Version 0.7.0. How you watch and control the PC while an AI works on it.

## The Live page

Open the dashboard and choose **Live**. It refreshes every few seconds.

| Section | Shows | You can |
|---|---|---|
| AI sessions | Each open job: goal, what it may do, time left, and which link it came in through. A **Whole PC** tag marks a whole-PC session. | **End** a session. Its running commands stop too. |
| Remembered Yes | Repeat jobs that start without asking, and for how long. Only shown when there are some. | **Forget all**. The AI asks again. |
| Commands | What the AI is running now, and the last few that finished. | **Stop** a command. |
| Summary | AI sessions, commands running, number of programs, memory in use. | Nothing to click. |
| Programs | Every program on the PC, grouped by name, with memory use. Sort by memory, name or copies. Click a name with ×N to see each copy. | **Stop** asks it to close. If it stays, the button becomes **Force stop** (unsaved work is lost). |

**Stop everything** (top right) turns AI access off, ends every session, stops every command and forgets remembered approvals. The Desktop shortcut **Pause Mirror** does the pausing part in one click. Turn **AI access** back on from Overview.

Programs marked with a lock (Windows core, Mirror and its internet link) have no Stop button. Tick **System** to see them.

## Whole-PC session

Ask the AI: "Use Mirror PC, start a whole-PC task to <what you want>".

- A box on the PC says **WHOLE-PC SESSION** and what it grants. Nothing starts until you click **Yes**. It is never remembered: it asks every time.
- It covers every drive, except Private folders and the secret file names (keys, passwords, browser profiles).
- It lasts at most 2 hours.
- Commands it runs cannot be undone automatically. File edits made with the file tools still have backups.
- Dangerous commands still ask separately. Folders set to Read only stay read only inside it.

## Tools the AI gets for programs

| Tool | Does | Notes |
|---|---|---|
| `list_processes` | Lists programs, biggest memory first | Any session. Can filter by name. |
| `stop_process` | Stops a program by number | Needs a write session. Polite close first. Protected programs are refused. |
| `start_program` | Opens a program, file or web page | Needs a write session. Only plain names, paths and http(s) links. |

Every stop is in Activity. A stop you do yourself from Live is recorded as done by you.

## What this does not do

- It cannot see or click your screen. Mirror takes no screenshots and does not control the mouse or keyboard.
- It cannot run as administrator. A program that runs as administrator cannot be stopped from here.
