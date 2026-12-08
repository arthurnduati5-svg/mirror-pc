//go:build !windows

package main

import "time"

// inputIdleFor: only Windows can tell; elsewhere the PC counts as not in use.
func inputIdleFor() (time.Duration, bool) { return 0, false }
