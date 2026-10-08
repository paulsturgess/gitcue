package ui

import (
	tea "github.com/charmbracelet/bubbletea"
)

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		m.clampCursor()
		m.ensureListVisible()
		m.ensureCommitVisible()
		m.ensureCommitFileVisible()
		return m, nil
	case tea.FocusMsg:
		if !m.committing {
			m.refreshTab()
		}
		return m, nil
	case tea.KeyMsg:
		if m.committing {
			return m.updateCommit(msg)
		}
		return m, m.handleKey(msg)
	case tea.MouseMsg:
		switch {
		case m.committing && (m.selecting || !m.inFilesPane(msg.X)):
			return m, m.handleCommitMouse(tea.MouseEvent(msg))
		case m.committing:
			if msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress {
				m.leaveCommit()
			}
			m.handleMouse(tea.MouseEvent(msg))
		case m.confirmQuit:
		case msg.Y < headerLines && msg.Button == tea.MouseButtonLeft && msg.Action == tea.MouseActionPress:
			if t, ok := m.tabAt(msg.X); ok {
				m.showTab(t)
			}
		case m.previewing:
			m.handlePreviewMouse(tea.MouseEvent(msg))
		default:
			m.handleMouse(tea.MouseEvent(msg))
		}
		return m, nil
	}
	if m.committing {
		return m.forwardToInput(msg)
	}
	return m, nil
}

func (m *Model) handleKey(msg tea.KeyMsg) tea.Cmd {
	m.msg = ""
	m.clearSelection()
	if m.confirmQuit {
		m.confirmQuit = false
		switch msg.String() {
		case "y", "ctrl+c":
			return tea.Quit
		case "c":
			return m.startCommit()
		}
		return nil // n, esc or anything else: stay
	}
	if m.previewing && m.handlePreviewKey(msg) {
		return nil
	}
	inDiff := m.focus == diffPane
	history := m.tab == historyTab
	switch msg.String() {
	case "ctrl+c":
		return tea.Quit
	case "q":
		if m.fullscreen {
			// Easy to hit by accident while reading a diff.
			m.setMsg("Leave full screen (f or esc) to quit, or press ctrl+c.")
			return nil
		}
		if m.hasDraft() {
			// Probably an accident: the draft would be lost.
			m.confirmQuit = true
			return nil
		}
		return tea.Quit
	case "1", "2", "3", "4":
		m.showTab(headerTab(msg.String()[0] - '1'))
	case "f":
		m.fullscreen = !m.fullscreen
		m.focus = diffPane
		m.clampCursor()
	case "[", "]":
		// Previous / next file, staying in the diff (and in full screen).
		d := 1
		if msg.String() == "[" {
			d = -1
		}
		switch {
		case history:
			m.selectCommitFile(m.commitFileSel + d)
		case len(m.files) > 0:
			m.selectEntry(min(max(m.sel+d, 0), len(m.files)-1))
		}
		m.focus = diffPane
	case "tab":
		m.focusStep(1, true)
	case "shift+tab":
		m.focusStep(-1, true)
	case "enter", "right", "l":
		m.focusStep(1, false)
	case "esc", "left", "h":
		m.focusStep(-1, false)
		m.fullscreen = false
	case "r":
		m.refreshTab()
		m.setMsg("Refreshed.")
	case "o":
		if history {
			m.setErrText("Previews are only available in Changes.")
			return nil
		}
		m.openPreview()
	case "w":
		m.toggleUncommitted()
	case "y":
		if !history {
			m.setErrText("Press 4 for History, then y copies the selected commit's SHA.")
			return nil
		}
		m.copyCommitHash()
	case "c":
		m.showChanges()
		return m.startCommit()
	case " ", "s":
		switch {
		case history:
			m.setErrText("History is read-only. Press 1 to stage changes.")
		case inDiff:
			m.toggleLine(m.cursor)
		default:
			m.toggleFile()
		}
	case "a":
		if history {
			m.setErrText("History is read-only. Press 1 to stage changes.")
			return nil
		}
		m.toggleAll()
	case "e", "E":
		m.focus = diffPane
		m.expandAtCursor(msg.String() == "E")
	case "n":
		m.focus = diffPane
		m.jumpHunk(true)
	case "p", "N":
		m.focus = diffPane
		m.jumpHunk(false)
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup", "ctrl+u":
		m.move(-m.diffHeight() / 2)
	case "pgdown", "ctrl+d":
		m.move(m.diffHeight() / 2)
	case "home", "g":
		m.move(-1 << 30)
	case "end", "G":
		m.move(1 << 30)
	}
	return nil
}

