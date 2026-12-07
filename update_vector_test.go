package main

import "testing"

// A signature made by scripts/release.py (Python, cryptography library) must verify in the PC's Go code.
func TestSignatureFromReleaseScript(t *testing.T) {
	const pub = "03a107bff3ce10be1d70dd18e74bc09967e4d6309ba50d5f1ddc8664125531b8"
	const sig = "1532044631ac8cf668c4c3922a21d313dbe8c82b65840126879cc3a5dee14c00991f7ea1c08df02fffc3905ac04c52642a083e216c2b9c1aadaccb0c294b4c02"
	if err := verifySig(pub, []byte("mirror release vector"), sig); err != nil {
		t.Fatal(err)
	}
	if verifySig(pub, []byte("mirror release vectoR"), sig) == nil {
		t.Fatal("a changed bundle must fail")
	}
}
