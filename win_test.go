package main

import "testing"

func TestWindowsPathTokens(t *testing.T) {
	cmd := `Get-Content C:\Users\me\.ssh\id_rsa; type %USERPROFILE%\.ssh\x; gc $env:USERPROFILE\.aws\credentials; ls ~/docs; iwr https://a.com/x`
	toks := pathTokens(cmd)
	want := []string{`C:\Users\me\.ssh\id_rsa`, `%USERPROFILE%\.ssh\x`, `$env:USERPROFILE\.aws\credentials`, `~/docs`}
	for _, w := range want {
		found := false
		for _, g := range toks {
			if g == w {
				found = true
			}
		}
		if !found {
			t.Errorf("missing token %q in %v", w, toks)
		}
	}
	for _, g := range toks {
		if len(g) > 4 && g[:4] == "p://" {
			t.Errorf("URL scheme mis-parsed as drive: %q", g)
		}
	}
}
