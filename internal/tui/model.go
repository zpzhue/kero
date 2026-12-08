// Package tui implements the interactive full-screen conversation UI.
package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"kero/internal/agent"
	"kero/internal/config"
	"kero/internal/modelinfo"
	"kero/internal/provider"
	"kero/internal/session"
	"kero/internal/terminal"
	"kero/internal/tools"
)

// Options supplies the initial conversation state.
type Options struct {
	Config        *config.Config
	Session       *session.Session
	Messages      []provider.Message
	Root          string
	Permission    string
	PlanLocked    bool
	ManualProfile string
	LastRequest   string
	LastReason    string
}

// Model is the Bubble Tea conversation model.
type Model struct {
	cfg                *config.Config
	sess               *session.Session
	root               string
	permission         string
	initialPermission  string
	planLocked         bool
	sessionPermissions map[string]string
	manualProfile      string
	lastRequest        string
	lastReason         string
	runner             *agent.Runner
	resolver           *modelinfo.Resolver
	updates            chan struct{}
	done               chan struct{}
	turnLimits         modelinfo.Limits
	turnLabel          string

	width  int
	height int
	input  textarea.Model
	scroll viewport.Model
	spin   spinner.Model
	send   func(tea.Msg)

	entries        []entry
	md             *glamour.TermRenderer
	mdWidth        int
	dirty          bool
	follow         bool
	lastAt         time.Time
	ticks          bool
	mouseEnabled   bool
	dragging       bool
	dragDirection  int
	dragGeneration uint64
	contextBytes   int
	git            gitStatus

	busy           bool
	expandTools    bool
	queued         []string
	turnStarted    time.Time
	cancel         context.CancelFunc
	confirm        *confirmRequest
	approvalGrants map[tools.ApprovalScope]struct{}
	picker         *sessionPicker
	slash          slashMenu
	pickerRows     int
	exitPhase      int
	exitGeneration uint64
	exitDeadline   time.Time
	exitNotice     string
}

type confirmRequest struct {
	prompt string
	reply  chan bool
	offset int
	choice approvalChoice
	scope  tools.ApprovalScope
}

// New builds the conversation model.
func New(opts Options) *Model {
	input := textarea.New()
	input.Prompt = "› "
	input.Placeholder = "Type a message, / for commands"
	input.ShowLineNumbers = false
	input.CharLimit = 0
	input.SetHeight(1)
	input.Focus()

	scroll := viewport.New(80, 20)
	scroll.SetContent("")
	spin := spinner.New()
	spin.Spinner = spinner.Spinner{Frames: []string{"✢", "✳", "✶", "✻", "✽", "·"}, FPS: time.Second / 8}

	m := &Model{
		cfg:                opts.Config,
		sess:               opts.Session,
		root:               opts.Root,
		permission:         opts.Permission,
		initialPermission:  opts.Permission,
		planLocked:         opts.PlanLocked,
		sessionPermissions: make(map[string]string),
		manualProfile:      opts.ManualProfile,
		lastRequest:        opts.LastRequest,
		lastReason:         opts.LastReason,
		input:              input,
		scroll:             scroll,
		mouseEnabled:       true,
		spin:               spin,
		entries:            historyEntries(opts.Messages),
		runner: &agent.Runner{
			Session:    opts.Session,
			Workspace:  new(tools.Workspace),
			TrackTask:  true,
			Root:       opts.Root,
			Permission: opts.Permission,
			Window:     0,
			Messages:   opts.Messages,
		},
	}
	m.updates = make(chan struct{}, 1)
	m.done = make(chan struct{})
	cachePath := ""
	if dir, err := os.UserCacheDir(); err == nil {
		cachePath = filepath.Join(dir, "kero", "models.json")
	}
	updates := m.updates
	m.resolver = modelinfo.NewResolver(modelinfo.Options{CachePath: cachePath, OnUpdate: func(string) {
		select {
		case updates <- struct{}{}:
		default:
		}
	}})
	m.dirty = true
	m.contextBytes = historySize(opts.Messages)
	m.follow = true
	if len(opts.Messages) > 0 {
		m.addSystem(m.recoveryText(opts.Messages))
	}
	return m
}

// Run starts the full-screen UI and blocks until the user exits.
func Run(opts Options) error {
	m := New(opts)
	p := newProgram(m)
	m.send = p.Send
	_, runErr := p.Run()
	close(m.done)
	var closeErr error
	if m.sess != nil {
		closeErr = m.sess.Close()
	}
	return errors.Join(runErr, closeErr)
}

