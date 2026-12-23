package form

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// checkValue applies the type and the bounds of one field to one non-nil value.
// It does not grade required: a blank value is still a value, and required is
// graded by checkFilled on an answer alone.
//
// A declared step is a hint for the widget that draws the field, not a rule the
// answer is snapped to. A caller that rounds differently from us is not refused.
func checkValue(f Field, v any) error {
	if f.Kind == KindNote {
		return Refuse(CodeBadType, "note field %q carries no value", f.Name)
	}
	switch f.Kind {
	case KindText:
		s, ok := asString(v)
		if !ok {
			return badType(f, v, "a string")
		}
		if err := checkLine(fmt.Sprintf("field %q value", f.Name), s, MaxLine); err != nil {
			return Refuse(CodeBadValue, "%s", message(err))
		}
		if f.MaxLength != nil && len(s) > *f.MaxLength {
			return Refuse(CodeBadValue, "field %q takes %d bytes at most, the value is %d", f.Name, *f.MaxLength, len(s))
		}
	case KindColour:
		s, ok := asString(v)
		if !ok {
			return badType(f, v, "a string")
		}
		if err := checkLine(fmt.Sprintf("field %q value", f.Name), s, MaxLine); err != nil {
			return Refuse(CodeBadValue, "%s", message(err))
		}
	case KindToggle:
		if _, ok := v.(bool); !ok {
			return badType(f, v, "a boolean")
		}
	case KindNumber, KindRange:
		n, ok := asInt(v)
		if !ok {
			return badType(f, v, "an integer")
		}
		if f.Min != nil && n < *f.Min {
			return Refuse(CodeBadValue, "field %q has min %d, the value is %d", f.Name, *f.Min, n)
		}
		if f.Max != nil && n > *f.Max {
			return Refuse(CodeBadValue, "field %q has max %d, the value is %d", f.Name, *f.Max, n)
		}
	case KindChoice:
		s, ok := asString(v)
		if !ok {
			return badType(f, v, "a string")
		}
		if !offers(f, s) {
			return Refuse(CodeBadValue, "field %q offers no option %q", f.Name, s)
		}
	case KindMulti:
		ss, ok := asStrings(v)
		if !ok {
			return badType(f, v, "a list of strings")
		}
		picked := make(map[string]bool, len(ss))
		for _, s := range ss {
			if !offers(f, s) {
				return Refuse(CodeBadValue, "field %q offers no option %q", f.Name, s)
			}
			if picked[s] {
				return Refuse(CodeBadValue, "field %q picks %q twice", f.Name, s)
			}
			picked[s] = true
		}
	}
	return nil
}

// checkFilled refuses the empty shape a required field may not be answered
// with: blank text or colour, and no label picked.
func checkFilled(f Field, v any) error {
	switch f.Kind {
	case KindText, KindColour:
		if s, ok := asString(v); ok && strings.TrimSpace(s) == "" {
			return Refuse(CodeBadValue, "required field %q is blank", f.Name)
		}
	case KindMulti:
		if ss, ok := asStrings(v); ok && len(ss) == 0 {
			return Refuse(CodeBadValue, "required field %q picks nothing", f.Name)
		}
	}
	return nil
}

// offers reports whether the field offers this label.
func offers(f Field, label string) bool {
	for _, o := range f.Options {
		if string(o) == label {
			return true
		}
	}
	return false
}

// badType refuses a value by the type it arrived as, so the message names what
// the caller sent and not only what the field wanted.
func badType(f Field, v any, want string) error {
	return Refuse(CodeBadType, "field %q is a %s and takes %s, the value is %T", f.Name, f.Kind, want, v)
}

// asString reads a string value, and nothing else, for a kind whose value is
// text.
func asString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

// asInt reads an integer value. encoding/json decodes every number into float64,
// so an integral float is an integer here and a float with a fraction is not.
// The round trip through int is checked, so a value too large for int is refused
// instead of silently truncated.
func asInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), int64(int(n)) == n
	case float64:
		if n != math.Trunc(n) {
			return 0, false
		}
		i := int(n)
		if float64(i) != n {
			return 0, false
		}
		return i, true
	}
	return 0, false
}

// asStrings reads a list of labels. encoding/json decodes a JSON array into
// []any, so a list that arrived over the wire is read entry by entry.
func asStrings(v any) ([]string, bool) {
	switch ss := v.(type) {
	case []string:
		return ss, true
	case []any:
		out := make([]string, 0, len(ss))
		for _, e := range ss {
			s, ok := asString(e)
			if !ok {
				return nil, false
			}
			out = append(out, s)
		}
		return out, true
	}
	return nil, false
}

// CheckID applies the form id shape: a non-empty id with no space or control
// character and under the id cap. The store owns the id, so this only keeps junk
// out of a request that names one, and out of a state file that holds one.
func CheckID(id string) error {
	return checkKey("id", id, MaxID)
}

// checkName applies the field name rule: a name is the key an answer is written
// under, so it is held to the same shape as an id.
func checkName(name string) error {
	return checkKey("field name", name, MaxName)
}

// checkKey is the shape a key meets: non-empty, under the cap and made of
// printable non-space characters, because a key is never a sentence.
func checkKey(field, s string, max int) error {
	if s == "" {
		return Refuse(CodeInvalidPayload, "%s is empty", field)
	}
	if len(s) > max {
		return Refuse(CodeInvalidPayload, "%s %q is %d bytes, cap is %d", field, s, len(s), max)
	}
	if !utf8.ValidString(s) {
		return Refuse(CodeInvalidPayload, "%s %q is not valid UTF-8", field, s)
	}
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return Refuse(CodeInvalidPayload, "%s %q has a space or control character %q", field, s, r)
		}
	}
	return nil
}

// checkLine applies the one-row text rule: a byte cap, valid UTF-8 and no
// control character, because the text is drawn on one line.
func checkLine(field, s string, max int) error {
	return CheckText(field, s, max, false)
}

// checkLong applies the block-text rule: the line rule except that a newline and
// a tab are legal, because a note and a title may span rows.
func checkLong(field, s string, max int) error {
	return CheckText(field, s, max, true)
}

// CheckText is the shape a drawn value meets: a byte cap, valid UTF-8 and no
// control character, with a newline and a tab legal when long is set.
func CheckText(field, s string, max int, long bool) error {
	if len(s) > max {
		return Refuse(CodeInvalidPayload, "%s is %d bytes, cap is %d", field, len(s), max)
	}
	if !utf8.ValidString(s) {
		return Refuse(CodeInvalidPayload, "%s is not valid UTF-8", field)
	}
	for _, r := range s {
		if long && (r == '\n' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) {
			return Refuse(CodeInvalidPayload, "%s has a control character %q", field, r)
		}
	}
	return nil
}

// message returns a refusal's message without its code, so a caller can re-code
// the same text under a rule of its own.
func message(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Msg
	}
	return err.Error()
}
