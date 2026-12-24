package client

// The settings patch: the config nodes a submit writes, read off the draft the
// reader moved and never off the file as it stands.

import (
	"fmt"
	"strconv"

	"dm/internal/configwrite"
	"dm/internal/form"
	"dm/internal/wlabel"
)

// settingsChanges is the patch the reader asked for: only the nodes the reader
// moved. The comparison is against the values the form opened on, so a keypress
// that changed nothing writes nothing, even when another client saved something
// else while the form was up.
func settingsChanges(v *formView) []configwrite.Change {
	draft := v.values()
	var out []configwrite.Change
	if got, was := settingsValueString(draft, "theme"), settingsValueString(v.opened, "theme"); got != was {
		// A theme of built-in deletes the node, because that is the config
		// without one.
		if got == settingsBuiltinTheme {
			out = append(out, configwrite.Change{Node: "theme"})
		} else {
			out = append(out, configwrite.Change{Node: "theme", Value: strconv.Quote(got)})
		}
	}
	out = settingsLabelChange(out, draft, v.opened, "glyphs")
	out = settingsToggleChange(out, draft, v.opened, "float-shadow")
	out = settingsNumberChange(out, draft, v.opened, "padding")
	out = settingsNumberChange(out, draft, v.opened, "tab-min-width")
	out = settingsNumberChange(out, draft, v.opened, "tab-max-width")
	out = settingsLabelChange(out, draft, v.opened, "dashboard-layout")
	out = settingsLabelChange(out, draft, v.opened, "dashboard-peek")
	out = settingsNumberChange(out, draft, v.opened, "dashboard-preview")
	out = settingsTemplateChange(out, v)
	out = settingsLabelChange(out, draft, v.opened, "default-fold")
	out = settingsNumberChange(out, draft, v.opened, "history-lines")
	out = settingsNumberChange(out, draft, v.opened, "palette-rows")
	out = settingsLabelChange(out, draft, v.opened, "shelf-layout")
	out = settingsLabelChange(out, draft, v.opened, "shelf-rail")
	out = settingsNumberChange(out, draft, v.opened, "shelf-size")
	out = settingsNumberChange(out, draft, v.opened, "ask-rows")
	out = settingsNumberChange(out, draft, v.opened, "ask-cols")
	out = settingsNumberChange(out, draft, v.opened, "ask-split")
	return out
}

// settingsLabelChange adds the change that sets one choice node to its picked
// label, when the reader moved it.
func settingsLabelChange(out []configwrite.Change, draft, opened form.Values, node string) []configwrite.Change {
	if got, was := settingsValueString(draft, node), settingsValueString(opened, node); got != was {
		return append(out, configwrite.Change{Node: node, Value: strconv.Quote(got)})
	}
	return out
}

// settingsNumberChange adds the change that sets one number node, when the
// reader moved it.
func settingsNumberChange(out []configwrite.Change, draft, opened form.Values, node string) []configwrite.Change {
	if got, was := settingsValueInt(draft, node), settingsValueInt(opened, node); got != was {
		return append(out, configwrite.Change{Node: node, Value: strconv.Itoa(got)})
	}
	return out
}

// settingsToggleChange adds the change that sets one toggle node, when the
// reader moved it.
func settingsToggleChange(out []configwrite.Change, draft, opened form.Values, node string) []configwrite.Change {
	if got, was := settingsValueBool(draft, node), settingsValueBool(opened, node); got != was {
		value := "off"
		if got {
			value = "on"
		}
		return append(out, configwrite.Change{Node: node, Value: strconv.Quote(value)})
	}
	return out
}

// settingsTemplateChange adds the change that sets window-label, when the raw
// text row moved. The row carries the text because the answer map drops a blank
// text field, so a space is a value the map cannot hold. A reader who blanks the
// row writes an empty string, which the config runs as the built-in template.
func settingsTemplateChange(out []configwrite.Change, v *formView) []configwrite.Change {
	got := settingsTextRow(v, settingsWindowLabel)
	was, _ := v.opened["window-label"].(string)
	if got == was {
		return out
	}
	return append(out, configwrite.Change{Node: "window-label", Value: strconv.Quote(got)})
}

// settingsTextRow is the raw text one text field holds, before the answer map
// drops a blank value.
func settingsTextRow(v *formView, i int) string {
	return v.texts[i].String()
}

// settingsValueString reads a string from one answer map.
func settingsValueString(vals form.Values, name string) string {
	s, _ := vals[name].(string)
	return s
}

// settingsValueBool reads a boolean from one answer map.
func settingsValueBool(vals form.Values, name string) bool {
	b, _ := vals[name].(bool)
	return b
}

// settingsValueInt reads an integer from one answer map.
func settingsValueInt(vals form.Values, name string) int {
	n, _ := vals[name].(int)
	return n
}

// settingsRuleError refuses the two rules the flat form cannot express before
// anything is written: the tab widths stay in order, and a window-label template
// parses. Only a moved field is checked, because the pair the running config
// holds is already in order and its template already loads.
func settingsRuleError(v *formView, changes []configwrite.Change) error {
	var widths, label bool
	for _, ch := range changes {
		switch ch.Node {
		case "tab-min-width", "tab-max-width":
			widths = true
		case "window-label":
			label = true
		}
	}
	if !widths && !label {
		return nil
	}
	draft := v.values()
	if widths {
		min, max := settingsValueInt(draft, "tab-min-width"), settingsValueInt(draft, "tab-max-width")
		if min > max {
			return fmt.Errorf("tab-min-width %d is above tab-max-width %d", min, max)
		}
	}
	if label {
		if err := wlabel.Check(settingsTextRow(v, settingsWindowLabel)); err != nil {
			return fmt.Errorf("window-label: %w", err)
		}
	}
	return nil
}