func newProgram(m *Model, extra ...tea.ProgramOption) *tea.Program {
	options := []tea.ProgramOption{tea.WithAltScreen(), tea.WithReportFocus(), tea.WithMouseCellMotion()}
	return tea.NewProgram(m, append(options, extra...)...)
}

func (m *Model) Init() tea.Cmd {
	m.prefetchSelected()
	return tea.Batch(textarea.Blink, m.spin.Tick, readGitStatus(m.root), m.waitModelUpdate())
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case diffResultMsg:
		if msg.sessionID == m.sess.ID() {
			if msg.err != nil {
				m.addSystem("Cannot read diff: " + msg.err.Error())
			} else {
				m.entries = append(m.entries, entry{kind: entryGitDiff, text: msg.result})
				m.touch()
			}
		}
		return m, nil
	case exitTimerMsg:
		if msg.generation != m.exitGeneration || msg.phase != m.exitPhase {
			return m, nil
		}
		confirm := m.exitPhase == exitConfirming && m.exitBlockedReason() == ""
		m.resetExit()
		if confirm {
			return m, tea.Quit
		}
		return m, nil

	case modelUpdateMsg:
		return m, m.waitModelUpdate()

	case turnLimitsMsg:
		if m.busy {
			m.turnLimits = modelinfo.Limits(msg)
		}
		return m, nil

	case gitStatusMsg:
		m.git = gitStatus(msg)
		return m, tea.Tick(5*time.Second, func(time.Time) tea.Msg { return gitStatusTickMsg{} })

	case gitStatusTickMsg:
		return m, readGitStatus(m.root)

	case tea.WindowSizeMsg:
		m.stopDrag()
		m.width, m.height = msg.Width, msg.Height
		m.md, m.mdWidth = nil, 0
		m.invalidate()
		m.layout()
		m.dirty = true
		return m, nil

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spin, cmd = m.spin.Update(msg)
		if m.busy {
			cmds = append(cmds, cmd)
		}
		return m, tea.Batch(cmds...)

	case renderTickMsg:
		m.ticks = false
		m.dirty = true
		return m, nil

	case tea.MouseMsg:
		m.resetExit()
		return m, m.handleMouse(msg)

	case dragScrollTickMsg:
		if msg.generation != m.dragGeneration || !m.dragging || m.dragDirection == 0 {
			return m, nil
		}
		if m.confirm != nil || m.picker != nil {
			m.stopDrag()
			return m, nil
		}
		m.scrollBy(m.dragDirection * dragScrollLines)
		return m, m.dragTick()

	case tea.BlurMsg:
		m.resetExit()
		m.stopDrag()
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case deltaMsg:
		m.appendDelta(string(msg))
		if m.busy && !m.ticks {
			m.ticks = true
			cmds = append(cmds, tea.Tick(50*time.Millisecond, func(time.Time) tea.Msg { return renderTickMsg{} }))
		}
		return m, tea.Batch(cmds...)

	case assistantDoneMsg:
		m.finishAssistant()
		return m, nil

	case toolStartMsg:
		e := agent.Event(msg)
		m.entries = append(m.entries, entry{kind: entryTool, tool: e.Tool, command: e.Command, toolIndex: e.Index, toolCount: e.Count, running: true})
		m.touch()
		return m, nil

	case toolResultMsg:
		m.finishTool(agent.Event(msg))
		return m, nil

	case noticeMsg:
		m.addSystem(string(msg))
		return m, nil

	case toolOutputMsg:
		for i := len(m.entries) - 1; i >= 0; i-- {
			if m.entries[i].kind == entryTool && m.entries[i].running {
				if remaining := 64*1024 - len(m.entries[i].text); remaining > 0 {
					chunk := string(msg)
					m.entries[i].text += chunk[:min(len(chunk), remaining)]
				}
				m.entries[i].cacheKey = ""
				m.touch()
				break
			}
		}
		return m, nil

	case confirmRequestMsg:
		if _, ok := m.approvalGrants[msg.scope]; ok {
			msg.reply <- true
			return m, nil
		}
		m.stopDrag()
		m.confirm = &confirmRequest{prompt: msg.prompt, scope: msg.scope, reply: msg.reply}
		m.layout()
		return m, nil

	case turnDoneMsg:
		m.busy = false
		m.contextBytes = historySize(m.runner.Messages)
		m.turnStarted = time.Time{}
		m.cancel = nil
		switch {
		case msg.err == nil:
		case errorsIsCanceled(msg.err):
			m.addSystem("Reply cancelled.")
		case errors.Is(msg.err, context.DeadlineExceeded):
			m.addSystem("Model request timed out.")
		default:
			m.addSystem("Error: " + msg.err.Error())
		}
		m.touch()
		return m, m.drainQueue()
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.layout()
	return m, cmd
}

