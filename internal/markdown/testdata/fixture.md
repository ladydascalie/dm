Here is a rendering fixture. Every block below is deliberate.

## Headings

### Third level

#### Fourth level

## Inline styles

Plain text, **bold**, *italic*, ***bold italic***, ~~struck~~, `inline code`, and a [link to the repo](https://github.com/darkmage/dm).

A sentence with a very long unbroken token to test wrapping: `aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa`

Unicode: ✓ ✗ → ← ↑ ↓ ─ │ ┌ ┐ └ ┘ · … — no em dash there, that was a test. Box: `╭─╮`

## Lists

- First item
- Second item
  - Nested one level
  - Nested with `code`
    - Nested two levels
- Third item

1. Ordered first
2. Ordered second
   1. Nested ordered
   2. Another
3. Ordered third

- [x] Done task
- [ ] Open task
- [ ] Another open task

## Table

| Column | Type | Notes |
| --- | --- | --- |
| `turnGap` | const int | blank rows around a human turn |
| `pad` | func | gap above and below the band |
| `space` | func | one blank ground row, never doubles |

## Go

```go
// pad is the gap between a human turn and the turn on either side.
func (m *model) pad(width int) {
	if turnGap <= 0 {
		return
	}
	for i := 0; i < turnGap; i++ {
		m.rows = append(m.rows, m.ground(width))
	}
}
```

## Shell

```bash
git show HEAD -m --first-parent -- internal/sinview/paint.go | head -70
rg -n 'turnGap' internal/sinview/
go test ./internal/sinview/ -run TestTranscript -count=1
```

## Diff

```diff
--- a/internal/sinview/paint.go
+++ b/internal/sinview/paint.go
@@ -255,7 +255,7 @@ func (m *model) buildRows(width int, recs []sin.Record) [][]segment.Seg {
 	gap := func() {
 		if len(rows) > 0 {
-			space()
+			pad()
 		}
 	}
```

## Quote

> A lane's summary is not evidence.
> 68% to 82% of failed agent runs end with a finished-sounding answer.
>
> > Nested quote, one level deeper.

## Rule

---

Trailing paragraph after the horizontal rule, to check the space that follows it.

Two things worth watching while you render this:

1. Whether the fenced block keeps its language hint without leaking it as text.
2. Whether the table's alignment row is swallowed or printed.