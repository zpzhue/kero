package main

import "testing"

func TestPlanCanResume(t *testing.T) {
	opts, err := parseStartupOptions([]string{"--plan", "--resume", "example"})
	if err != nil || !opts.plan || opts.resume != "example" {
		t.Fatalf("unexpected options: %+v, %v", opts, err)
	}
}