func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlD {
		return m, m.exitKey(time.Now())
	}
	m.resetExit()
	if msg.Type == tea.KeyEsc || msg.Type == tea.KeyCtrlC {
		m.stopDrag()
	}
	if m.confirm != nil {
		m.handleApprovalKey(msg)
		return m, nil
	}
	if m.picker != nil {
		return m.handlePickerKey(msg)
	}
	if m.handleSlashKey(msg) {
		return m, nil
	}

	switch msg.String() {
	case "ctrl+g":
		m.mouseEnabled = !m.mouseEnabled
		m.stopDrag()
		if m.mouseEnabled {
			return m, tea.EnableMouseCellMotion
		}
		return m, tea.DisableMouse
	case "esc":
		if m.busy {
			m.cancelTurn()
			return m, nil
		}
		m.input.Reset()
		m.layout()
		return m, nil
	case "ctrl+c":
		if m.busy {
			m.cancelTurn()
			m.queued = nil
			return m, nil
		}
		if m.input.Value() != "" {
			m.input.Reset()
			m.layout()
		}
		return m, nil
	case "enter":
		text := strings.TrimSpace(m.input.Value())
		if text == "" {
			return m, nil
		}
		m.input.Reset()
		m.layout()
		if m.busy {
			if isPermissionCommand(text) || text == "/task" {
				return m, m.submit(text)
			}
			m.queued = append(m.queued, text)
			return m, nil
		}
		return m, m.submit(text)
	case "alt+enter", "shift+enter", "ctrl+j":
		m.input.InsertString("\n")
		m.layout()
		return m, nil
	case "tab":
		m.complete()
		return m, nil
	case "ctrl+o":
		m.expandTools = !m.expandTools
		m.invalidate()
		m.touch()
		return m, nil
	case "pgup":
		m.follow = false
		m.scroll.PageUp()
		return m, nil
	case "pgdown":
		m.scroll.PageDown()
		m.follow = m.scroll.AtBottom()
		return m, nil
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.layout()
	return m, cmd
}

const (
	exitIdle = iota
	exitArmed
	exitConfirming
	exitRepeating
)

const exitWindow = 2 * time.Second
const exitRepeatGuard = 300 * time.Millisecond

func (m *Model) exitBlockedReason() string {
	switch {
	case m.confirm != nil:
		return "Resolve the approval prompt before exiting."
	case m.picker != nil:
		return "Close the session picker before exiting."
	case m.busy || len(m.queued) != 0:
		return "A task or queued message is active; finish or cancel it before exiting."
	case m.input.Value() != "":
		return "Draft preserved; send or clear it before exiting."
	default:
		return ""
	}
}

func (m *Model) resetExit() {
	if m.exitPhase == exitIdle && m.exitNotice == "" {
		return
	}
	m.exitGeneration++
	m.exitPhase = exitIdle
	m.exitDeadline = time.Time{}
	m.exitNotice = ""
}

func (m *Model) exitTimer(phase int, notice string, delay time.Duration) tea.Cmd {
	m.exitGeneration++
	m.exitPhase = phase
	m.exitNotice = notice
	generation := m.exitGeneration
	return tea.Tick(delay, func(time.Time) tea.Msg { return exitTimerMsg{generation: generation, phase: phase} })
}

func (m *Model) exitKey(now time.Time) tea.Cmd {
	if reason := m.exitBlockedReason(); reason != "" {
		return m.exitTimer(exitIdle, reason, exitWindow)
	}
	if m.exitPhase == exitConfirming || m.exitPhase == exitRepeating {
		return m.exitTimer(exitRepeating, "Repeated Ctrl+D detected; release the keys and try again.", exitRepeatGuard)
	}
	if m.exitPhase == exitArmed && now.Before(m.exitDeadline) {
		return m.exitTimer(exitConfirming, "Release Ctrl+D to exit.", exitRepeatGuard)
	}
	m.exitDeadline = now.Add(exitWindow)
	return m.exitTimer(exitArmed, "Press Ctrl+D again within 2 seconds to exit.", exitWindow)
}

