package main

import "testing"

func TestAnsweredYesDefaultsToYes(t *testing.T) {
	for _, in := range []string{"", "y", "Y", "yes", "YES"} {
		if !answeredYes(in) {
			t.Fatalf("%q should import", in)
		}
	}
	for _, in := range []string{"n", "N", "no", "NO"} {
		if answeredYes(in) {
			t.Fatalf("%q should skip import", in)
		}
	}
}
