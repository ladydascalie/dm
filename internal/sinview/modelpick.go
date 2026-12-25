package sinview

// The model picker: the provider's catalog, filtered through the line, one row
// per model with the context window the catalog names. Picking a row switches
// the session's model. The switch is session-only on purpose: nothing here
// writes the config and nothing survives a restart, so a model is chosen per
// session and the file stays the operator's.

import (
	"context"
	"errors"
	"os"
	"strconv"
	"time"

	"dm/internal/palette"
	"dm/internal/sin"
	"dm/internal/tui"
)

// providerBase is a loop that names its custom provider's API base. The model
// picker reads it to build the local /models catalog URL and its own cache
// path. A loop over OpenRouter returns the empty string.
type providerBase interface {
	ProviderURL() string
}

// customProvider reports whether the loop calls a custom provider.
func (m *model) customProvider() bool {
	p, ok := m.agent.(providerAwareness)
	return ok && p.CustomProvider()
}

// catalogFetch is the fetcher the session's /model and /reload read through: the
// local /models catalog for a custom provider, with its own key and no
// OpenRouter key, else the OpenRouter catalog with the session's key.
func (m *model) catalogFetch() sin.ModelFetcher {
	if m.catalog != nil {
		return m.catalog
	}
	if m.customProvider() {
		base, _ := m.agent.(providerBase)
		key, _ := m.agent.(keyer)
		var token, url string
		if key != nil {
			token = key.Key()
		}
		if base != nil {
			url = base.ProviderURL()
		}
		return func(ctx context.Context) ([]sin.ModelEntry, error) {
			if url == "" {
				return nil, errors.New("custom provider: no API base")
			}
			return sin.FetchCustomModels(ctx, url, token)
		}
	}
	k, ok := m.agent.(keyer)
	if !ok {
		return nil
	}
	key := k.Key()
	return func(ctx context.Context) ([]sin.ModelEntry, error) {
		return sin.FetchModels(ctx, key)
	}
}

// modelCatalog is what the catalog read hands back: the rows it read, or the
// reason there are none. quiet says the read was a /reload refetch, which
// replaces the held rows and writes no list: prefix is the skill report the
// notice leads with.
type modelCatalog struct {
	models []sin.ModelEntry
	err    error
	quiet  bool
	prefix string
}

// pickRefusal is why a door into the model list was refused. reason is the
// sentence the notice carries. clearable says the operator can end the
// condition and the next /model will open the list: a turn in flight, an open
// panel, an open session list. A refusal that is not clearable names something
// no /model can mend, so promising another one would be a lie.
type pickRefusal struct {
	reason    string
	clearable bool
}

// heldNotice is the notice a refused catalog answer carries. A clearable reason
// keeps the promise that the next /model opens the rows already read; a
// permanent one says only what is wrong.
func (r pickRefusal) heldNotice() string {
	if r.clearable {
		return r.reason + "; the catalog is held, /model again"
	}
	return r.reason
}

// openModel is /model. The catalog is a request, so it is read off the key
// path: the answer opens the list and the frame paints meanwhile. A session
// that cannot name a key or switch a model says so and opens nothing.
func (m *model) openModel() []tui.Cmd {
	if refusal, ok := m.canPickModel(); !ok {
		m.notice, m.noticeErr = refusal.reason, true
		return nil
	}
	// The rows this session already read are the ones a second /model opens. A
	// catalog is the provider's and it does not change between two opens, so a
	// second look costs no request.
	if len(m.models) > 0 {
		m.showModels()
		return nil
	}
	// The gate proved the session can read a catalog, so the fetch is resolved
	// here and rules nothing out: a check here would be a second copy of the
	// gate's rule, free to disagree with it.
	fetch, path := m.catalogFetch(), m.catalogPath
	if fetch == nil {
		return nil
	}
	m.catalogReads++
	m.notice, m.noticeErr = "model: reading the catalog", false
	return []tui.Cmd{{Read: func() any {
		models, err := sin.LoadModels(context.Background(), path, time.Now(), fetch)
		return modelCatalog{models: models, err: err}
	}}}
}

