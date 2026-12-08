package tui

import (
	"time"

	"kero/internal/agent"
	"kero/internal/modelinfo"
	"kero/internal/session"
	"kero/internal/tools"
)

type entryKind int

const (
	entryUser entryKind = iota
	entryAssistant
	entryTool
	entrySystem
	entryGitDiff
)

// entry is one rendered conversation block.
type entry struct {
	kind      entryKind
	text      string
	tool      string
	command   string
	toolIndex int
	toolCount int
	running   bool
	streaming bool
	failed    bool
	duration  time.Duration
	outcome   tools.CommandOutcome

	cacheKey   string
	cacheWidth int
	cache      string
}

type diffResultMsg struct {
	sessionID, result string
	err               error
}

type deltaMsg string

type assistantDoneMsg struct{}

type toolStartMsg agent.Event

type toolOutputMsg string

type toolResultMsg agent.Event

type noticeMsg string

type turnDoneMsg struct{ err error }

type modelUpdateMsg struct{}
type turnLimitsMsg modelinfo.Limits

type confirmRequestMsg struct {
	prompt string
	scope  tools.ApprovalScope
	reply  chan bool
}

type renderTickMsg time.Time

type exitTimerMsg struct {
	generation uint64
	phase      int
}

// sessionPicker lists sessions for /sessions.
type sessionPicker struct {
	items  []session.Summary
	all    []session.Summary
	query  string
	cursor int
	offset int
}
