package main

import (
	"os"
	"testing"
)

// Scripts and services often run with stdin from /dev/null, which is a character
// device. It must not count as a person at the terminal, or selfship uninstall reads
// its confirmation from that stdin instead of /dev/tty.
func TestDevNullIsNotATerminal(t *testing.T) {
	f, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if isTerminal(f) {
		t.Fatal("os.DevNull reported as a terminal")
	}
}

func TestPipeIsNotATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if isTerminal(r) {
		t.Fatal("a pipe reported as a terminal")
	}
}