// clearCatalog drops the rows this session held and removes the cache without
// fetching. An absent cache is already clear. A read whose answer has not been
// applied blocks the whole clear, so it cannot restore stale state afterwards.
func (m *model) clearCatalog() (string, bool) {
	if m.catalogReads > 0 {
		return "catalog read in flight: retry /reload", true
	}
	m.models = nil
	if err := os.Remove(m.catalogPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return "catalog removal failed: " + err.Error(), true
	}
	return "catalog cleared: the next /model fetches it", false
}

// canPickModel is the one gate both doors into the list ask: the typed /model
// and the picker's own enter. One function, so the two cannot drift apart. The
// rows held from an earlier open do not open a list on their own, so this runs
// on every door: enter mid-turn is refused here and nowhere else.
//
// The model belongs to the session and not to the turn, so a running turn
// refuses the switch the way every other session-changing command does. A loop
// with no model surface has nothing to switch. A loop with no key cannot read
// the catalog, so it is refused here and not after the rows check: a session
// that holds rows from an earlier open has no road to the list without one.
//
// Each refusal says whether the operator can end it, because the answer a
// catalog read brings back repeats the reason and only a clearable one may
// promise the next /model.
func (m *model) canPickModel() (pickRefusal, bool) {
	if m.agent == nil {
		return pickRefusal{reason: "no session open"}, false
	}
	if _, ok := m.agent.(modeler); !ok {
		return pickRefusal{reason: "this session cannot switch models"}, false
	}
	// A custom provider's local catalog needs no key: a keyless custom session
	// may open the picker. OpenRouter's catalog needs one.
	if !m.customProvider() {
		if k, ok := m.agent.(keyer); !ok || k.Key() == "" {
			return pickRefusal{reason: "this session has no key: the model catalog needs one"}, false
		}
	}
	if m.busy {
		return pickRefusal{reason: "busy: finish or esc first", clearable: true}, false
	}
	if why := m.frameBusy(); why != "" {
		return pickRefusal{reason: why, clearable: true}, false
	}
	if m.resumeOpen {
		return pickRefusal{reason: "the session list is open: esc first", clearable: true}, false
	}
	return pickRefusal{}, true
}

// frameBusy is why no list may open over what the frame shows, or empty when
// one may. A panel is a glance the next key closes, so a list opened under it
// would be a second thing on one screen. Both list doors ask this one gate, so
// the hole cannot be fixed in one and left open in the other.
func (m *model) frameBusy() string {
	if m.panel != nil {
		return "a panel is open: any key closes it"
	}
	return ""
}

// applyCatalog takes the read's answer. A failed read is one error notice and
// no list, because a catalog nobody could fetch is not a choice.
//
// The gate is asked before the rows are touched, so an answer landing mid-turn
// leaves whatever an earlier open holds exactly as it was. When the session
// holds nothing yet the answer is kept anyway, in both kinds of refusal,
// because a fetch already spent is never thrown away.
//
// The notice repeats the refusal and adds the promise only when a later /model
// can clear it. A panel or a turn is the operator's to end; no session, no
// model surface and no key are not, and a promise there would send them to a
// command that cannot deliver.
func (m *model) applyCatalog(c modelCatalog) {
	if c.err != nil {
		if c.quiet {
			m.notice, m.noticeErr = c.prefix+"; catalog: "+c.err.Error(), true
			return
		}
		m.notice, m.noticeErr = "model: "+c.err.Error(), true
		return
	}
	if c.quiet {
		m.models = c.models
		// The refetched rows are the catalog now, so the window follows them
		// for the model the session is on: a server that came back with a new
		// n_ctx would otherwise leave the header on the old size.
		if window := m.windowFor(m.modelID); window != m.window {
			m.window = window
			m.cache, m.cacheOrigins, m.cacheKey = nil, nil, rowsKey{}
		}
		m.notice, m.noticeErr = c.prefix+"; catalog "+strconv.Itoa(len(c.models))+" models", false
		return
	}
	if refusal, ok := m.canPickModel(); !ok {
		if len(m.models) == 0 {
			m.models = c.models
		}
		m.notice, m.noticeErr = refusal.heldNotice(), true
		return
	}
	m.models = c.models
	m.showModels()
}