// handlePreviewKey handles a key while the Markdown preview is open,
// reporting false for keys that should work as usual: quitting, refreshing
// and moving between files.
func (m *Model) handlePreviewKey(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "q", "ctrl+c", "r", "[", "]", "1", "2", "3", "4":
		return false
	case "o", " ", "esc":
		m.closePreview()
	case "m":
		if isMarkdown(m.diffPath) {
			m.togglePreviewRaw()
		}
	case "up", "k":
		m.scrollPreview(-1)
	case "down", "j":
		m.scrollPreview(1)
	case "pgup", "ctrl+u":
		m.scrollPreview(-m.diffHeight() / 2)
	case "pgdown", "ctrl+d":
		m.scrollPreview(m.diffHeight() / 2)
	case "home", "g":
		m.scrollPreview(-1 << 30)
	case "end", "G":
		m.scrollPreview(1 << 30)
	}
	return true // anything else does nothing, so nothing changes by surprise
}

func (m *Model) handlePreviewMouse(ev tea.MouseEvent) {
	body := ev.Y - headerLines
	switch {
	case ev.Button == tea.MouseButtonWheelUp:
		m.scrollPreview(-3)
	case ev.Button == tea.MouseButtonWheelDown:
		m.scrollPreview(3)
	case m.selecting && ev.Action == tea.MouseActionMotion:
		m.selMoved = true
		m.selTo = m.previewSelectPos(ev.X, body)
	case m.selecting && ev.Action == tea.MouseActionRelease:
		m.selecting = false
		if m.selMoved {
			m.copySelection()
		}
	case ev.Button == tea.MouseButtonLeft && ev.Action == tea.MouseActionPress:
		m.clearSelection()
		if i := m.previewOffset + body - 1; body > 0 && body < m.bodyHeight() && i < len(m.preview()) {
			m.startSelection(m.previewPos(ev.X, i))
		}
	}
}

func (m *Model) move(d int) {
	switch {
	case m.focus == diffPane:
		m.moveCursor(d)
	case m.focus == commitsPane:
		m.selectCommit(m.commitSel + d)
	case m.tab == historyTab:
		m.selectCommitFile(m.commitFileSel + d)
	case len(m.files) > 0:
		m.selectEntry(min(max(m.sel+d, 0), len(m.files)-1))
	}
}

func (m *Model) handleMouse(ev tea.MouseEvent) {
	lw := m.leftWidth()
	inFiles := ev.X < lw
	body := ev.Y - headerLines
	dx, dy, _ := m.diffRect()
	switch {
	case ev.Button == tea.MouseButtonWheelUp || ev.Button == tea.MouseButtonWheelDown:
		d := 3
		if ev.Button == tea.MouseButtonWheelUp {
			d = -3
		}
		switch {
		case ev.X >= dx && ev.Y >= dy:
			m.scrollDiff(d)
		case m.tab == historyTab && inFiles && !m.combining():
			m.scrollCommits(d)
		case m.tab == historyTab:
			m.scrollCommitFiles(d)
		default:
			m.listOffset = min(max(m.listOffset+d, 0), max(len(m.files)-m.fileListRows(), 0))
		}
	case m.dragging && ev.Action == tea.MouseActionMotion:
		m.dragTo = m.dragRow(ev.Y)
		m.cursor = m.dragTo
		m.clampCursor()
	case m.dragging && ev.Action == tea.MouseActionRelease:
		m.dragging = false
		m.toggleRange(m.dragFrom, m.dragRow(ev.Y))
	case m.selecting && ev.Action == tea.MouseActionMotion:
		m.selMoved = true
		m.selTo = m.diffSelectPos(ev.X, ev.Y)
	case m.selecting && ev.Action == tea.MouseActionRelease:
		m.selecting = false
		if m.selMoved {
			m.copySelection()
		}
	case ev.Button == tea.MouseButtonLeft && ev.Action == tea.MouseActionPress:
		m.dragging = false
		m.clearSelection()
		if body < 0 || body >= m.bodyHeight() {
			return
		}
		if m.tab == historyTab && m.clickHistoryList(ev.X, ev.Y) {
			return
		}
		if m.tab == changesTab && inFiles {
			if i := m.listOffset + body - 1; body > 0 && i < len(m.files) { // below the list's title
				m.focus = filesPane
				m.selectEntry(i)
			}
			return
		}
		if ev.X < dx || ev.Y <= dy { // divider or diff title line
			return
		}
		i := m.offset + ev.Y - dy - 1
		if i >= len(m.rows) {
			return
		}
		m.focus = diffPane
		m.cursor = i
		switch {
		case m.rows[i].kind == expanderRow:
			m.expand(m.rows[i].gap, false)
		case m.tab == changesTab && isChange(m.rows[i]) && ev.X-dx < m.gutterWidth():
			// Pressing a changed line's number starts a selection; releasing
			// toggles every line dragged over (or just this one for a click),
			// like GitHub Desktop.
			m.dragging, m.dragFrom, m.dragTo = true, i, i
		case m.rows[i].kind == codeRow:
			m.startSelection(textPos{i, ev.X - m.diffTextX()})
		}
		m.clampCursor()
	}
}

