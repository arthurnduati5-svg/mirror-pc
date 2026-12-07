//go:build !windows

package main

import "time"

// osConfirm is only meaningful on Windows; elsewhere it reports "no answer".
func osConfirm(title, text string, timeout time.Duration) int { return -1 }