// showModels opens the list on the rows the model holds, with an empty filter.
//
// A line already in the field is held aside and put back when the list closes,
// because the field is where a message to the model lives and the line here is
// a search. The other choice, letting the line filter the catalog, would turn a
// message typed while the read was out into a search that matches nothing, and
// the operator would have lost their words to a wait they did not cause. So the
// line keeps its meaning and returns to the field, and the search starts empty.
func (m *model) showModels() {
	// A second answer can land on a list that is already open, because two
	// /model lines are two reads. It replaces the rows and nothing else: the
	// hold was taken at the first open, and whatever the operator has typed
	// since is the filter, not their message.
	if m.modelOpen {
		m.notice, m.noticeErr = "", false
		return
	}
	if len(m.prompt) > 0 {
		// Held as raw runes, not painted: close restores it through setInput,
		// and a placeholder rune still names its entry in the store, which the
		// empty search never clears.
		m.modelHeld = string(m.prompt)
	}
	m.modelOpen = true
	m.modelSel = 0
	m.setInput("", 0)
	m.notice, m.noticeErr = "", false
}

// closeModel puts the frame back and keeps the rows, so the next open of the
// list is free. A held line returns to the field, so nothing the operator typed
// before the list opened is lost to the search it was not.
func (m *model) closeModel() {
	m.modelOpen = false
	m.modelSel = 0
	held := m.modelHeld
	m.modelHeld = ""
	m.setInput(held, len([]rune(held)))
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
	return palette.Filter(m.modelOptions(), m.paintedText())
}

// windowFor resolves a model's context window without a request: the rows this
// session already read, else the catalog cache, else zero. Zero is the honest
// flat default, because a window nobody can name is not a guess to make. The
// cache is read only for a model the held rows do not name, so a pick costs
// nothing.
func (m *model) windowFor(id string) int {
	if w := sin.ContextWindow(m.models, id); w != 0 {
		return w
	}
	return sin.CatWindow(m.catalogPath, id)
}

// syncModel points the frame at the model the open loop calls. Every door that
// opens a session runs it, so the header can never name a model the turn does
// not call. A loop with no model surface leaves the frame alone: a frame run
// and a one-shot paint the config's model and have no loop to ask.
func (m *model) syncModel() {
	loop, ok := m.agent.(modeler)
	if !ok {
		return
	}
	m.modelID = loop.Model()
	if window := m.windowFor(m.modelID); window != m.window {
		m.window = window
		// The bill is measured against the window, so a stale one would print
		// the last model's share under this model's name.
		m.cache, m.cacheOrigins, m.cacheKey = nil, nil, rowsKey{}
	}
}

// pickModel switches the session to the highlighted model. The loop's model is
// the whole switch: the frame's id and window follow it, and nothing is
// written, so the next start reads the model the config names.
//
// The gate is the same one the typed command asks, so enter cannot switch under
// a turn the typed line would have refused.
func (m *model) pickModel() {
	if refusal, ok := m.canPickModel(); !ok {
		m.notice, m.noticeErr = refusal.reason, true
		return
	}
	rows := m.modelMatches()
	if len(rows) == 0 {
		m.notice, m.noticeErr = "no model matches: esc closes the list", true
		return
	}
	entry := m.models[rows[selIn(rows, m.modelSel)]]
	if loop, ok := m.agent.(modeler); ok {
		loop.SetModel(entry.ID)
	}
	m.modelID = entry.ID
	m.window = m.windowFor(entry.ID)
	m.cache, m.cacheOrigins, m.cacheKey = nil, nil, rowsKey{}
	m.closeModel()
	m.notice, m.noticeErr = "model "+shortModel(entry.ID), false
}
