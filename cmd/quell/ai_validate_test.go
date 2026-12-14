package main

import "testing"

func TestValidateAIQuell(t *testing.T) {
	got, err := validateAIQuell("```quell\nH 0\nCNOT 0 1\nMEASURE\n```")
	if err != nil || got != "H 0\nCNOT 0 1\nMEASURE\n" {
		t.Fatalf("fenced output: %q, %v", got, err)
	}
	if _, err := validateAIQuell("Here is the code:\nqc.h(0)\n"); err == nil {
		t.Fatal("prose / Python must be rejected")
	}
}
