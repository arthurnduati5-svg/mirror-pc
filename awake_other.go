//go:build !windows

package main

func keepAwake(active func() bool, stop <-chan struct{}) { <-stop }
