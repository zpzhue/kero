package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"kero/internal/provider"
)

func TestDelegateEditsTwoFilesWithoutGrantingShellOrTouchingParent(t *testing.T) {
	for _, mode := range []string{"lf", "crlf"} {
		t.Run(mode, func(t *testing.T) { testDelegateCheckout(t, mode == "crlf") })
	}
}

func testDelegateCheckout(t *testing.T, crlf bool) {
	checkoutBytes := func(text string) string {
		if crlf {
			return strings.ReplaceAll(text, "\n", "\r\n")
		}
		return text
	}
	parent := t.TempDir()
	dest := filepath.Join(t.TempDir(), "child")
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(parent, name), []byte(checkoutBytes(content)), 0600); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Dir = parent
		b, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git: %v: %s", err, b)
		}
		return string(b)
	}
	git("init", "-q")
	autocrlf := "false"
	if crlf {
		autocrlf = "true"
	}
	git("config", "core.autocrlf", autocrlf)
	for _, name := range []string{"a.txt", "b.txt", "protected.txt"} {
		write(name, "old\n")
	}
	git("add", ".")
	git("commit", "-qm", "base")
	write("protected.txt", "parent draft\n")
	git("add", "protected.txt")
	before := git("diff", "--cached")
	var n atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []provider.Message
			Tools    []provider.Tool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		for _, d := range req.Tools {
			if d.Function.Name == "run_command" || strings.HasPrefix(d.Function.Name, "delegate") {
				t.Errorf("advertised %s", d.Function.Name)
			}
		}
		var calls []map[string]any
		call := func(name, id, args string) {
			calls = append(calls, map[string]any{"index": len(calls), "id": id, "type": "function", "function": map[string]string{"name": name, "arguments": args}})
		}
		last := req.Messages[len(req.Messages)-1].Content
		switch n.Add(1) {
		case 1:
			call("run_command", "denied", `{"command":"echo not run"}`)
		case 2:
			if !strings.Contains(last, "not available") {
				t.Error("no denial for shell")
			}
			call("edit_file", "outside", `{"path":"protected.txt","old":"old","new":"bad"}`)
		case 3:
			if !strings.Contains(last, "outside the exact file grant") {
				t.Error("no denial for ungranted write")
			}
			call("read_file", "read-a", `{"path":"a.txt"}`)
			call("read_file", "read-b", `{"path":"b.txt"}`)
		case 4:
			call("multi_file_edit", "batch", `{"apply":true,"files":[{"path":"a.txt","edits":[{"old":"old","new":"new-a"}]},{"path":"b.txt","edits":[{"old":"old","new":"new-b"}]}]}`)
		default:
			if !strings.Contains(last, "Edit applied.") {
				t.Error("missing verified edit result")
			}
		}
		delta := map[string]any{"tool_calls": calls}
		finish := "tool_calls"
		if len(calls) == 0 {
			delta = map[string]any{"content": "Two files edited; no tests run."}
			finish = "stop"
		}
		data, _ := json.Marshal(map[string]any{"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", data)
	}))
	defer server.Close()
	configureHeadlessTest(t, server.URL)
	var out bytes.Buffer
	if err := runDelegate(context.Background(), []string{"--worktree", dest, "--allow", "a.txt", "--allow", "b.txt", "Edit both files"}, parent, &out); err != nil {
		t.Fatalf("%v: %s", err, &out)
	}
	if output := out.String(); !strings.Contains(output, "+new-a") || !strings.Contains(output, "+new-b") || !strings.Contains(output, "not merged") {
		t.Fatalf("missing review evidence: %s", output)
	}
	if git("diff", "--cached") != before || git("diff", "--name-only") != "" {
		t.Fatal("parent workspace or index changed")
	}
	for name, want := range map[string]string{"a.txt": "new-a\n", "b.txt": "new-b\n", "protected.txt": "old\n"} {
		b, err := os.ReadFile(filepath.Join(dest, name))
		if err != nil || string(b) != checkoutBytes(want) {
			t.Fatalf("%s: %q (%v)", name, b, err)
		}
	}
	ctx := context.Background()
	out.Reset()
	if err := runChanges(ctx, []string{"review", dest}, parent, &out); err != nil || !strings.Contains(out.String(), "+new-a") {
		t.Fatalf("review: %v, %s", err, &out)
	}
	write("a.txt", "a user edit after delegation\n")
	if err := runChanges(ctx, []string{"apply", dest}, parent, &out); err == nil {
		t.Fatal("overwrote user's intervening edit")
	}
	if got := git("diff", "--name-only"); got != "a.txt\n" {
		t.Fatalf("failed batch touched another file: %q", got)
	}
	write("a.txt", "old\n")
	write("scratch.txt", "keep untracked\n")
	out.Reset()
	if err := runChanges(ctx, []string{"apply", dest}, parent, &out); err != nil {
		t.Fatalf("apply: %v, %s", err, &out)
	}
	_, receipt, ok := strings.Cut(out.String(), "Undo session: ")
	if !ok {
		t.Fatal("missing undo receipt")
	}
	receipt = strings.TrimSpace(receipt)
	git("add", "b.txt")
	if err := runChanges(ctx, []string{"undo", receipt}, parent, &out); err == nil {
		t.Fatal("undo touched a staged target")
	}
	git("reset", "-q", "HEAD", "--", "b.txt")
	write("b.txt", "my later edit\n")
	if err := runChanges(ctx, []string{"undo", receipt}, parent, &out); err == nil {
		t.Fatal("undo overwrote later work")
	}
	b, err := os.ReadFile(filepath.Join(parent, "a.txt"))
	if err != nil || string(b) != checkoutBytes("new-a\n") {
		t.Fatal("conflicted undo was not all-preflight")
	}
	write("b.txt", "new-b\n")
	if err := runChanges(ctx, []string{"undo", receipt}, parent, &out); err != nil {
		t.Fatal(err)
	}
	if git("diff", "--cached") != before || git("diff", "--name-only") != "" || git("ls-files", "--others", "--exclude-standard") != "scratch.txt\n" {
		t.Fatal("application/undo changed the user's work")
	}
	if err := os.WriteFile(filepath.Join(dest, "a.txt"), []byte("edited after review"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := runChanges(ctx, []string{"apply", dest}, parent, &out); err == nil {
		t.Fatal("applied a moved review")
	}

}