func (m *Model) answerConfirm(ok bool) {
	req := m.confirm
	m.confirm = nil
	m.layout()
	req.reply <- ok
}

func (m *Model) cancelTurn() {
	if m.cancel != nil {
		m.cancel()
	}
	if m.confirm != nil {
		m.answerConfirm(false)
	}
}

// submit dispatches a command or starts a model turn.
func (m *Model) submit(text string) tea.Cmd {
	if strings.HasPrefix(text, "/") {
		return m.command(text)
	}
	return m.startTurn(text, false)
}

func (m *Model) startTurn(text string, resume bool) tea.Cmd {
	return m.startTurnKind(text, resume, nil)
}

func (m *Model) startTurnKind(text string, resume bool, delegation *agent.WriteDelegation) tea.Cmd {
	routingText := text
	if delegation != nil {
		routingText = delegation.Goal
	}
	if resume {
		routingText = m.sess.Task().Goal
	}
	decision, err := m.cfg.RouteProfile(routingText, m.manualProfile)
	if err != nil {
		m.addSystem(err.Error())
		return nil
	}
	client, err := agent.Client(decision.Profile)
	if err != nil {
		m.addSystem(err.Error())
		return nil
	}
	if err := m.sess.AppendEvent("model_selection", map[string]string{
		"profile": decision.Name,
		"model":   decision.Profile.Model,
		"reason":  decision.Reason,
	}); err != nil {
		m.addSystem(err.Error())
		return nil
	}
	m.runner.Client = client
	m.runner.ReviewProfile = nil
	if m.cfg.ReviewProfile != "" {
		if review, err := m.cfg.SelectProfile(m.cfg.ReviewProfile); err == nil {
			m.runner.ReviewProfile = &review
		}
	}
	m.runner.Profile = decision.Name
	m.runner.Window = decision.Profile.ContextTokens
	target, hasTarget := agent.Target(decision.Profile)
	m.turnLabel = decision.Name + " (" + decision.Profile.Model + ")"
	m.turnLimits = m.profileLimits(decision.Profile)
	resolver := m.resolver
	configured := decision.Profile.ContextTokens
	var resolved modelinfo.Limits
	resolvedOnce := false
	m.runner.Limits = func(ctx context.Context) modelinfo.Limits {
		if !resolvedOnce {
			resolved = modelinfo.Limits{Window: modelinfo.DefaultWindow, Source: "default"}
			if configured > 0 {
				resolved = modelinfo.Limits{Window: configured, Source: "config"}
			}
			if hasTarget {
				resolved = resolver.Resolve(ctx, target, configured, 2*time.Second)
			}
			resolvedOnce = true
			m.send(turnLimitsMsg(resolved))
		}
		return resolved
	}
	m.lastRequest = decision.Name + " (" + decision.Profile.Model + ")"
	m.lastReason = decision.Reason

	m.entries = append(m.entries, entry{kind: entryUser, text: text})
	ctx, cancel := context.WithCancel(context.Background())
	m.busy = true
	m.follow = true
	m.turnStarted = time.Now()
	m.cancel = cancel
	m.touch()

	runner := m.runner
	emit := func(ev agent.Event) {
		switch ev.Kind {
		case agent.EventRequestStart:
		case agent.EventDelta:
			m.send(deltaMsg(ev.Text))
		case agent.EventAssistantDone:
			m.send(assistantDoneMsg{})
		case agent.EventToolStart:
			m.send(toolStartMsg(ev))
		case agent.EventToolResult:
			m.send(toolResultMsg(ev))
		case agent.EventToolOutput:
			m.send(toolOutputMsg(ev.Text))
		case agent.EventNotice:
			m.send(noticeMsg(ev.Text))
		}
	}
	confirm := func(request tools.ApprovalRequest) bool {
		reply := make(chan bool, 1)
		m.send(confirmRequestMsg{prompt: request.Prompt, scope: request.Scope, reply: reply})
		select {
		case ok := <-reply:
			return ok
		case <-ctx.Done():
			return false
		}
	}
	go func() {
		var err error
		if delegation != nil {
			var report string
			report, err = runner.DelegateWrite(ctx, runner.Root, *delegation)
			if report != "" {
				m.send(noticeMsg(terminal.Safe(report)))
				err = errors.Join(err, runner.RecordWriteReview(report))
			}
		} else if resume {
			err = runner.Continue(ctx, emit, confirm)
		} else {
			err = runner.SendWithApproval(ctx, text, emit, confirm)
		}
		m.send(turnDoneMsg{err: err})
	}()
	return m.spin.Tick
}

