package vt

import "testing"

func newCellEditGrid(s string) *Grid {
	g := NewGrid(len(s), 1)
	for x := 0; x < len(s); x++ {
		g.Write(x, 0, NewCell(string(s[x]), DefaultStyle()))
	}
	return g
}

func wantNormalCellEditRow(t *testing.T, g *Grid, want string) {
	t.Helper()
	line := slots(g, 0)
	if len(want) != len(line) {
		t.Fatalf("row has %d slots, want %d", len(line), len(want))
	}
	for x, c := range line {
		if c.Content != string(want[x]) || c.Width != WidthNormal {
			t.Errorf("slot %d = %+v, want content %q and normal width", x, c, string(want[x]))
		}
	}
}

func TestInsertCells(t *testing.T) {
	tests := []struct {
		name        string
		x, right, n int
		want        string
	}{
		{name: "shifts right and blanks the opening", x: 2, right: 7, n: 2, want: "ab  cdef"},
		{name: "stops at the right margin", x: 1, right: 4, n: 2, want: "a  bcfgh"},
		{name: "clamps right and count", x: 6, right: 99, n: 99, want: "abcdef  "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newCellEditGrid("abcdefgh")
			g.InsertCells(tt.x, 0, tt.right, tt.n)
			wantNormalCellEditRow(t, g, tt.want)
		})
	}
}

func TestDeleteCells(t *testing.T) {
	tests := []struct {
		name        string
		x, right, n int
		want        string
	}{
		{name: "shifts left and blanks the right", x: 2, right: 7, n: 2, want: "abefgh  "},
		{name: "stops at the right margin", x: 1, right: 4, n: 2, want: "ade  fgh"},
		{name: "clamps right and count", x: 6, right: 99, n: 99, want: "abcdef  "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newCellEditGrid("abcdefgh")
			g.DeleteCells(tt.x, 0, tt.right, tt.n)
			wantNormalCellEditRow(t, g, tt.want)
		})
	}
}

func TestCellsEditGuards(t *testing.T) {
	operations := []struct {
		name string
		edit func(*Grid, int, int, int, int)
	}{
		{name: "insert", edit: (*Grid).InsertCells},
		{name: "delete", edit: (*Grid).DeleteCells},
	}
	tests := []struct {
		name           string
		x, y, right, n int
	}{
		{name: "negative x", x: -1, y: 0, right: 7, n: 1},
		{name: "x at grid width", x: 8, y: 0, right: 7, n: 1},
		{name: "negative y", x: 0, y: -1, right: 7, n: 1},
		{name: "y at grid height", x: 0, y: 1, right: 7, n: 1},
		{name: "zero count", x: 0, y: 0, right: 7, n: 0},
		{name: "negative count", x: 0, y: 0, right: 7, n: -1},
		{name: "x beyond right", x: 5, y: 0, right: 4, n: 1},
	}
	for _, op := range operations {
		for _, tt := range tests {
			t.Run(op.name+"/"+tt.name, func(t *testing.T) {
				g := newCellEditGrid("abcdefgh")
				op.edit(g, tt.x, tt.y, tt.right, tt.n)
				wantNormalCellEditRow(t, g, "abcdefgh")
			})
		}
	}
}

func newWideCellEditGrid() *Grid {
	g := NewGrid(6, 1)
	x := 0
	for _, r := range "a世bcd" {
		g.Write(x, 0, NewCell(string(r), DefaultStyle()))
		x = g.Next(x, 0)
	}
	return g
}

func TestCellsEditsRepairSplitWideCells(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Grid)
		want string
	}{
		{
			name: "insert",
			edit: func(g *Grid) { g.InsertCells(2, 0, 5, 1) },
			want: "a   bc",
		},
		{
			name: "delete",
			edit: func(g *Grid) { g.DeleteCells(2, 0, 5, 1) },
			want: "a bcd ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newWideCellEditGrid()
			tt.edit(g)
			wantNormalCellEditRow(t, g, tt.want)
		})
	}
}

func newColumnEditGrid(rows ...string) *Grid {
	g := NewGrid(len(rows[0]), len(rows))
	for y, row := range rows {
		for x := 0; x < len(row); x++ {
			g.Write(x, y, NewCell(string(row[x]), DefaultStyle()))
		}
	}
	return g
}

func wantNormalColumnEditRow(t *testing.T, g *Grid, y int, want string) {
	t.Helper()
	line := slots(g, y)
	if len(want) != len(line) {
		t.Fatalf("row %d has %d slots, want %d", y, len(line), len(want))
	}
	for x, c := range line {
		if c.Content != string(want[x]) || c.Width != WidthNormal {
			t.Errorf("row %d slot %d = %+v, want content %q and normal width", y, x, c, string(want[x]))
		}
	}
}

