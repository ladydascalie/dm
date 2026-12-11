package sinview

// The model picker: the provider's catalog, filtered through the line, one row
// per model with the context window the catalog names. Picking a row switches
// the session's model. The switch is session-only on purpose: nothing here
// writes the config and nothing survives a restart, so a model is chosen per
// session and the file stays the operator's.

import (
	"context"
	"time"

	"dm/internal/palette"
	"dm/internal/sin"
	"dm/internal/tui"
)

// openModel is /model. The catalog is a request, so it is read off the key
// path: the answer opens the list and the frame paints meanwhile. A session
// that cannot name a key or switch a model says so and opens nothing.
func (m *model) openModel() []tui.Cmd {
	if m.agent == nil {
		m.notice, m.noticeErr = "no session open", true
		return nil
	}
	if _, ok := m.agent.(modeler); !ok {
		m.notice, m.noticeErr = "this session cannot switch models", true
		return nil
	}
	// The model belongs to the session and not to the turn, so a running turn
	// refuses the switch the way every other session-changing command does.
	if m.busy {
		m.notice, m.noticeErr = "busy: finish or esc first", true
		return nil
	}
	// One list, not two: the session picker owns the frame while it is open.
	if m.resumeOpen {
		m.notice, m.noticeErr = "the session list is open: esc first", true
		return nil
	}
	// The rows this session already read are the ones a second /model opens. A
	// catalog is the provider's and it does not change between two opens, so a
	// second look costs no request.
	if len(m.models) > 0 {
		m.showModels()
		return nil
	}
	k, ok := m.agent.(keyer)
	if !ok || k.Key() == "" {
		m.notice, m.noticeErr = "this session has no key: the model catalog needs one", true
		return nil
	}
	key, path, fetch := k.Key(), m.catalogPath, m.catalog
	if fetch == nil {
		fetch = func(ctx context.Context) ([]sin.ModelEntry, error) {
			return sin.FetchModels(ctx, key)
		}
	}
	m.notice, m.noticeErr = "model: reading the catalog", false
	return []tui.Cmd{{Read: func() any {
		models, err := sin.LoadModels(context.Background(), path, time.Now(), fetch)
		return modelCatalog{models: models, err: err}
	}}}
}

// modelCatalog is what the catalog read hands back: the rows it read, or the
// reason there are none.
type modelCatalog struct {
	models []sin.ModelEntry
	err    error
}

// applyCatalog opens the list the read answered with. A failed read is one
// error notice and no list, because a catalog nobody could fetch is not a
// choice.
func (m *model) applyCatalog(c modelCatalog) {
	if c.err != nil {
		m.notice, m.noticeErr = "model: "+c.err.Error(), true
		return
	}
	m.models = c.models
	m.showModels()
}

// showModels opens the list on the rows the model holds. The prompt line
// becomes its filter, so it starts empty.
func (m *model) showModels() {
	m.modelOpen = true
	m.modelSel = 0
	m.setInput("", 0)
	m.notice, m.noticeErr = "", false
}

// closeModel puts the frame back and keeps the rows, so the next open of the
// list is free.
func (m *model) closeModel() {
	m.modelOpen = false
	m.modelSel = 0
	m.setInput("", 0)
}

// modelName is a catalog row's label: the name the provider gives it, or the id
// when it has none, because a row with no text matches nothing.
func modelName(e sin.ModelEntry) string {
	if e.Name != "" {
		return e.Name
	}
	return e.ID
}

// modelHint is the facts beside a name: the id the switch sends, the context
// window, and whether this is the model the session is on already.
func modelHint(e sin.ModelEntry, current string) string {
	hint := e.ID
	if size := sin.ContextSize(e.ContextLength); size != "" {
		hint += "  " + size
	}
	if e.ID == current {
		hint += "  current"
	}
	return hint
}

// modelOptions is the list as the palette's fuzzy filter takes it: the name it
// matches on and the facts it shows beside it.
func (m *model) modelOptions() []palette.Command {
	out := make([]palette.Command, 0, len(m.models))
	for _, e := range m.models {
		out = append(out, palette.Command{Name: modelName(e), Hint: modelHint(e, m.modelID)})
	}
	return out
}

// modelMatches is the rows the filter keeps, as indexes into m.models, best
// match first and the catalog order for an empty query.
func (m *model) modelMatches() []int {
	return palette.Filter(m.modelOptions(), string(m.prompt))
}

// modelSelOf is the selected row, clamped to the list the filter keeps.
func (m *model) modelSelOf(rows []int) int {
	if len(rows) == 0 {
		return 0
	}
	return min(max(m.modelSel, 0), len(rows)-1)
}

// pickModel switches the session to the highlighted model. The loop's model is
// the whole switch: the frame's id and window follow it, and nothing is
// written, so the next start reads the model the config names.
func (m *model) pickModel() {
	rows := m.modelMatches()
	if len(rows) == 0 {
		return
	}
	entry := m.models[rows[m.modelSelOf(rows)]]
	if loop, ok := m.agent.(modeler); ok {
		loop.SetModel(entry.ID)
	}
	m.modelID = entry.ID
	// Zero is the honest window for a model the catalog names none for: the
	// meter then measures nothing instead of guessing. The transcript cache is
	// dropped with it, because the bill and the share are measured against the
	// window and would otherwise keep the old model's numbers.
	m.window = sin.ContextWindow(m.models, entry.ID)
	m.cache, m.cacheKey = nil, rowsKey{}
	m.closeModel()
	m.notice, m.noticeErr = "model "+shortModel(entry.ID), false
}
