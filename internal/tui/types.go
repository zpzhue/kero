package tui

import (
	"time"

	"kero/internal/agent"
	"kero/internal/modelinfo"
	"kero/internal/session"
)

type entryKind int

const (
	entryUser entryKind = iota
	entryAssistant
	entryTool
	entrySystem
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

	cacheKey   string
	cacheWidth int
	cache      string
}

type deltaMsg string

type assistantDoneMsg struct{}

type toolStartMsg agent.Event

type toolOutputMsg string

type toolResultMsg agent.Event

type noticeMsg string

type commandsMsg []string

type turnDoneMsg struct{ err error }

type modelUpdateMsg struct{}
type turnLimitsMsg modelinfo.Limits

type confirmRequestMsg struct {
	prompt string
	reply  chan bool
}

type renderTickMsg time.Time

// sessionPicker lists sessions for /sessions.
type sessionPicker struct {
	items  []session.Summary
	cursor int
	offset int
}
