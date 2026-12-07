package main

import (
	"context"
	"os/exec"
)

// Every program Mirror starts goes through these two helpers.
//
// Why: mirrord.exe is a Windows GUI program with no console of its own. When such a program starts a
// console program (tailscale, schtasks, taskkill, powershell...) without the "no window" flag, Windows opens a
// brand-new console window for it, which flashes on screen and disappears. Mirror did this every few minutes
// for the Tailscale checks. Using only these helpers makes that impossible, and TestNoDirectExec fails the
// build if anyone starts a program any other way.

// quietCommand is exec.Command with no window.
func quietCommand(name string, args ...string) *exec.Cmd {
	c := exec.Command(name, args...)
	prepProc(c)
	return c
}

// quietCommandContext is exec.CommandContext with no window.
func quietCommandContext(ctx context.Context, name string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, name, args...)
	prepProc(c)
	return c
}
