package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/tools"
	"kero/internal/worktree"
)

func taskCall(id, name, args string) map[string]any {
	return map[string]any{"index": 0, "id": id, "type": "function", "function": map[string]string{"name": name, "arguments": args}}
}

func TestTaskCancelsReopensAndContinuesWithoutReplay(t *testing.T) {
	useTempConfigHome(t)
	root := t.TempDir()
	const command = "echo once>> marker.txt"
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		var body struct {
			Messages []provider.Message `json:"messages"`
		}
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch requests {
		case 1:
			fmt.Fprint(w, encodeToolCalls(taskCall("plan", "update_task_plan", `{"constraints":["keep existing work"],"steps":[{"title":"write first file","state":"active"},{"title":"write second file","state":"pending"}]}`)))
		case 2:
			fmt.Fprint(w, encodeToolCalls(taskCall("first", "edit_file", `{"path":"first.txt","old":"","new":"first\n"}`)))
		case 3:
			fmt.Fprint(w, encodeToolCalls(runCommandCall(0, "initial", command)))
		case 4:
			if !strings.Contains(body.Messages[0].Content, "keep existing work") || !strings.Contains(body.Messages[0].Content, "write second file") {
				t.Error("saved task context missing on resume")
			}
			fmt.Fprint(w, encodeToolCalls(runCommandCall(0, "repeat", command)))
		case 5:
			last := body.Messages[len(body.Messages)-1]
			if !strings.Contains(last.Content, "instead of replaying") {
				t.Errorf("duplicate action result: %q", last.Content)
			}
			fmt.Fprint(w, encodeToolCalls(taskCall("second", "edit_file", `{"path":"second.txt","old":"","new":"second\n"}`)))
		default:
			fmt.Fprint(w, encodeStop("Finished the remaining edit."))
		}
	}))
	defer server.Close()
	open := func(id string) *Runner {
		s, msg, err := session.Open(id, root)
		if err != nil {
			t.Fatal(err)
		}
		return &Runner{Session: s, Messages: msg, Root: root, Permission: "auto", Client: provider.Client{Model: "test", BaseURL: server.URL}, TrackTask: true, Workspace: new(tools.Workspace)}
	}
	r := open("")
	id := r.Session.ID()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.SendWithApproval(ctx, "write two files", func(e Event) {
		if e.Kind == EventToolResult && e.Outcome.State == tools.CommandPassed {
			cancel()
		}
	}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
	if err := r.Session.Close(); err != nil {
		t.Fatal(err)
	}
	r = open(id)
	defer r.Session.Close()
	saved := r.Session.Task()
	if saved.Status != "interrupted" || len(saved.Steps) != 2 || len(saved.Actions) != 2 {
		t.Fatalf("incomplete saved state: %+v", saved)
	}
	if err := r.Continue(context.Background(), nil, nil); err != nil {
		t.Fatal(err)
	}
	finished := r.Session.Task()
	if finished.ID != saved.ID || finished.Status != "finished" || len(finished.Actions) != 3 {
		t.Fatalf("resume created a new task or lost actions: %+v", finished)
	}
	for name, want := range map[string]string{"first.txt": "first", "second.txt": "second", "marker.txt": "once"} {
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil || strings.TrimSpace(string(data)) != want {
			t.Fatalf("%s: got %q (%v)", name, data, err)
		}
	}
}

func TestRecordNativeChangesNeverIncludesFullBackupsInModelContext(t *testing.T) {
	task, err := session.NewTask("fixture")
	if err != nil {
		t.Fatal(err)
	}
	recordChange(&task, worktree.Change{Path: "a.go", Before: "private source before", After: "one"})
	recordChange(&task, worktree.Change{Path: "a.go", Before: "one", After: "two"})
	if len(task.Changes) != 1 || task.Changes[0].Before != "private source before" || task.Changes[0].After != "two" {
		t.Fatal("incorrect collapsed replacement")
	}
	if strings.Contains(taskContext(task), "private source") {
		t.Fatal("local backup added to provider request")
	}
	recordChange(&task, worktree.Change{Path: "a.go", Before: "changed between edits", After: "three"})
	if !task.ChangesIncomplete {
		t.Fatal("interleaved edit was not noted")
	}
}