func (m *Model) updateCommit(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	m.clearSelection()
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.leaveCommit()
		return m, nil
	case "tab", "shift+tab":
		step := commitField(1)
		if msg.String() == "shift+tab" {
			step = 2
		}
		next := (m.commitField + step) % 3
		if next == commitButton && !m.canCommit() {
			next = (next + step) % 3 // the button is disabled: skip it
		}
		return m, m.focusCommitField(next)
	case "enter":
		switch m.commitField {
		case summaryField:
			return m, m.focusCommitField(descriptionField)
		case commitButton:
			if m.canCommit() {
				m.doCommit()
			}
			return m, nil
		}
	}
	return m.forwardToInput(msg)
}

// leaveCommit closes the commit form, keeping the draft, and returns to the
// file list so staging can be fixed up before committing.
func (m *Model) leaveCommit() {
	m.committing = false
	m.clearSelection()
	m.title.Blur()
	m.body.Blur()
	m.focus = filesPane
	m.fullscreen = false
}

func (m *Model) inFilesPane(x int) bool {
	return !m.fullscreen && x < m.leftWidth()
}

// focusCommitField moves focus within the commit form.
func (m *Model) focusCommitField(f commitField) tea.Cmd {
	m.commitField = f
	m.title.Blur()
	m.body.Blur()
	switch f {
	case summaryField:
		return m.title.Focus()
	case descriptionField:
		return m.body.Focus()
	}
	return nil
}

func (m *Model) forwardToInput(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m.commitField {
	case summaryField:
		m.title, cmd = m.title.Update(msg)
	case descriptionField:
		m.body, cmd = m.body.Update(msg)
	}
	return m, cmd
}

// dragRow is the diff row under screen line y during a drag, clamped to the
// rows on screen when the pointer leaves the pane.
func (m *Model) dragRow(y int) int {
	_, dy, _ := m.diffRect()
	i := m.offset + y - dy - 1 // line dy is the diff title
	last := min(m.offset+m.diffHeight(), len(m.rows)) - 1
	return min(max(i, m.offset), last)
}

// Where the commit form's boxes sit, as line indexes within the form (which
// starts below the header). Must match viewCommit.
const (
	commitTitleTop = 4 // Summary box: top border, text, bottom border
	commitBodyTop  = 8 // Description box starts here
	commitTextX    = 4 // x where the boxes' text starts: indent, border, padding
)

// handleCommitMouse lets a click focus the summary or description box, and
// a drag in either copy its text.
func (m *Model) handleCommitMouse(ev tea.MouseEvent) tea.Cmd {
	x0 := m.commitFormX()
	line := ev.Y - headerLines
	switch {
	case m.selecting && ev.Action == tea.MouseActionMotion:
		m.selMoved = true
		m.selTo = m.commitSelectPos(ev.X-x0, line)
		return nil
	case m.selecting && ev.Action == tea.MouseActionRelease:
		m.selecting = false
		if m.selMoved {
			m.copyCommitSelection()
		}
		return nil
	case ev.Button != tea.MouseButtonLeft || ev.Action != tea.MouseActionPress:
		return nil
	}
	m.clearSelection()
	if ev.X < x0 {
		return nil
	}
	switch {
	case line >= commitTitleTop && line <= commitTitleTop+2:
		cmd := m.focusCommitField(summaryField)
		m.title.SetCursor(ev.X - x0 - commitTextX)
		if line == commitTitleTop+1 {
			m.startSelection(textPos{line, ev.X - x0 - commitTextX})
		}
		return cmd
	case line >= commitBodyTop && line <= commitBodyTop+m.body.Height()+1:
		if line > commitBodyTop && line <= commitBodyTop+m.body.Height() {
			m.startSelection(textPos{line, ev.X - x0 - commitTextX})
		}
		return m.focusCommitField(descriptionField)
	case line >= m.commitButtonLine() && line <= m.commitButtonLine()+2 && m.onCommitButtonX(ev.X-x0) && m.canCommit():
		m.focusCommitField(commitButton)
		m.doCommit()
	}
	return nil
}

// commitFormX is the screen x where the commit form's pane starts.
func (m *Model) commitFormX() int {
	if m.fullscreen {
		return 0
	}
	return m.leftWidth() + 1
}

// commitFormWidth is the width of the commit form's pane.
func (m *Model) commitFormWidth() int {
	return m.width - m.commitFormX()
}

// onCommitButtonX reports whether x (relative to the form's pane) is over
// the commit button.
func (m *Model) onCommitButtonX(x int) bool {
	left, width := m.commitButtonX(m.commitFormWidth())
	return x >= left && x < left+width
}
