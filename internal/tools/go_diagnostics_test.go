package tools

import (
	"strings"
	"testing"
)

func TestVerboseCommandCaptureKeepsFinalFailureEvidence(t *testing.T) {
	var w cappedWriter
	prefix := strings.Repeat("x", maxOutput+1024)
	_, _ = w.Write([]byte(prefix))
	_, _ = w.Write([]byte("\ninternal/example/test.go:42:9: undefined: thing\n--- FAIL: TestExample\n"))
	if w.buf.Len() != maxOutput || !w.truncated || !strings.Contains(string(w.tail), "undefined: thing") {
		t.Fatal("command lost its trailing evidence or exceeded the bounded prefix")
	}
	s := withGoDiagnostics("go test ./...", string(w.tail)+"\nError: exit status 1")
	summary := strings.SplitN(s, "Observed Go failure locations", 2)
	if len(summary) != 2 || !strings.Contains(summary[1], "test.go:42:9") || !strings.Contains(summary[1], "TestExample") {
		t.Fatalf("missing diagnostics: %s", s)
	}
}
