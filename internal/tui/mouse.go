package tui

import (
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

const (
	dragScrollInterval = 80 * time.Millisecond
	dragScrollLines    = 3
)

type dragScrollTickMsg struct{ generation uint64 }

func (m *Model) stopDrag() {
	m.dragging = false
	m.dragDirection = 0
	m.dragGeneration++
}

func (m *Model) dragTick() tea.Cmd {
	generation := m.dragGeneration
	return tea.Tick(dragScrollInterval, func(time.Time) tea.Msg {
		return dragScrollTickMsg{generation: generation}
	})
}

func (m *Model) scrollBy(lines int) {
	if lines < 0 {
		m.scroll.ScrollUp(-lines)
	} else {
		m.scroll.ScrollDown(lines)
	}
	m.follow = m.scroll.AtBottom()
}

func (m *Model) handleMouse(msg tea.MouseMsg) tea.Cmd {
	if msg.Action == tea.MouseActionRelease {
		m.stopDrag()
		return nil
	}
	if m.confirm != nil {
		if m.mouseEnabled && !msg.Shift && msg.Action == tea.MouseActionPress {
			delta := 0
			switch msg.Button {
			case tea.MouseButtonWheelUp:
				delta = -3
			case tea.MouseButtonWheelDown:
				delta = 3
			}
			if delta != 0 {
				if msg.Y >= 0 && msg.Y < m.scroll.Height {
					m.scrollBy(delta)
				} else {
					m.scrollApproval(delta)
				}
			}
		}
		return nil
	}
	if !m.mouseEnabled || m.picker != nil || msg.Shift {
		m.stopDrag()
		return nil
	}
	inside := msg.X >= 0 && msg.X < m.width && msg.Y >= 0 && msg.Y < min(m.scroll.Height, m.height)
	if msg.Action == tea.MouseActionPress {
		switch msg.Button {
		case tea.MouseButtonWheelUp:
			if inside {
				m.scrollBy(-3)
			}
		case tea.MouseButtonWheelDown:
			if inside {
				m.scrollBy(3)
			}
		case tea.MouseButtonLeft:
			m.stopDrag()
			m.dragging = inside
		}
		return nil
	}
	if msg.Action != tea.MouseActionMotion || !m.dragging {
		return nil
	}
	if msg.Button != tea.MouseButtonLeft {
		m.stopDrag()
		return nil
	}
	direction := 0
	if msg.X >= 0 && msg.X < m.width && msg.Y >= 0 && msg.Y < m.height {
		if msg.Y == 0 {
			direction = -1
		} else if msg.Y >= m.scroll.Height-1 {
			direction = 1
		}
	}
	if direction == m.dragDirection {
		return nil
	}
	m.dragGeneration++
	m.dragDirection = direction
	if direction == 0 {
		return nil
	}
	m.scrollBy(direction * dragScrollLines)
	return m.dragTick()
}
