package form

import (
	"bytes"
	"encoding/json"
	"io"
)

// ParseOpen decodes a form-open body strictly: an object, no unknown field, no
// trailing data, and a payload that passes ValidateOpen.
func ParseOpen(raw json.RawMessage) (*OpenReq, error) {
	req := &OpenReq{}
	if err := Decode("form-open", raw, req); err != nil {
		return nil, err
	}
	if err := ValidateOpen(req); err != nil {
		return nil, err
	}
	return req, nil
}

// ParseAnswer decodes a form-answer body strictly. It checks the body alone,
// because the rules that read the fields are ValidateAnswer's and the action
// holds the form those rules are read against.
func ParseAnswer(raw json.RawMessage) (*AnswerReq, error) {
	req := &AnswerReq{}
	if err := Decode("form-answer", raw, req); err != nil {
		return nil, err
	}
	return req, nil
}

// ParseAwait decodes a form-await body strictly. An empty body waits
// DefaultAwait.
func ParseAwait(raw json.RawMessage) (*AwaitReq, error) {
	req := &AwaitReq{}
	if err := Decode("form-await", raw, req); err != nil {
		return nil, err
	}
	if req.TimeoutMs < 0 {
		return nil, Refuse(CodeInvalidPayload, "timeoutMs %d, want 0 or more", req.TimeoutMs)
	}
	return req, nil
}

// Decode is the strict decoder every request body goes through, in this package
// and in ask: an object, no unknown field, no trailing data.
func Decode(action string, raw json.RawMessage, v any) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		trimmed = []byte("{}")
	}
	if trimmed[0] != '{' {
		return Refuse(CodeInvalidPayload, "%s: request is not an object", action)
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return Refuse(CodeInvalidPayload, "%s: %v", action, err)
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		return Refuse(CodeInvalidPayload, "%s: trailing data after the request", action)
	}
	return nil
}
