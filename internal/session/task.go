package session

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"kero/internal/worktree"
	"slices"
)

// TaskState is separate from conversation messages. The model may propose
// steps, but only the runner records execution evidence and task lifecycle.
type TaskState struct {
	ID                string            `json:"id"`
	ParentID          string            `json:"parent_id,omitempty"`
	Goal              string            `json:"goal"`
	Protected         []string          `json:"protected_paths,omitempty"`
	Constraints       []string          `json:"constraints,omitempty"`
	Steps             []TaskStep        `json:"steps,omitempty"`
	Children          []ChildTask       `json:"children,omitempty"`
	Changes           []worktree.Change `json:"changes,omitempty"`
	ChangesIncomplete bool              `json:"changes_incomplete,omitempty"`
	Actions           []TaskAction      `json:"actions,omitempty"`
	Status            string            `json:"status"`
}

type TaskStep struct {
	Title string `json:"title"`
	State string `json:"state"`
}

type ChildTask struct {
	ID       string `json:"id"`
	ParentID string `json:"parent_id"`
	Purpose  string `json:"purpose"`
	Model    string `json:"model,omitempty"`
	Path     string `json:"path"`
	Question string `json:"question"`
	Status   string `json:"status"`
	Result   string `json:"result,omitempty"`
}

type TaskAction struct {
	Tool    string `json:"tool"`
	Target  string `json:"target"`
	Digest  string `json:"digest"`
	Outcome string `json:"outcome"`
}

func NewTask(goal string) (TaskState, error) {
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return TaskState{}, fmt.Errorf("assign task ID: %w", err)
	}
	return TaskState{ID: hex.EncodeToString(id[:]), Goal: goal, Status: "running"}, nil
}

func cloneTask(t TaskState) TaskState {
	t.Protected = slices.Clone(t.Protected)
	t.Constraints = slices.Clone(t.Constraints)
	t.Steps = slices.Clone(t.Steps)
	t.Actions = slices.Clone(t.Actions)
	t.Changes = slices.Clone(t.Changes)
	t.Children = slices.Clone(t.Children)
	return t
}

func (s *Session) Task() TaskState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneTask(s.task)
}

func (s *Session) SaveTask(t TaskState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return fmt.Errorf("task requires a saved conversation")
	}
	if err := s.checkWritable(); err != nil {
		return err
	}
	if err := s.writeEvent("task_state", t); err != nil {
		return err
	}
	s.task = cloneTask(t)
	return nil
}
