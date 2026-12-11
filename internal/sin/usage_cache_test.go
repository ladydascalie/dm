package sin

import (
	"strings"
	"testing"
)

// usageStream is a stream whose final chunk carries the usage object verbatim,
// so a test can pin the wire shape the decoder has to read.
func usageStream(usage string) string {
	return strings.Join([]string{
		`data: {"choices":[{"delta":{"content":"ok"}}]}`,
		`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":` + usage + `}`,
		`data: [DONE]`,
	}, "\n")
}

func TestReadStreamDecodesPromptTokensDetails(t *testing.T) {
	usage := `{"prompt_tokens":1000,"completion_tokens":20,"total_tokens":1020,"cost":0.001,` +
		`"prompt_tokens_details":{"cached_tokens":768}}`

	_, got, err := readStream(strings.NewReader(usageStream(usage)), StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("no usage decoded")
	}
	if got.PromptTokensDetails == nil {
		t.Fatalf("prompt_tokens_details was dropped: %+v", got)
	}
	if got.PromptTokensDetails.CachedTokens != 768 {
		t.Fatalf("cached = %d, want 768", got.PromptTokensDetails.CachedTokens)
	}
	if c := got.CachedOf(); c != 768 {
		t.Fatalf("CachedOf() = %d, want 768", c)
	}
}

func TestReadStreamLeavesCachedZeroWithoutDetails(t *testing.T) {
	usage := `{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}`

	_, got, err := readStream(strings.NewReader(usageStream(usage)), StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil {
		t.Fatal("no usage decoded")
	}
	if got.CachedTokens != 0 || got.PromptTokensDetails != nil {
		t.Fatalf("a plain usage grew a cache: %+v", got)
	}
	if c := got.CachedOf(); c != 0 {
		t.Fatalf("CachedOf() = %d, want 0", c)
	}
}

func TestReadStreamDecodesFlatCachedTokens(t *testing.T) {
	usage := `{"prompt_tokens":500,"completion_tokens":5,"total_tokens":505,"cached_tokens":400}`

	_, got, err := readStream(strings.NewReader(usageStream(usage)), StreamSink{})
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.CachedTokens != 400 {
		t.Fatalf("the flat count was dropped: %+v", got)
	}
	if c := got.CachedOf(); c != 400 {
		t.Fatalf("CachedOf() = %d, want 400", c)
	}
}

func TestNoteUsagePrintsTheCachedClauseOnlyWhenCached(t *testing.T) {
	cases := []struct {
		name  string
		usage *Usage
		want  string
	}{
		{
			name:  "cached",
			usage: &Usage{PromptTokens: 1000, CompletionTokens: 20, TotalTokens: 1020, Cost: 0.0015, PromptTokensDetails: &PromptTokenDetail{CachedTokens: 768}},
			want:  "1000 in / 20 out / 1020 total, $0.00150 (768 cached)",
		},
		{
			name:  "flat cached",
			usage: &Usage{PromptTokens: 500, CompletionTokens: 5, TotalTokens: 505, Cost: 0.00025, CachedTokens: 400},
			want:  "500 in / 5 out / 505 total, $0.00025 (400 cached)",
		},
		{
			name:  "no cache",
			usage: &Usage{PromptTokens: 10, CompletionTokens: 2, TotalTokens: 12, Cost: 0.00001},
			want:  "10 in / 2 out / 12 total, $0.00001",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, err := OpenSession(t.TempDir(), "t")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()

			if err := s.noteUsage(tc.usage, "test/model", ReqChars{Sys: 1, Msgs: 2}); err != nil {
				t.Fatal(err)
			}
			if got := s.LastNote("usage"); got != tc.want {
				t.Fatalf("note = %q, want %q", got, tc.want)
			}
		})
	}
}