func wantNormalColumnEditRows(t *testing.T, g *Grid, want ...string) {
	t.Helper()
	for y, row := range want {
		wantNormalColumnEditRow(t, g, y, row)
	}
}

func TestInsertColumns(t *testing.T) {
	g := newColumnEditGrid("abcdefgh", "ABCDEFGH", "12345678")
	g.InsertColumns(2, 1, 2, 0, 7, 2)
	wantNormalColumnEditRows(t, g, "abcdefgh", "AB  CDEF", "12  3456")
}

func TestDeleteColumns(t *testing.T) {
	g := newColumnEditGrid("abcdefgh", "ABCDEFGH", "12345678")
	g.DeleteColumns(2, 1, 2, 0, 7, 2)
	wantNormalColumnEditRows(t, g, "abcdefgh", "ABEFGH  ", "125678  ")
}

func TestColumnsEditMarginsAndClamps(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Grid)
		want []string
	}{
		{
			name: "insert respects margins",
			edit: func(g *Grid) { g.InsertColumns(1, 0, 1, 1, 4, 2) },
			want: []string{"a  bcfgh", "A  BCFGH"},
		},
		{
			name: "delete respects margins",
			edit: func(g *Grid) { g.DeleteColumns(1, 0, 1, 1, 4, 2) },
			want: []string{"ade  fgh", "ADE  FGH"},
		},
		{
			name: "insert clamps bounds and count",
			edit: func(g *Grid) { g.InsertColumns(6, -1, 99, -1, 99, 99) },
			want: []string{"abcdef  ", "ABCDEF  "},
		},
		{
			name: "delete clamps bounds and count",
			edit: func(g *Grid) { g.DeleteColumns(6, -1, 99, -1, 99, 99) },
			want: []string{"abcdef  ", "ABCDEF  "},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newColumnEditGrid("abcdefgh", "ABCDEFGH")
			tt.edit(g)
			wantNormalColumnEditRows(t, g, tt.want...)
		})
	}
}

func TestColumnsEditGuards(t *testing.T) {
	operations := []struct {
		name string
		edit func(*Grid, int, int, int, int, int, int)
	}{
		{name: "insert", edit: (*Grid).InsertColumns},
		{name: "delete", edit: (*Grid).DeleteColumns},
	}
	tests := []struct {
		name                           string
		x, top, bottom, left, right, n int
	}{
		{name: "negative x", x: -1, top: 0, bottom: 1, left: 0, right: 7, n: 1},
		{name: "x at grid width", x: 8, top: 0, bottom: 1, left: 0, right: 7, n: 1},
		{name: "zero count", x: 0, top: 0, bottom: 1, left: 0, right: 7, n: 0},
		{name: "negative count", x: 0, top: 0, bottom: 1, left: 0, right: 7, n: -1},
		{name: "top below bottom", x: 0, top: 1, bottom: 0, left: 0, right: 7, n: 1},
		{name: "left beyond right", x: 5, top: 0, bottom: 1, left: 5, right: 4, n: 1},
		{name: "x before left margin", x: 1, top: 0, bottom: 1, left: 2, right: 6, n: 1},
		{name: "x beyond right margin", x: 7, top: 0, bottom: 1, left: 2, right: 6, n: 1},
	}
	for _, op := range operations {
		for _, tt := range tests {
			t.Run(op.name+"/"+tt.name, func(t *testing.T) {
				g := newColumnEditGrid("abcdefgh", "ABCDEFGH")
				op.edit(g, tt.x, tt.top, tt.bottom, tt.left, tt.right, tt.n)
				wantNormalColumnEditRows(t, g, "abcdefgh", "ABCDEFGH")
			})
		}
	}
}

func newWideColumnEditGrid() *Grid {
	g := NewGrid(6, 3)
	for y := 0; y < 3; y++ {
		x := 0
		for _, r := range "a世bcd" {
			g.Write(x, y, NewCell(string(r), DefaultStyle()))
			x = g.Next(x, y)
		}
	}
	return g
}

func TestColumnsEditsRepairSplitWideCells(t *testing.T) {
	tests := []struct {
		name string
		edit func(*Grid)
		want string
	}{
		{
			name: "insert",
			edit: func(g *Grid) { g.InsertColumns(2, 1, 1, 0, 5, 1) },
			want: "a   bc",
		},
		{
			name: "delete",
			edit: func(g *Grid) { g.DeleteColumns(2, 1, 1, 0, 5, 1) },
			want: "a bcd ",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := newWideColumnEditGrid()
			tt.edit(g)
			wantNormalColumnEditRow(t, g, 1, tt.want)
			for _, y := range []int{0, 2} {
				raw := slots(g, y)
				if raw[1].Content != "世" || raw[1].Width != WidthWide || raw[2].Width != WidthContinuation {
					t.Errorf("row %d outside the edit changed: slots 1 and 2 = %+v, %+v", y, raw[1], raw[2])
				}
			}
		})
	}
}