// drainQueue submits queued messages until one starts a turn, opens a dialog,
// or returns a command (such as quit).
func (m *Model) drainQueue() tea.Cmd {
	for len(m.queued) > 0 {
		next := m.queued[0]
		m.queued = m.queued[1:]
		cmd := m.submit(next)
		if m.busy || m.picker != nil || m.confirm != nil || cmd != nil {
			return cmd
		}
	}
	return nil
}

func errorsIsCanceled(err error) bool {
	return errors.Is(err, context.Canceled)
}

// View renders the screen. It is called after every Update.
func (m *Model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	m.layout()

	activity := ""
	input := ""
	footer := ""
	if m.height >= 3 {
		footer = m.footerView()
	}
	if m.confirm != nil {
		input = m.confirmView()
	} else {
		input = m.inputView()
		activity = m.activityView()
	}
	used := lipgloss.Height(input) + lipgloss.Height(footer)
	if activity != "" {
		used += lipgloss.Height(activity)
	}
	menu := ""
	if m.picker == nil && m.confirm == nil {
		menu = m.slashMenuView(m.height - used - 1)
		if menu != "" {
			used += lipgloss.Height(menu)
		}
	}
	height := m.height - used
	if height < 1 {
		height = 1
	}
	if m.scroll.Width != m.width || m.scroll.Height != height {
		m.scroll.Width, m.scroll.Height = m.width, height
		m.dirty = true
	}

	var body string
	if m.picker != nil {
		body = m.pickerView(height)
	} else if len(m.entries) == 0 && !m.busy {
		body = m.welcomeView(height)
	} else {
		m.ensureRendered()
		body = m.scroll.View()
	}

	parts := []string{body}
	if activity != "" {
		parts = append(parts, activity)
	}
	if menu != "" {
		parts = append(parts, menu)
	}
	if input != "" {
		parts = append(parts, input)
	}
	if footer != "" {
		parts = append(parts, footer)
	}
	if m.confirm != nil {
		return fitLines(strings.Join(parts, "\n"), m.height)
	}
	return strings.Join(parts, "\n")
}

func (m *Model) layout() {
	if m.width <= 0 {
		return
	}
	m.slashSync()
	m.input.SetWidth(max(10, m.width-4))
	lines := 0
	probe := textarea.New()
	probe.Prompt = ""
	probe.ShowLineNumbers = false
	probe.CharLimit = 0
	probe.SetWidth(m.input.Width())
	for _, line := range strings.Split(m.input.Value(), "\n") {
		probe.SetValue(line)
		lines += probe.LineInfo().Height
		if lines >= 6 {
			break
		}
	}
	m.input.SetHeight(min(max(lines, 1), 6))
}

func (m *Model) complete() {
	value := m.input.Value()
	if strings.Contains(value, "\n") || !strings.HasPrefix(value, "/") || m.busy {
		return
	}
	for _, command := range tuiCommands() {
		if strings.HasPrefix(command, value) && command != value {
			m.input.SetValue(command)
			m.input.CursorEnd()
			return
		}
	}
}

func (m *Model) addSystem(text string) {
	m.entries = append(m.entries, entry{kind: entrySystem, text: text})
	m.touch()
}

func (m *Model) touch() {
	m.dirty = true
	m.lastAt = time.Time{}
}

func (m *Model) invalidate() {
	for i := range m.entries {
		m.entries[i].cacheWidth = 0
		m.entries[i].cacheKey = ""
	}
}

func (m *Model) ensureRendered() {
	if !m.dirty {
		return
	}
	if m.busy && time.Since(m.lastAt) < 40*time.Millisecond {
		return
	}
	m.dirty = false
	m.lastAt = time.Now()
	content := m.content()
	lines := 0
	if content != "" {
		lines = strings.Count(content, "\n") + 1
	}
	if lines > 0 && lines < m.scroll.Height {
		padding := m.scroll.Height - lines
		content = strings.Repeat("\n", max(0, padding-1)) + content + "\n"
	}
	content = " " + strings.ReplaceAll(content, "\n", "\n ")
	m.scroll.SetContent(content)
	if m.follow {
		m.scroll.GotoBottom()
	} else {
		m.scroll.SetYOffset(m.scroll.YOffset)
	}
}

