package main

import "strings"

// Refusals tell the AI three things: what was refused, what to do instead, and whether the owner can change the answer.
// A bare "this cannot be approved" sent the AI in circles and sent you back to the keyboard.

// blockAdvice maps a block reason to what the AI can do instead. Every block rule must have an entry (see TestEveryBlockRuleHasAdvice).
var blockAdvice = []struct{ match, advice string }{
	{"Mirror cannot be", "Mirror looks after itself. If Mirror itself needs changing, ask the owner to do it in the Mirror dashboard on the PC. Work on folders or files that merely have Mirror in their name is fine."},
	{"encoded commands", "Write the command out in plain text instead of -EncodedCommand."},
	{"base64", "Write the command out in plain text; decode the data to a file first and read it."},
	{"download-and-run", "Download to a file inside a work folder (Invoke-WebRequest -Uri ... -OutFile ...), read what it contains, then run it as a separate step so the owner can see it."},
	{"antivirus", "Tell the owner what you need; changing antivirus settings is something only they can do in Windows Security."},
	{"firewall", "Tell the owner what you need; firewall changes are something only they can do in Windows Security."},
	{"disk-level", "Tell the owner what you need. Disk formatting, partitioning, boot and log wiping are never done through Mirror."},
	{"credential", "This is never possible through Mirror. Ask the owner for the specific value you need instead."},
	{"command lines", "Use list_processes: it shows each program's name, id and memory. For the full path of a program, ask the owner."},
	{"protected", "Secret and system folders are closed by design. Tell the owner you need something there and ask for a copy in a work folder."},
}

// refusal builds the message for a blocked command.
func refusal(reason string) string {
	adv := "Choose a different approach."
	low := strings.ToLower(reason)
	for _, a := range blockAdvice {
		if strings.Contains(low, strings.ToLower(a.match)) {
			adv = a.advice
			break
		}
	}
	return "not allowed: " + reason + ". Instead: " + adv + " The owner cannot approve this one."
}
