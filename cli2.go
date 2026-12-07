package main

import (
	"crypto/rand"
	"fmt"
	"log"
	"os"
)

const passAlphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func randomPasscode(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	out := make([]byte, n)
	for i := range b {
		out[i] = passAlphabet[int(b[i])%len(passAlphabet)]
	}
	return string(out[:4]) + "-" + string(out[4:8]) + "-" + string(out[8:])
}

// mirror set-passcode [--if-unset] [--file F] [value]: sets (or generates) the dashboard passcode.
func cmdSetPasscode() {
	ifUnset := takeBool("--if-unset")
	file := takeFlag("--file")
	c, err := loadConfig()
	if err != nil {
		log.Fatal("not set up yet: run mirror init")
	}
	if ifUnset && c.PassHash != "" {
		fmt.Println("kept")
		return
	}
	pass := ""
	if len(os.Args) > 2 {
		pass = os.Args[2]
	}
	if len(pass) < 6 {
		pass = randomPasscode(12)
	}
	salt := newToken(16)
	c.PassSalt, c.PassHash = salt, hashPass(pass, salt)
	if err := saveConfig(c); err != nil {
		log.Fatal(err)
	}
	if file != "" {
		_ = os.WriteFile(file, []byte(pass+"\n"), 0o600)
		fmt.Println("set")
		return
	}
	fmt.Println(pass)
}

func cmdConnectorToken() {
	c, err := loadConfig()
	if err != nil {
		log.Fatal("not set up yet")
	}
	fmt.Println(c.Token)
}