// footerView renders model, conversation size, workspace, Git and permission.
func (m *Model) footerView() string {
	model := m.modelLabel()
	if model == "" {
		model = "unknown"
	}
	project := shortPath(strings.TrimRight(m.root, `/\`))
	if project == "" {
		project = m.root
	}
	projectStatus := toolStyle.Render(terminal.Safe(project))
	if m.git.available {
		projectStatus += "  " + dimStyle.Render("(Git: ") + diffAddStyle.Render(fmt.Sprintf("+%d", m.git.added)) + " " + diffDelStyle.Render(fmt.Sprintf("-%d", m.git.deleted)) + dimStyle.Render(")")
	}
	parts := []string{
		userStyle.Render(terminal.Safe(model)),
		accentStyle.Render(m.contextProgress()),
		projectStatus,
	}
	if m.mouseEnabled {
		parts = append(parts, dimStyle.Render("mouse on (Ctrl+G off)"))
	} else {
		parts = append(parts, dimStyle.Render("mouse off (Ctrl+G on)"))
	}
	parts = append(parts, permissionChip(m.permission))
	separator := dimStyle.Render(" | ")
	if m.width >= 4*len(parts)-3 && lipgloss.Width(strings.Join(parts, separator)) > m.width {
		remaining := m.width - 3*(len(parts)-1)
		for i := range parts {
			limit := remaining / (len(parts) - i)
			width := lipgloss.Width(parts[i])
			if width > limit {
				parts[i] = ansi.Truncate(parts[i], limit, "…")
				width = lipgloss.Width(parts[i])
			}
			remaining -= width
		}
	}
	return ansi.Truncate(strings.Join(parts, separator), m.width, "…")
}

func permissionChip(mode string) string {
	return lipgloss.NewStyle().Foreground(lipgloss.Color("201")).Bold(true).Render(terminal.Safe(mode))
}

// inputView draws the composer as a bordered box; the border accent reflects
// whether a turn is running.
func (m *Model) inputView() string {
	border := lipgloss.Color("240")
	if m.busy {
		border = lipgloss.Color("62")
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(border).
		Padding(0, 1).
		Width(max(10, m.width-4) + 2).
		Render(m.input.View())
}

// activityView shows the running turn and queued messages just above the composer.
func (m *Model) activityView() string {
	var lines []string
	if m.exitNotice != "" {
		lines = append(lines, dimStyle.Render(m.exitNotice))
	}
	if m.busy {
		elapsed := ""
		if !m.turnStarted.IsZero() {
			if d := time.Since(m.turnStarted); d >= time.Second {
				elapsed = " · " + d.Truncate(time.Second).String()
			}
		}
		lines = append(lines, accentStyle.Render(m.spin.View())+" "+textStyle.Render("Thinking…")+
			dimStyle.Render("  (esc to interrupt"+elapsed+")"))
	}
	const maxQueued = 3
	for i, q := range m.queued {
		if i == maxQueued {
			lines = append(lines, dimStyle.Render(fmt.Sprintf("… %d more queued", len(m.queued)-maxQueued)))
			break
		}
		lines = append(lines, dimStyle.Render("queued: ")+textStyle.Render(ansi.Truncate(terminal.Safe(q), max(10, m.width-12), "…")))
	}
	return strings.Join(lines, "\n")
}

func (m *Model) modelLabel() string {
	if m.busy && m.turnLabel != "" {
		return m.turnLabel
	}
	if m.manualProfile != "" {
		if profile, err := m.cfg.SelectProfile(m.manualProfile); err == nil {
			return m.manualProfile + " (" + profile.Model + ")"
		}
	}
	if profile, err := m.cfg.SelectProfile(""); err == nil {
		if m.cfg.DefaultProfile != "" {
			return m.cfg.DefaultProfile + " (" + profile.Model + ")"
		}
		return profile.Model
	}
	return m.cfg.Model
}

func shortPath(path string) string {
	if i := strings.LastIndexAny(path, `/\`); i >= 0 && i+1 < len(path) {
		return path[i+1:]
	}
	return path
}
