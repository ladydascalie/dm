package layout

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestLayout(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{
		{Pane: "a"},
		{Dir: "col", Kids: []*Node{{Pane: "b"}, {Pane: "c"}}},
	}}
	rects := map[string]Rect{}
	Layout(root, Rect{X: 0, Y: 0, W: 100, H: 29}, 0, rects)
	if len(rects) != 3 {
		t.Fatalf("rects %+v", rects)
	}
	seen := map[[2]int]string{}
	for id, r := range rects {
		if r.W <= 0 || r.H <= 0 {
			t.Fatalf("%s has empty rect %+v", id, r)
		}
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				if prev, ok := seen[[2]int{x, y}]; ok {
					t.Fatalf("%s and %s overlap at %d,%d", prev, id, x, y)
				}
				seen[[2]int{x, y}] = id
			}
		}
	}
	// Each box carries its two borders; adjacent borders form the divider.
	if rects["a"].W+rects["b"].W+4 != 100 {
		t.Fatalf("widths do not tile: %+v", rects)
	}
	if got := Neighbor(rects, "a", "right"); got != "b" {
		t.Fatalf("neighbor right = %q", got)
	}
	if got := Neighbor(rects, "b", "down"); got != "c" {
		t.Fatalf("neighbor down = %q", got)
	}
}

// walkNodes calls f for every node in the tree, splits included.
func walkNodes(n *Node, f func(*Node)) {
	if n == nil {
		return
	}
	f(n)
	for _, k := range n.Kids {
		walkNodes(k, f)
	}
}

// boxShapes are the tree shapes the geometry must hold for.
func boxShapes() []struct {
	name string
	root *Node
} {
	leaf := func(id string) *Node { return &Node{Pane: id} }
	row := func(kids ...*Node) *Node { return &Node{Dir: "row", Kids: kids} }
	col := func(kids ...*Node) *Node { return &Node{Dir: "col", Kids: kids} }
	return []struct {
		name string
		root *Node
	}{
		{"single", leaf("a")},
		{"row2", row(leaf("a"), leaf("b"))},
		{"col2", col(leaf("a"), leaf("b"))},
		{"row3", row(leaf("a"), leaf("b"), leaf("c"))},
		{"nested", row(col(leaf("a"), leaf("c")), leaf("b"))},
		{"nested2", col(row(leaf("a"), leaf("b")), leaf("c"))},
	}
}

// TestBoxTiling proves the boxes and pads tile each split exactly, and that
// pane interiors never overlap.
func TestBoxTiling(t *testing.T) {
	for _, shape := range boxShapes() {
		area := Rect{X: 0, Y: 0, W: 80, H: 24}
		var walk func(n *Node, a Rect)
		walk = func(n *Node, a Rect) {
			if n.Pane != "" {
				in := InsetBox(a, 0)
				if in.W <= 0 || in.H <= 0 {
					t.Fatalf("%s: %s has an empty interior in %v", shape.name, n.Pane, a)
				}
				return
			}
			boxes := ChildBoxRects(n, a)
			if len(boxes) != len(n.Kids) {
				t.Fatalf("%s: %d boxes for %d kids", shape.name, len(boxes), len(n.Kids))
			}
			used := 0
			for i, b := range boxes {
				if n.Dir == "row" {
					if b.X < a.X || b.X+b.W > a.X+a.W || b.Y != a.Y || b.H != a.H {
						t.Fatalf("%s: box %v escapes %v", shape.name, b, a)
					}
					used += b.W
				} else {
					if b.Y < a.Y || b.Y+b.H > a.Y+a.H || b.X != a.X || b.W != a.W {
						t.Fatalf("%s: box %v escapes %v", shape.name, b, a)
					}
					used += b.H
				}
				walk(n.Kids[i], b)
			}
			want := a.W
			if n.Dir != "row" {
				want = a.H
			}
			if used != want {
				t.Fatalf("%s: boxes and pads use %d of %d", shape.name, used, want)
			}
		}
		walk(shape.root, area)

		rects := map[string]Rect{}
		Layout(shape.root, area, 0, rects)
		ids := AllPanes(shape.root)
		for i := 0; i < len(ids); i++ {
			for j := i + 1; j < len(ids); j++ {
				a, b := rects[ids[i]], rects[ids[j]]
				if a.X < b.X+b.W && b.X < a.X+a.W && a.Y < b.Y+b.H && b.Y < a.Y+a.H {
					t.Fatalf("%s: %s and %s overlap: %v %v", shape.name, ids[i], ids[j], a, b)
				}
			}
		}
	}
}

// TestDividerIsAdjacent pins the pane spacing: boxes touch, so the divider is
// the two adjacent border cells and there is no empty gap cell.
func TestDividerIsAdjacent(t *testing.T) {
	area := Rect{X: 0, Y: 0, W: 80, H: 24}
	row := &Node{
		Dir: "row", Sizes: []float64{0.5, 0.5},
		Kids: []*Node{{Pane: "a"}, {Pane: "b"}},
	}
	boxes := ChildBoxRects(row, area)
	if boxes[1].X != boxes[0].X+boxes[0].W {
		t.Fatalf("row boxes are not adjacent: %v", boxes)
	}
	if p := PadRect(row, boxes, 0); p.X != boxes[0].X+boxes[0].W-1 || p.W != 2 {
		t.Fatalf("row divider = %v, want the two border cells", p)
	}

	col := &Node{
		Dir: "col", Sizes: []float64{0.5, 0.5},
		Kids: []*Node{{Pane: "a"}, {Pane: "b"}},
	}
	boxes = ChildBoxRects(col, area)
	if boxes[1].Y != boxes[0].Y+boxes[0].H {
		t.Fatalf("column boxes are not adjacent: %v", boxes)
	}
	if p := PadRect(col, boxes, 0); p.Y != boxes[0].Y+boxes[0].H-1 || p.H != 2 {
		t.Fatalf("column divider = %v, want the two border cells", p)
	}

	// The content rects lose only their own borders, so an 80-wide area gives
	// two 38-cell interiors around four border cells.
	rects := map[string]Rect{}
	Layout(row, area, 0, rects)
	if rects["a"].W != 38 || rects["b"].W != 38 {
		t.Fatalf("interiors = %v, want 38 each", rects)
	}
}

func TestNodeRectMatchesLayout(t *testing.T) {
	for _, shape := range boxShapes() {
		area := Rect{X: 0, Y: 0, W: 80, H: 24}
		rects := map[string]Rect{}
		Layout(shape.root, area, 0, rects)
		walkNodes(shape.root, func(n *Node) {
			got, ok := NodeRect(shape.root, n, area, 0)
			if !ok {
				t.Fatalf("%s: nodeRect missed a node", shape.name)
			}
			if n.Pane != "" {
				if got != rects[n.Pane] {
					t.Fatalf("%s: nodeRect(%s) = %v, layout = %v", shape.name, n.Pane, got, rects[n.Pane])
				}
				return
			}
			if got.W <= 0 || got.H <= 0 {
				t.Fatalf("%s: split area %v", shape.name, got)
			}
		})
	}
}

func TestPaneAreaInset(t *testing.T) {
	area := PaneArea(100, 30)
	if area != (Rect{X: 0, Y: 0, W: 100, H: 29}) {
		t.Fatalf("pane area = %+v", area)
	}
	if PaneArea(3, 4) != (Rect{X: 0, Y: 0, W: 3, H: 3}) {
		t.Fatalf("tiny area = %+v", PaneArea(3, 4))
	}
}

// TestPaneAreaWithTabBar pins the reserve: the tab bar takes the first row to
// the right of the rail, the pane area starts directly below it and loses that
// row from its height, and the status bar keeps the last row.
func TestPaneAreaWithTabBar(t *testing.T) {
	area := PaneAreaForWithTabBar(100, 30, 20)
	if area != (Rect{X: 20, Y: TabBarRows, W: 80, H: 28}) {
		t.Fatalf("pane area with tab bar = %+v", area)
	}
	bar := Rect{X: area.X, Y: area.Y - TabBarRows, W: area.W, H: TabBarRows}
	if bar.Y != 0 || bar.Y+bar.H != area.Y {
		t.Fatalf("tab bar row %+v does not sit above pane area %+v", bar, area)
	}
	if area.Y+area.H != 29 {
		t.Fatalf("pane area reaches row %d, want the row above 29", area.Y+area.H)
	}
	// A screen too short for both clamps to an empty area, not a negative one.
	if got := PaneAreaForWithTabBar(10, 1, 0); got.H < 0 {
		t.Fatalf("short screen height = %d", got.H)
	}
}

// TestPaneBoxesStartBelowTabBar proves every pane box shifts down by the tab
// bar rows and loses them from its height.
func TestPaneBoxesStartBelowTabBar(t *testing.T) {
	root := &Node{Dir: "row", Sizes: []float64{0.5, 0.5},
		Kids: []*Node{{Pane: "a"}, {Pane: "b"}}}
	plain := map[string]Rect{}
	Layout(root, PaneAreaFor(100, 30, 20), 0, plain)
	shifted := map[string]Rect{}
	Layout(root, PaneAreaForWithTabBar(100, 30, 20), 0, shifted)
	for id := range plain {
		want := plain[id]
		want.Y += TabBarRows
		want.H -= TabBarRows
		if shifted[id] != want {
			t.Fatalf("%s box %+v, want %+v", id, shifted[id], want)
		}
		if shifted[id].Y <= TabBarRows {
			t.Fatalf("%s starts at row %d, want below the tab bar row %d", id, shifted[id].Y, TabBarRows)
		}
	}
}

func TestSplitRatio(t *testing.T) {
	root := &Node{Pane: "a"}
	SplitLeaf(root, "a", "right", "b", 0.25)
	rects := map[string]Rect{}
	Layout(root, Rect{X: 0, Y: 0, W: 100, H: 10}, 0, rects)
	if got := rects["a"].W; got < 22 || got > 24 {
		t.Fatalf("existing pane width = %d, want about 23", got)
	}
	if got := rects["b"].W; got < 72 || got > 74 {
		t.Fatalf("new pane width = %d, want about 73", got)
	}
	if rects["a"].W+rects["b"].W+4 != 100 {
		t.Fatalf("sizes do not tile: %+v", rects)
	}
}

func TestSplitAndPrune(t *testing.T) {
	root := &Node{Pane: "a"}
	if !SplitLeaf(root, "a", "right", "b", 0) {
		t.Fatal("split failed")
	}
	if root.Dir != "row" || len(root.Kids) != 2 || root.Kids[1].Pane != "b" {
		t.Fatalf("root %+v", root)
	}
	SplitLeaf(root.Kids[1], "b", "down", "c", 0)
	n, ok := PruneLeaf(root, "b")
	if !ok || len(n.Kids) != 2 || n.Kids[1].Pane != "c" {
		t.Fatalf("prune left %+v", n)
	}
}

// TestInsetBoxPadding proves the content rect clears the border and then the
// padding, and that a box too small for the padding keeps its border and drops
// the padding rather than going empty.
func TestInsetBoxPadding(t *testing.T) {
	box := Rect{X: 2, Y: 3, W: 20, H: 10}
	if got, want := InsetBox(box, 0), (Rect{X: 3, Y: 4, W: 18, H: 8}); got != want {
		t.Fatalf("pad 0 = %+v, want %+v", got, want)
	}
	if got, want := InsetBox(box, 1), (Rect{X: 4, Y: 5, W: 16, H: 6}); got != want {
		t.Fatalf("pad 1 = %+v, want %+v", got, want)
	}
	if got, want := InsetBox(box, 2), (Rect{X: 5, Y: 6, W: 14, H: 4}); got != want {
		t.Fatalf("pad 2 = %+v, want %+v", got, want)
	}
	// A 5-cell box fits a border and one cell of padding, not two.
	if got, want := InsetBox(Rect{X: 0, Y: 0, W: 5, H: 5}, 2), (Rect{X: 1, Y: 1, W: 3, H: 3}); got != want {
		t.Fatalf("pad 2 in a 5-cell box = %+v, want %+v", got, want)
	}
	// A 2-cell box has no room for a border at all.
	if got, want := InsetBox(Rect{X: 0, Y: 0, W: 2, H: 2}, 1), (Rect{X: 0, Y: 0, W: 2, H: 2}); got != want {
		t.Fatalf("pad 1 in a 2-cell box = %+v, want %+v", got, want)
	}
}

// TestLayoutPadding proves the padding reaches every leaf through the tree.
func TestLayoutPadding(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}}
	area := Rect{X: 0, Y: 0, W: 40, H: 10}
	plain := map[string]Rect{}
	Layout(root, area, 0, plain)
	padded := map[string]Rect{}
	Layout(root, area, 1, padded)
	for id := range plain {
		want := plain[id]
		want.X++
		want.Y++
		want.W -= 2
		want.H -= 2
		if padded[id] != want {
			t.Fatalf("%s padded = %+v, want %+v", id, padded[id], want)
		}
	}
}

// sumInts returns the total of a size list.
func sumInts(v []int) int {
	n := 0
	for _, x := range v {
		n += x
	}
	return n
}

// within reports whether inner lies inside outer.
func within(inner, outer Rect) bool {
	return inner.X >= outer.X && inner.Y >= outer.Y &&
		inner.X+inner.W <= outer.X+outer.W &&
		inner.Y+inner.H <= outer.Y+outer.H
}

// checkSizes asserts the SplitSizes contract: an exact sum and a one-cell
// floor whenever the space can hold every child.
func checkSizes(t *testing.T, name string, got []int, k, space int) {
	t.Helper()
	if len(got) != k {
		t.Fatalf("%s: %d sizes for %d kids", name, len(got), k)
	}
	if sumInts(got) != space {
		t.Fatalf("%s: sizes %v sum to %d, want %d", name, got, sumInts(got), space)
	}
	if space < k {
		return
	}
	for i, v := range got {
		if v < 1 {
			t.Fatalf("%s: size %d = %d, want at least 1", name, i, v)
		}
	}
}

// splitNode builds a split with the given weights.
func splitNode(weights []float64) *Node {
	n := &Node{Dir: "row"}
	for range weights {
		n.Kids = append(n.Kids, &Node{Pane: "p"})
	}
	n.Sizes = weights
	return n
}

// TestSplitSizesClamp pins the reconciliation: the sizes sum to space, every
// child keeps at least one cell, and the excess comes off the largest child.
func TestSplitSizesClamp(t *testing.T) {
	cases := []struct {
		name    string
		weights []float64
		space   int
		want    []int
	}{
		{"dominant over ten", []float64{100, 1, 1}, 10, []int{8, 1, 1}},
		{"k2 equal", []float64{1, 1}, 9, []int{5, 4}},
		{"k2 dominant", []float64{100, 1}, 10, []int{9, 1}},
		{"k3 equal", []float64{1, 1, 1}, 10, []int{4, 3, 3}},
		{"k4 equal", []float64{1, 1, 1, 1}, 10, []int{3, 3, 2, 2}},
		{"k5 equal", []float64{1, 1, 1, 1, 1}, 10, []int{2, 2, 2, 2, 2}},
		{"k6 equal", []float64{1, 1, 1, 1, 1, 1}, 10, []int{2, 2, 2, 2, 1, 1}},
		{"one dominant weight", []float64{10, 1, 1}, 12, []int{10, 1, 1}},
		{"space equals k equal", []float64{1, 1, 1}, 3, []int{1, 1, 1}},
		{"space equals k dominant", []float64{100, 1, 1}, 3, []int{1, 1, 1}},
		{"space far above weights", []float64{1, 1, 1}, 60, []int{20, 20, 20}},
		{"space far above dominant", []float64{100, 1, 1}, 60, []int{58, 1, 1}},
		{"no weights", []float64{1, 1, 1}, 7, []int{3, 2, 2}},
	}
	for _, c := range cases {
		got := SplitSizes(splitNode(c.weights), c.space)
		checkSizes(t, c.name, got, len(c.weights), c.space)
		if c.want == nil {
			continue
		}
		if len(got) != len(c.want) {
			t.Fatalf("%s: sizes %v, want %v", c.name, got, c.want)
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Fatalf("%s: sizes %v, want %v", c.name, got, c.want)
			}
		}
	}
	// A split without weights divides equally.
	none := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}
	checkSizes(t, "absent sizes", SplitSizes(none, 7), 3, 7)
}

// TestSplitSizesClampSweep proves the contract holds for every child count,
// weight shape and space in the range a terminal can produce.
func TestSplitSizesClampSweep(t *testing.T) {
	for k := 2; k <= 6; k++ {
		weights := map[string][]float64{
			"equal":     make([]float64, k),
			"dominant":  make([]float64, k),
			"ramp up":   make([]float64, k),
			"ramp down": make([]float64, k),
			"alternate": make([]float64, k),
		}
		for i := 0; i < k; i++ {
			weights["equal"][i] = 1
			weights["dominant"][i] = 1
			weights["ramp up"][i] = float64(i + 1)
			weights["ramp down"][i] = float64(k - i)
			weights["alternate"][i] = 1 + float64(i%2)*9
		}
		weights["dominant"][0] = 1000
		for name, w := range weights {
			n := splitNode(w)
			for space := k; space <= 60; space++ {
				got := SplitSizes(n, space)
				checkSizes(t, name, got, k, space)
			}
		}
	}
}

// TestLayoutChildrenInsideParent proves every child box stays inside its
// parent's area, for the shapes the tree can take and for a split that needs
// the clamp.
func TestLayoutChildrenInsideParent(t *testing.T) {
	leaf := func(id string) *Node { return &Node{Pane: id} }
	shapes := append([]struct {
		name string
		root *Node
	}{}, boxShapes()...)
	shapes = append(shapes,
		struct {
			name string
			root *Node
		}{"row3 dominant", &Node{Dir: "row", Sizes: []float64{100, 1, 1},
			Kids: []*Node{leaf("a"), leaf("b"), leaf("c")}}},
		struct {
			name string
			root *Node
		}{"col3 dominant", &Node{Dir: "col", Sizes: []float64{100, 1, 1},
			Kids: []*Node{leaf("a"), leaf("b"), leaf("c")}}},
		struct {
			name string
			root *Node
		}{"mixed dominant", &Node{Dir: "row", Sizes: []float64{100, 1},
			Kids: []*Node{leaf("a"), &Node{Dir: "col", Sizes: []float64{100, 1},
				Kids: []*Node{leaf("b"), leaf("c")}}}}},
	)
	areas := []Rect{
		{X: 0, Y: 0, W: 80, H: 24},
		{X: 3, Y: 1, W: 12, H: 6},
	}
	for _, shape := range shapes {
		for _, area := range areas {
			rects := map[string]Rect{}
			Layout(shape.root, area, 0, rects)
			walkNodes(shape.root, func(n *Node) {
				if n.Pane != "" {
					if r := rects[n.Pane]; !within(r, area) {
						t.Fatalf("%s: pane %s %v escapes %v", shape.name, n.Pane, r, area)
					}
					return
				}
				parent, ok := NodeRect(shape.root, n, area, 0)
				if !ok {
					t.Fatalf("%s: parent rect missing", shape.name)
				}
				for _, kid := range n.Kids {
					got, ok := NodeRect(shape.root, kid, area, 0)
					if !ok {
						t.Fatalf("%s: child rect missing", shape.name)
					}
					if !within(got, parent) {
						t.Fatalf("%s: child %v escapes parent %v", shape.name, got, parent)
					}
				}
				boxes := ChildBoxRects(n, parent)
				sum := 0
				for i, b := range boxes {
					if !within(b, parent) {
						t.Fatalf("%s: box %v escapes parent %v", shape.name, b, parent)
					}
					if n.Dir == "row" {
						sum += b.W
					} else {
						sum += b.H
					}
					if got := rects[n.Kids[i].Pane]; n.Kids[i].Pane != "" && !within(got, b) {
						t.Fatalf("%s: pane %s %v escapes box %v", shape.name, n.Kids[i].Pane, got, b)
					}
				}
				want := parent.W
				if n.Dir != "row" {
					want = parent.H
				}
				if sum != want {
					t.Fatalf("%s: boxes use %d of %d", shape.name, sum, want)
				}
			})
		}
	}
}

// noSingleKidNode reports whether every split in the tree holds at least two
// kids, so no node ever holds exactly one.
func noSingleKidNode(n *Node) bool {
	if n == nil {
		return true
	}
	if n.Pane != "" {
		return true
	}
	if len(n.Kids) < 2 {
		return false
	}
	for _, k := range n.Kids {
		if !noSingleKidNode(k) {
			return false
		}
	}
	return true
}

// sameSet reports whether two id lists hold exactly the same multisets.
func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]int{}
	for _, id := range a {
		m[id]++
	}
	for _, id := range b {
		m[id]--
		if m[id] < 0 {
			return false
		}
	}
	return true
}

// parentSplit returns the split node whose Kids directly hold the leaf id.
func parentSplit(n *Node, id string) *Node {
	if n == nil || n.Pane != "" {
		return nil
	}
	for _, k := range n.Kids {
		if k.Pane == id {
			return n
		}
	}
	for _, k := range n.Kids {
		if p := parentSplit(k, id); p != nil {
			return p
		}
	}
	return nil
}

// TestSwapKeepsRects proves a swap trades the two ids in place: every pane
// keeps its rectangle and the tree shape is untouched.
func TestSwapKeepsRects(t *testing.T) {
	root := &Node{Dir: "row", Sizes: []float64{0.2, 0.8}, Kids: []*Node{
		{Pane: "a"},
		{Dir: "col", Sizes: []float64{0.25, 0.75}, Kids: []*Node{
			{Pane: "b"}, {Pane: "c"},
		}},
	}}
	area := Rect{X: 0, Y: 0, W: 100, H: 24}
	before := map[string]Rect{}
	Layout(root, area, 0, before)
	sorted := AllPanes(root)

	if !Swap(root, "b", "c") {
		t.Fatal("swap failed")
	}
	if !noSingleKidNode(root) {
		t.Fatal("a swap created a single-kid split")
	}
	if !sameSet(AllPanes(root), sorted) {
		t.Fatalf("a swap changed the pane set: %v", AllPanes(root))
	}
	afterRects := map[string]Rect{}
	Layout(root, area, 0, afterRects)
	for id, r := range before {
		got := afterRects[id]
		switch id {
		case "b":
			if got != before["c"] {
				t.Fatalf("after the swap b took rect %v, want c's %v", got, before["c"])
			}
		case "c":
			if got != before["b"] {
				t.Fatalf("after the swap c took rect %v, want b's %v", got, before["b"])
			}
		default:
			if got != r {
				t.Fatalf("%s rect moved: %v -> %v", id, r, got)
			}
		}
	}
}

// TestSwapSelfAndBack pins the no-op edges: swapping a leaf with itself
// leaves the tree alone, and two swaps restore the original ids.
func TestSwapSelfAndBack(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}}
	if !Swap(root, "a", "a") {
		t.Fatal("swapping a leaf with itself returned false")
	}
	if got := AllPanes(root); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("a self-swap changed the tree: %v", got)
	}
	if !Swap(root, "a", "b") {
		t.Fatal("the first swap of a round trip failed")
	}
	if !Swap(root, "a", "b") {
		t.Fatal("the second swap of a round trip failed")
	}
	if got := AllPanes(root); got[0] != "a" || got[1] != "b" {
		t.Fatalf("a round-trip swap changed the tree: %v", got)
	}
}

// TestSwapUnknown pins the false cases: an id that is not a leaf in the tree
// refuses the swap and leaves the tree alone.
func TestSwapUnknown(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}}
	if Swap(root, "a", "ghost") || Swap(root, "ghost", "b") || Swap(root, "ghost", "ghost2") {
		t.Fatal("a swap naming a missing pane returned true")
	}
	if got := AllPanes(root); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("a refused swap changed the tree: %v", got)
	}
	if Swap(nil, "a", "b") {
		t.Fatal("a swap on a nil tree returned true")
	}
}

// TestMoveFromDeepLeaf moves a top-level leaf to the edge of a pane deep in
// the tree, in all four directions, and pins where the moved pane lands.
func TestMoveFromDeepLeaf(t *testing.T) {
	mk := func() *Node {
		return &Node{Dir: "row", Kids: []*Node{
			{Pane: "a"},
			{Dir: "col", Kids: []*Node{
				{Pane: "b"},
				{Dir: "col", Kids: []*Node{{Pane: "c"}, {Pane: "t"}}},
			}},
		}}
	}
	cases := []struct {
		dir     string
		wantDir string
		side    int // 1 = moved pane after target, -1 = before
	}{
		{"right", "row", 1},
		{"left", "row", -1},
		{"down", "col", 1},
		{"up", "col", -1},
	}
	for _, c := range cases {
		root := mk()
		if !Move(root, "a", "t", c.dir) {
			t.Fatalf("move %s failed", c.dir)
		}
		if !noSingleKidNode(root) {
			t.Fatalf("move %s left a single-kid split", c.dir)
		}
		if !sameSet(AllPanes(root), []string{"a", "b", "c", "t"}) {
			t.Fatalf("move %s changed the pane set: %v", c.dir, AllPanes(root))
		}
		p := parentSplit(root, "t")
		if p == nil || p.Dir != c.wantDir {
			t.Fatalf("move %s: target's parent = %+v, want a %s split", c.dir, p, c.wantDir)
		}
		at := -1
		for i, k := range p.Kids {
			if k.Pane == "t" {
				at = i
			}
		}
		if at < 0 || at+c.side < 0 || at+c.side >= len(p.Kids) || p.Kids[at+c.side].Pane != "a" {
			t.Fatalf("move %s: %q is not %s of %q in %+v", c.dir, "a", c.dir, "t", p.Kids)
		}
	}
}

// TestMoveCollapse proves the collapse rule after every move: moving a pane
// never leaves a node holding exactly one kid, for the shapes the prune
// creates.
func TestMoveCollapse(t *testing.T) {
	leaf := func(id string) *Node { return &Node{Pane: id} }
	row := func(kids ...*Node) *Node { return &Node{Dir: "row", Kids: kids} }
	col := func(kids ...*Node) *Node { return &Node{Dir: "col", Kids: kids} }
	cases := []struct {
		name string
		root *Node
		id   string
		tgt  string
		dir  string
		want []string
	}{
		{"siblings collapse the root", col(leaf("a"), leaf("t")), "a", "t", "right", []string{"t", "a"}},
		{"row sibling", row(leaf("a"), leaf("t")), "a", "t", "down", []string{"t", "a"}},
		{"target under the chain", row(leaf("a"), col(leaf("b"), leaf("t"))), "a", "t", "right", []string{"b", "t", "a"}},
		{"moved pane's parent collapses", row(col(leaf("a"), leaf("b")), leaf("t")), "b", "t", "right", []string{"a", "t", "b"}},
		{"deep target keeps its split", col(row(leaf("a"), leaf("b")), col(leaf("t"), leaf("c"))), "a", "t", "left", []string{"b", "a", "t", "c"}},
	}
	for _, c := range cases {
		if !Move(c.root, c.id, c.tgt, c.dir) {
			t.Fatalf("%s: move failed", c.name)
		}
		if !noSingleKidNode(c.root) {
			t.Fatalf("%s: a move left a single-kid split", c.name)
		}
		if got := AllPanes(c.root); !sameSet(got, c.want) || len(got) != len(c.want) {
			t.Fatalf("%s: panes %v, want %v", c.name, got, c.want)
		}
	}
}

// TestMoveUnknown pins the false cases: a missing id, a target outside the
// tree and a nil tree all refuse the move without touching it. Moving a pane
// to its own edge is a no-op.
func TestMoveUnknown(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}}
	if Move(root, "a", "ghost", "right") {
		t.Fatal("a move to a missing target returned true")
	}
	if Move(root, "ghost", "b", "right") {
		t.Fatal("a move of a missing pane returned true")
	}
	if Move(nil, "a", "b", "right") {
		t.Fatal("a move on a nil tree returned true")
	}
	if got := AllPanes(root); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("a refused move changed the tree: %v", got)
	}
	if !Move(root, "a", "a", "right") {
		t.Fatal("a move to its own edge returned false")
	}
	if got := AllPanes(root); got[0] != "a" || got[1] != "b" {
		t.Fatalf("a no-op move changed the tree: %v", got)
	}
}

// presetNames are the five layouts ApplyPreset builds.
var presetNames = []string{
	"even-horizontal", "even-vertical",
	"main-horizontal", "main-vertical", "tiled",
}

// TestApplyPreset runs every preset on 2, 3, 5 and 7 panes and asserts the
// contract: the tree returns the ids in the exact order given, the rectangles
// tile the area without an overlap or an empty pane, and the pane set never
// gains or loses an id.
func TestApplyPreset(t *testing.T) {
	for _, n := range []int{2, 3, 5, 7} {
		ids := make([]string, n)
		for i := range ids {
			ids[i] = fmt.Sprintf("p%d", i)
		}
		kids := make([]*Node, n)
		for i, id := range ids {
			kids[i] = &Node{Pane: id}
		}
		old := &Node{Dir: "col", Kids: kids}
		for _, name := range presetNames {
			root, ok := ApplyPreset(old, name, ids, 80, 24)
			if !ok {
				t.Fatalf("%s on %d panes failed", name, n)
			}
			got := AllPanes(root)
			if len(got) != len(ids) {
				t.Fatalf("%s on %d panes holds %v, want exactly %v", name, n, got, ids)
			}
			for i := range got {
				if got[i] != ids[i] {
					t.Fatalf("%s on %d panes order = %v, want %v", name, n, got, ids)
				}
			}
			area := Rect{X: 0, Y: 0, W: 80, H: 24}
			rects := map[string]Rect{}
			Layout(root, area, 0, rects)
			if len(rects) != n {
				t.Fatalf("%s on %d panes laid out %d rects", name, n, len(rects))
			}
			seen := map[[2]int]string{}
			for id, r := range rects {
				if r.W <= 0 || r.H <= 0 {
					t.Fatalf("%s on %d panes: %s has empty rect %+v", name, n, id, r)
				}
				if !within(r, area) {
					t.Fatalf("%s on %d panes: %s rect %+v escapes %+v", name, n, id, r, area)
				}
				for y := r.Y; y < r.Y+r.H; y++ {
					for x := r.X; x < r.X+r.W; x++ {
						if prev, ok := seen[[2]int{x, y}]; ok {
							t.Fatalf("%s on %d panes: %s and %s overlap at %d,%d", name, n, prev, id, x, y)
						}
						seen[[2]int{x, y}] = id
					}
				}
			}
		}
	}
}

// TestApplyPresetUnknownName pins the one false case the brief names: a name
// outside the five is refused without touching anything.
func TestApplyPresetUnknownName(t *testing.T) {
	old := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}}
	if root, ok := ApplyPreset(old, "diagonal", []string{"a", "b"}, 80, 24); ok || root != nil {
		t.Fatalf("unknown name = %+v, %v, want nil, false", root, ok)
	}
}

// TestApplyPresetPaneSet pins the preservation rule: a set that drops a pane,
// duplicates one, or names a pane the tree does not hold is refused, so
// ApplyPreset can never lose or gain a pane.
func TestApplyPresetPaneSet(t *testing.T) {
	old := &Node{Dir: "col", Kids: []*Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}
	for _, name := range presetNames {
		if root, ok := ApplyPreset(old, name, []string{"a", "b"}, 80, 24); ok || root != nil {
			t.Fatalf("%s dropped a pane = %+v, %v, want nil, false", name, root, ok)
		}
		if root, ok := ApplyPreset(old, name, []string{"a", "b", "b"}, 80, 24); ok || root != nil {
			t.Fatalf("%s duplicated a pane = %+v, %v, want nil, false", name, root, ok)
		}
		if root, ok := ApplyPreset(old, name, []string{"a", "b", "ghost"}, 80, 24); ok || root != nil {
			t.Fatalf("%s added a pane = %+v, %v, want nil, false", name, root, ok)
		}
	}
}

// TestApplyPresetMainShape pins the main geometries: the main pane holds half
// the split's space and the rest stack in the perpendicular direction, so the
// main pane is strictly larger than any stacked sibling once the stack has
// more than one pane.
func TestApplyPresetMainShape(t *testing.T) {
	ids := []string{"m", "a", "b", "c"}
	old := &Node{Dir: "row", Kids: []*Node{{Pane: "m"}, {Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}
	vertical, ok := ApplyPreset(old, "main-vertical", ids, 80, 24)
	if !ok {
		t.Fatal("main-vertical failed")
	}
	if vertical.Dir != "row" || len(vertical.Kids) != 2 || vertical.Kids[0].Pane != "m" {
		t.Fatalf("main-vertical root %+v, want row {main, rest}", vertical)
	}
	if rest := vertical.Kids[1]; rest.Dir != "col" || len(rest.Kids) != 3 {
		t.Fatalf("main-vertical rest %+v, want a column of three", rest)
	}
	horizontal, ok := ApplyPreset(old, "main-horizontal", ids, 80, 24)
	if !ok {
		t.Fatal("main-horizontal failed")
	}
	if horizontal.Dir != "col" || len(horizontal.Kids) != 2 || horizontal.Kids[0].Pane != "m" {
		t.Fatalf("main-horizontal root %+v, want col {main, rest}", horizontal)
	}
	if rest := horizontal.Kids[1]; rest.Dir != "row" || len(rest.Kids) != 3 {
		t.Fatalf("main-horizontal rest %+v, want a row of three", rest)
	}
	rects := map[string]Rect{}
	Layout(vertical, Rect{X: 0, Y: 0, W: 80, H: 24}, 0, rects)
	// The main pane owns the whole split's height; every stacked pane shares
	// the right column, so the main pane is strictly the larger rectangle.
	if rects["m"].H <= rects["a"].H || rects["m"].W*rects["m"].H <= rects["a"].W*rects["a"].H {
		t.Fatalf("main pane %+v is not larger than a stacked pane %+v", rects["m"], rects["a"])
	}
}

// TestApplyPresetTiledGrid pins the balanced grid on an unfactorable count:
// the panes fill row-major, the last row keeps full-width cells, and every
// cell holds a pane.
func TestApplyPresetTiledGrid(t *testing.T) {
	ids := []string{"a", "b", "c", "d", "e"}
	old := &Node{Dir: "col", Kids: []*Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}, {Pane: "d"}, {Pane: "e"}}}
	root, ok := ApplyPreset(old, "tiled", ids, 80, 24)
	if !ok {
		t.Fatal("tiled failed")
	}
	// 80x24 is 3.3:1, so five panes want two rows of three and two.
	if len(root.Kids) != 2 || root.Kids[0].Dir != "row" || len(root.Kids[0].Kids) != 3 || len(root.Kids[1].Kids) != 2 {
		t.Fatalf("tiled root %+v, want a column of a 3-row and a 2-row", root)
	}
	if got := AllPanes(root); len(got) != 5 || got[0] != "a" || got[4] != "e" {
		t.Fatalf("tiled order = %v, want row-major a..e", got)
	}
}

// TestMiniRectsMatchesApplyPreset pins the miniature preview to the real
// geometry: at a known size, the rects two named presets produce are the rects
// ApplyPreset walked to over the same ids, at the same area and no padding.
func TestMiniRectsMatchesApplyPreset(t *testing.T) {
	ids := []string{"a", "b", "c"}
	root := &Node{Dir: "col", Kids: []*Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}
	area := Rect{X: 0, Y: 0, W: 40, H: 14}
	for _, name := range []string{"even-horizontal", "tiled"} {
		got, ok := MiniRects(root, area, ids, name)
		if !ok {
			t.Fatalf("MiniRects %s failed", name)
		}
		tree, ok := ApplyPreset(root, name, ids, area.W, area.H)
		if !ok {
			t.Fatalf("ApplyPreset %s failed", name)
		}
		want := map[string]Rect{}
		Layout(tree, area, 0, want)
		for id, r := range want {
			if got[id] != r {
				t.Fatalf("%s pane %s = %+v, want %+v", name, id, got[id], r)
			}
		}
		if len(got) != len(want) {
			t.Fatalf("%s placed %d panes, want %d", name, len(got), len(want))
		}
	}
}

// TestMiniRectsCustomWalksTheTree proves an empty name previews the tree as it
// stands, and that a pane the tree does not hold refuses.
func TestMiniRectsCustomWalksTheTree(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{
		{Pane: "a"},
		{Dir: "col", Sizes: []float64{2, 1}, Kids: []*Node{{Pane: "b"}, {Pane: "c"}}},
	}}
	got, ok := MiniRects(root, Rect{W: 30, H: 10}, []string{"a", "b", "c"}, "")
	if !ok {
		t.Fatal("custom MiniRects failed")
	}
	want := map[string]Rect{}
	Layout(root, Rect{W: 30, H: 10}, 0, want)
	if got["a"] != want["a"] || got["c"] != want["c"] {
		t.Fatalf("custom rects = %+v, want %+v", got, want)
	}
	// The caller names the ids; a stale id refuses rather than previewing a
	// pane the window no longer holds.
	if _, ok := MiniRects(root, Rect{W: 30, H: 10}, []string{"a", "b", "z"}, ""); ok {
		t.Fatal("a pane outside the tree did not refuse")
	}
	if _, ok := MiniRects(root, Rect{W: 30, H: 10}, []string{"a"}, ""); ok {
		t.Fatal("a short pane list did not refuse")
	}
}

// TestPruneLeafCollapses is the shelve contract on the tree: the prune removes
// one leaf and returns the root the caller must keep, collapsing a parent left
// with one kid into that kid. A leaf root prunes to nil, which is the signal
// that the tree is gone.
func TestPruneLeafCollapses(t *testing.T) {
	tests := []struct {
		name  string
		root  *Node
		leaf  string
		want  []string
		nil   bool
		found bool
	}{
		{
			name:  "leaf root",
			root:  &Node{Pane: "a"},
			leaf:  "a",
			nil:   true,
			found: true,
		},
		{
			name:  "two kids collapse to the survivor",
			root:  &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}},
			leaf:  "a",
			want:  []string{"b"},
			found: true,
		},
		{
			name: "three kids keep the split",
			root: &Node{Dir: "row", Sizes: []float64{0.5, 0.25, 0.25},
				Kids: []*Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}},
			leaf:  "b",
			want:  []string{"a", "c"},
			found: true,
		},
		{
			name: "nested collapse reaches the tree root",
			root: &Node{Dir: "row", Kids: []*Node{
				{Pane: "a"},
				{Dir: "col", Kids: []*Node{{Pane: "b"}, {Pane: "c"}}},
			}},
			leaf:  "b",
			want:  []string{"a", "c"},
			found: true,
		},
		{
			name:  "a leaf the tree does not hold",
			root:  &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}}},
			leaf:  "zz",
			want:  []string{"a", "b"},
			found: false,
		},
		{
			name:  "nil tree",
			root:  nil,
			leaf:  "a",
			want:  nil,
			found: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			n, ok := PruneLeaf(tc.root, tc.leaf)
			if ok != tc.found {
				t.Fatalf("found = %v, want %v", ok, tc.found)
			}
			if tc.nil {
				if n != nil {
					t.Fatalf("prune left %+v, want no tree", n)
				}
				return
			}
			got := AllPanes(n)
			if len(got) != len(tc.want) {
				t.Fatalf("panes = %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Fatalf("panes = %v, want %v", got, tc.want)
				}
			}
			// No node may be left holding exactly one kid.
			var walk func(*Node) bool
			walk = func(nd *Node) bool {
				if nd == nil {
					return true
				}
				if nd.Pane == "" && len(nd.Kids) == 1 {
					return false
				}
				for _, k := range nd.Kids {
					if !walk(k) {
						return false
					}
				}
				return true
			}
			if !walk(n) {
				t.Fatalf("prune left a parent with one kid: %+v", n)
			}
		})
	}
}

// TestCollapsedRailWidth pins the thin rail's width: five content cells, the
// project bar, the agent mark, the git cell, the state glyph and the question
// badge, and the grip strip. The one cell the badge costs is the whole point of
// the width, so a rail that stops short of it is the wrong rail.
func TestCollapsedRailWidth(t *testing.T) {
	if CollapsedRail != 6 {
		t.Fatalf("CollapsedRail = %d, want six: five content cells and the grip strip", CollapsedRail)
	}
	if !RailCompact(CollapsedRail) {
		t.Fatalf("a %d cell rail is not the thin rail", CollapsedRail)
	}
	if RailCompact(CollapsedRail + 1) {
		t.Fatalf("a %d cell rail is the thin rail", CollapsedRail+1)
	}
	if RailCompact(0) {
		t.Fatalf("a hidden rail is the thin rail")
	}
	// The thin rail leaves the pane area every cell it takes.
	area := PaneAreaFor(80, 24, CollapsedRail)
	if area.X != CollapsedRail {
		t.Fatalf("the pane area starts at %d with the thin rail, want %d", area.X, CollapsedRail)
	}
}

// TestEffectiveRailLiftsAStoredThinWidth is the migration rule for a rail stored
// as a width: a build whose thin rail was narrower saved four, and four must
// open as today's thin rail rather than a rail too narrow to paint one. Zero
// stays hidden and a width at or above the thin rail is untouched.
func TestEffectiveRailLiftsAStoredThinWidth(t *testing.T) {
	const cols = 120
	for _, tc := range []struct {
		name string
		rail int
		want int
	}{
		{"a stored four", 4, CollapsedRail},
		{"a stored five", 5, CollapsedRail},
		{"a stored six", 6, CollapsedRail},
		{"one below the thin rail", CollapsedRail - 1, CollapsedRail},
		{"one above the thin rail", CollapsedRail + 1, CollapsedRail + 1},
		{"the default", DefaultRail, DefaultRail},
		{"hidden", 0, 0},
		{"a negative width", -4, 0},
		{"past the screen", 400, MaxRail(cols)},
	} {
		if got := EffectiveRail(cols, tc.rail); got != tc.want {
			t.Fatalf("%s: EffectiveRail(%d, %d) = %d, want %d", tc.name, cols, tc.rail, got, tc.want)
		}
	}
	// A stored four is the thin rail after the clamp: five content cells and
	// the grip strip, not the three cells an old build painted.
	for _, stored := range []int{4, 5, 6} {
		got := EffectiveRail(cols, stored)
		if !RailCompact(got) {
			t.Fatalf("a stored %d opened as %d, which is not the thin rail", stored, got)
		}
		if got < CollapsedRail {
			t.Fatalf("a stored %d opened as %d, narrower than the thin rail", stored, got)
		}
	}
	// A screen too narrow for the thin rail gets what it can give, and the rail
	// stays the thin one so nothing paints a name into three cells.
	narrow := EffectiveRail(12, 4)
	if narrow != MaxRail(12) || !RailCompact(narrow) {
		t.Fatalf("a four cell rail on a twelve column screen = %d, want the thin rail clamped to %d",
			narrow, MaxRail(12))
	}
	// A capped rail pays the grip strip out of its width, and what is left is
	// the fewest content cells the thin row paints: the project bar, the agent
	// mark and the state. The state is the last cell the row gives up, so no
	// rail a client can open leaves the row silent about how the pane is doing.
	if content := narrow - 1; content < 3 {
		t.Fatalf("a capped rail of %d cells leaves %d content cells, fewer than the bar, the agent mark and the state need",
			narrow, content)
	}
}

// TestStripColWidth pins the one width rule: a share of the view width, a
// percent, rounded down, and never under the floor. The default share fills the
// view with one column, a share past either end clamps, and the width is never
// zero or negative however narrow the view.
func TestStripColWidth(t *testing.T) {
	for _, tc := range []struct {
		name  string
		view  int
		share int
		want  int
	}{
		{"the default share fills the view", 100, DefaultColShare, 100},
		{"the default share of a 200 column view", 200, DefaultColShare, 200},
		{"half the view", 100, 50, 50},
		{"half an odd view rounds down", 101, 50, 50},
		{"one percent of a 100 column view", 100, 1, MinColWidth},
		{"a narrow view under the floor", 12, 100, MinColWidth},
		{"a share past the ceiling clamps", 100, 150, 100},
		{"a zero share clamps to one percent", 100, 0, MinColWidth},
		{"a negative share clamps to one percent", 100, -50, MinColWidth},
		{"a one percent share of a wide view", 3000, 1, 30},
		{"a zero view", 0, 100, MinColWidth},
		{"a negative view", -20, 100, MinColWidth},
	} {
		got := ColWidth(tc.view, tc.share)
		if got != tc.want {
			t.Fatalf("%s: ColWidth(%d, %d) = %d, want %d", tc.name, tc.view, tc.share, got, tc.want)
		}
		if got < MinColWidth {
			t.Fatalf("%s: ColWidth(%d, %d) = %d, under the floor %d", tc.name, tc.view, tc.share, got, MinColWidth)
		}
	}
	// An omitted share is the default: the call the client makes when it reads
	// its columns off the rects alone.
	if got := ColWidth(100); got != 100 {
		t.Fatalf("ColWidth(100) = %d, want the default share's whole view", got)
	}
	if DefaultColShare != 100 || MinColWidth != 24 {
		t.Fatalf("the rule's constants changed: default share %d, floor %d", DefaultColShare, MinColWidth)
	}
	// A new strip takes the rule for every column and the one cell gap.
	s := NewStrip([]string{"a", "b", "c"}, 60)
	if len(s.Panes) != 3 || len(s.Widths) != 3 {
		t.Fatalf("strip %+v", s)
	}
	for i, w := range s.Widths {
		if w != 60 {
			t.Fatalf("column %d is %d wide, want the whole 60 wide view", i, w)
		}
	}
	if s.Gap != StripGap {
		t.Fatalf("strip gap = %d, want the one cell visible gap", s.Gap)
	}
	// A strip built with no share names none: zero reads as the default, so the
	// json field stays omitted and a strip off the wire at zero still fills the
	// view.
	if s.Share != 0 {
		t.Fatalf("a strip built with no share named holds %d, want zero, the default", s.Share)
	}
	if got := shareOf(s); got != DefaultColShare {
		t.Fatalf("a strip at share zero reads as %d, want the default %d", got, DefaultColShare)
	}
	if StripGap != 1 {
		t.Fatalf("StripGap = %d, want the one cell visible gap two adjacent boxes make", StripGap)
	}
	// A named share lands on the strip and sizes every column.
	half := NewStrip([]string{"a", "b"}, 100, 50)
	if half.Share != 50 {
		t.Fatalf("the strip holds share %d, want 50", half.Share)
	}
	for i, w := range half.Widths {
		if w != 50 {
			t.Fatalf("column %d is %d wide at share 50, want 50", i, w)
		}
	}
	// A strip with no widths in it falls back to the rule at its own share.
	held := Strip{Panes: []string{"a"}, Gap: StripGap, Share: 50}
	rects := map[string]Rect{}
	StripRects(held, Rect{W: 100, H: 10}, held.Gap, 0, rects)
	if box := BoxRect(rects["a"], 1); box.W != 50 {
		t.Fatalf("a strip holding share 50 laid its column %d wide, want 50", box.W)
	}
}

// TestStripShareJSON pins the share on the wire: a strip with a share carries
// it, a strip at the default omits it because zero reads as the default.
func TestStripShareJSON(t *testing.T) {
	b, err := json.Marshal(NewStrip([]string{"a", "b"}, 100))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(b), "share") {
		t.Fatalf("a default share landed on the wire: %s", b)
	}
	b, err = json.Marshal(NewStrip([]string{"a", "b"}, 100, 50))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(b), `"share":50`) {
		t.Fatalf("a named share did not land on the wire: %s", b)
	}
	var got Strip
	if err := json.Unmarshal([]byte(`{"panes":["a"],"share":50}`), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if shareOf(got) != 50 {
		t.Fatalf("a strip sent with share 50 reads as %d", shareOf(got))
	}
	// A strip off the wire with no share field still fills the view.
	var bare Strip
	if err := json.Unmarshal([]byte(`{"panes":["a"]}`), &bare); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got := ColWidth(100, shareOf(bare)); got != 100 {
		t.Fatalf("a strip sent with no share laid its column %d wide, want the whole view", got)
	}
}

// TestStripRectsAdvance covers the geometry: every column spans the full area
// height, the content rect sits inside its column, and X advances by width plus
// gap. A column off either side of the view still gets its rect.
func TestStripRectsAdvance(t *testing.T) {
	panes := []string{"a", "b", "c", "d", "e"}
	s := NewStrip(panes, 100)
	gap := s.Gap
	area := Rect{X: 0, Y: 1, W: 100, H: 28}

	check := func(name string, off int) {
		rects := map[string]Rect{}
		StripRects(s, area, gap, off, rects)
		if len(rects) != len(panes) {
			t.Fatalf("%s: %d rects, want %d", name, len(rects), len(panes))
		}
		colX := area.X - off
		for i, id := range panes {
			r := rects[id]
			box := BoxRect(r, 1)
			if box.X != colX {
				t.Fatalf("%s: %s starts at %d, want its column at %d", name, id, box.X, colX)
			}
			if box.W != s.Widths[i] {
				t.Fatalf("%s: %s column is %d wide, want %d", name, id, box.W, s.Widths[i])
			}
			// Every rect inside its column, and the column itself spanning the
			// whole area height.
			if r.X < box.X || r.X+r.W > box.X+box.W {
				t.Fatalf("%s: %s rect %+v spills out of its column %+v", name, id, r, box)
			}
			if box.Y != area.Y || box.H != area.H {
				t.Fatalf("%s: %s column spans Y=%d H=%d, want the area's Y=%d H=%d", name, id, box.Y, box.H, area.Y, area.H)
			}
			colX += s.Widths[i] + gap
		}
	}

	for _, off := range []int{0, 60} {
		check(fmt.Sprintf("off %d", off), off)
	}
	// A five column strip at the default share in a 100 wide view: every column
	// box is the whole 100 wide, the content rect inside it is 98, and each
	// column starts one gap past the last.
	rects := map[string]Rect{}
	StripRects(s, area, gap, 0, rects)
	for i, id := range panes {
		box := BoxRect(rects[id], 1)
		if box.W != 100 {
			t.Fatalf("column %d (%s) is %d wide, want the whole 100 wide view", i, id, box.W)
		}
		if box.X != i*(100+gap) {
			t.Fatalf("column %d (%s) starts at %d, want %d", i, id, box.X, i*(100+gap))
		}
		if got := rects[id].W; got != 98 {
			t.Fatalf("column %d (%s) content rect is %d wide, want 98: %+v", i, id, got, rects[id])
		}
		if rects[id].X != box.X+1 {
			t.Fatalf("column %d (%s) content starts at %d, want one cell inside its box at %d",
				i, id, rects[id].X, box.X+1)
		}
	}
	// Off the end: the columns left of the view keep a negative X, the ones
	// past the view keep an X beyond it, and every one still has its rect.
	end := StripPan(1<<20, StripWidth(s, gap), area.W)
	check(fmt.Sprintf("clamped off %d", end), end)
	StripRects(s, area, gap, end, rects)
	if first := BoxRect(rects[panes[0]], 1); first.X+first.W > area.X {
		t.Fatalf("at the end of the strip the first column is still in view: %+v", first)
	}
	if last := BoxRect(rects[panes[len(panes)-1]], 1); last.X+last.W != area.X+area.W {
		t.Fatalf("at the end of the strip the last column ends at %d, want the view's right edge %d: %+v",
			last.X+last.W, area.X+area.W, last)
	}
	// A nil map is a no-op rather than a panic.
	StripRects(s, area, gap, 0, nil)
}

// TestStripWidthAndPan pins the strip total and both clamp ends at the default
// share, where one column is the whole view.
func TestStripWidthAndPan(t *testing.T) {
	s := NewStrip([]string{"a", "b", "c", "d", "e"}, 100)
	gap := s.Gap
	total := StripWidth(s, gap)
	if want := 5*100 + 4*gap; total != want {
		t.Fatalf("StripWidth = %d, want %d", total, want)
	}
	if total != 504 {
		t.Fatalf("a five column strip of full width columns is %d wide, want 504", total)
	}
	if s.Widths[0] != 100 {
		t.Fatalf("a column of a 100 wide view is %d wide, want the whole 100", s.Widths[0])
	}
	if got := StripWidth(Strip{}, gap); got != 0 {
		t.Fatalf("an empty strip is %d wide, want 0", got)
	}
	view := 100
	hi := total - view
	if hi != 404 {
		t.Fatalf("the clamp of a five column strip in a 100 wide view is %d, want 404", hi)
	}
	for _, tc := range []struct {
		name string
		off  int
		want int
	}{
		{"zero", 0, 0},
		{"inside", 101, 101},
		{"the far end", hi, hi},
		{"past the far end", hi + 500, hi},
		{"a huge offset", 1 << 30, hi},
		{"negative", -40, 0},
		{"very negative", -(1 << 30), 0},
	} {
		if got := StripPan(tc.off, total, view); got != tc.want {
			t.Fatalf("%s: StripPan(%d, %d, %d) = %d, want %d", tc.name, tc.off, total, view, got, tc.want)
		}
	}
	// A strip no wider than the view never pans, so neither end goes blank.
	short := NewStrip([]string{"a"}, 100)
	st := StripWidth(short, short.Gap)
	for _, off := range []int{-10, 0, 10, 1 << 20} {
		if got := StripPan(off, st, 100); got != 0 {
			t.Fatalf("a strip that fits panned to %d from %d", got, off)
		}
	}
}

// TestStripEnsureVisible covers the focus rule at the default share: a column
// the width of the view, so focus one column right parks at exactly one column
// width plus the gap. It also covers the pin for a column wider than the view,
// the park at the view's left edge when more than one column fits, the zero
// offset for a strip inside the view, and the unchanged offset for a pane not
// in the strip.
func TestStripEnsureVisible(t *testing.T) {
	panes := []string{"a", "b", "c", "d", "e"}
	s := NewStrip(panes, 100)
	area := Rect{X: 0, Y: 1, W: 100, H: 28}
	rects := map[string]Rect{}
	StripRects(s, area, s.Gap, 0, rects)
	// The columns of this strip at off 0: a [0,100), b [101,201), c [202,302),
	// d [303,403), e [404,504). The strip is 504 wide, so the clamp is 404.
	col := func(id string) Rect { return BoxRect(rects[id], 1) }
	at := func(off int) map[string]Rect {
		out := map[string]Rect{}
		StripRects(s, area, s.Gap, off, out)
		return out
	}
	viewR := area.X + area.W
	step := col("a").W + s.Gap
	if step != 101 {
		t.Fatalf("one column plus the gap is %d, want 101", step)
	}

	// The first column parks at 0, and a column parks at its own offset on the
	// strip, the same answer from any offset it is asked from.
	if got := StripEnsureVisible(s, rects, "a", area, 0); got != 0 {
		t.Fatalf("a parked at %d, want 0", got)
	}
	if got := StripEnsureVisible(s, at(step), "b", area, step); got != step {
		t.Fatalf("b asked from off %d parked at %d, want %d", step, got, step)
	}
	// One column per step along the strip: a column equal to the view parks at
	// exactly one column width plus the gap per column of distance.
	if want := col("c").X + col("c").W - viewR; want != 202 {
		t.Fatalf("the fixture moved: c sits %d past the view's right edge, want 202", want)
	}
	for i, id := range panes {
		want := i * step
		if got := StripEnsureVisible(s, rects, id, area, 0); got != want {
			t.Fatalf("%s, %d columns right of the view, panned to %d, want %d", id, i, got, want)
		}
	}
	// Asked from an offset one cell short of b's park, the answer is still b's
	// own park: 101, not the offset it was asked from.
	if got := StripEnsureVisible(s, at(100), "b", area, 100); got != 101 {
		t.Fatalf("b asked from off 100 parked at %d, want 101", got)
	}
	// At the far clamp, e is the last column and the pan lands exactly on the
	// clamp, with no blank column at the end.
	end := StripPan(1<<20, StripWidth(s, s.Gap), area.W)
	if end != 404 {
		t.Fatalf("the strip clamp = %d, want 404", end)
	}
	if got := StripEnsureVisible(s, rects, "e", area, 0); got != end {
		t.Fatalf("e at the end of the strip panned to %d, want the clamp %d", got, end)
	}
	// Left of the view: at the far clamp a is wholly left, so the park puts its
	// left edge back on the view's left edge, off 0.
	far := at(end)
	if got := StripEnsureVisible(s, far, "a", area, end); got != 0 {
		t.Fatalf("a left of the view parked at %d, want 0", got)
	}
	// A column wholly left but not the first parks its left edge on the view's
	// left edge, the offset of its own left coordinate.
	farC := BoxRect(far["c"], 1)
	if got, want := StripEnsureVisible(s, far, "c", area, end), end+farC.X; got != want {
		t.Fatalf("c left of the view panned to %d, want %d", got, want)
	}
	// An absent pane and a pane with no rect both keep the offset.
	if got := StripEnsureVisible(s, rects, "zz", area, 37); got != 37 {
		t.Fatalf("an absent pane panned to %d, want 37", got)
	}
	if got := StripEnsureVisible(s, map[string]Rect{}, "a", area, 37); got != 37 {
		t.Fatalf("a pane with no rect panned to %d, want 37", got)
	}
	// A column wider than the view pins its left edge to the view's left: a
	// share past the ceiling still reads as 100 percent, and a strip sent with
	// a width of its own wider than the view keeps that width.
	wide := Strip{Panes: []string{"w"}, Widths: []int{200}, Gap: StripGap}
	for _, off := range []int{0, 80, 150} {
		wrects := map[string]Rect{}
		StripRects(wide, area, wide.Gap, off, wrects)
		if got := StripEnsureVisible(wide, wrects, "w", area, off); got != 0 {
			t.Fatalf("a column wider than the view at off %d panned to %d, want 0", off, got)
		}
	}

	// A share where more than one column fits: the rule parks the focused
	// column at the view's left edge, the offset a pan step lands on, so the
	// answering snapshot does not pull the camera back.
	half := NewStrip(panes, 100, 50)
	halfArea := Rect{X: 0, Y: 1, W: 100, H: 28}
	halfRects := map[string]Rect{}
	StripRects(half, halfArea, half.Gap, 0, halfRects)
	halfStep := BoxRect(halfRects["a"], 1).W + half.Gap
	if halfStep != 51 {
		t.Fatalf("at share 50 one column plus the gap is %d, want 51", halfStep)
	}
	halfTotal := StripWidth(half, half.Gap)
	if halfTotal != 254 {
		t.Fatalf("the share 50 strip is %d wide, want 254", halfTotal)
	}
	for i, id := range panes {
		want := i * halfStep
		if i == len(panes)-1 {
			// The last column is clamped, so the strip does not open a blank
			// column at the end.
			want = StripPan(1<<20, halfTotal, halfArea.W)
		}
		if got := StripEnsureVisible(half, halfRects, id, halfArea, 0); got != want {
			t.Fatalf("at share 50 %s parks at %d, want %d", id, got, want)
		}
	}
	// The second column travels the whole way to the left edge, not one cell,
	// which is the defect this rule replaces: the least pan was 1.
	if got := StripEnsureVisible(half, halfRects, "b", halfArea, 0); got != halfStep {
		t.Fatalf("at share 50 b parks at %d, want the left edge %d", got, halfStep)
	}
	// The answer does not depend on the offset it is asked from, so the same
	// focus answers the same park on every snapshot.
	for _, off := range []int{0, 51, 102, halfStep * 3} {
		from := map[string]Rect{}
		StripRects(half, halfArea, half.Gap, off, from)
		if got := StripEnsureVisible(half, from, "c", halfArea, off); got != 2*halfStep {
			t.Fatalf("at share 50 c asked from off %d parks at %d, want %d", off, got, 2*halfStep)
		}
	}
	// A strip no wider than the view shows every column at once, so nothing is
	// parked and the offset stays 0 however far it is asked from.
	narrow := NewStrip([]string{"a", "b"}, 40, 50)
	narrowArea := Rect{X: 0, Y: 1, W: 100, H: 28}
	narrowRects := map[string]Rect{}
	StripRects(narrow, narrowArea, narrow.Gap, 0, narrowRects)
	if got := StripWidth(narrow, narrow.Gap); got > narrowArea.W {
		t.Fatalf("the narrow fixture strip is %d wide, want it inside the %d view", got, narrowArea.W)
	}
	for _, off := range []int{0, 5} {
		for _, id := range []string{"a", "b"} {
			if got := StripEnsureVisible(narrow, narrowRects, id, narrowArea, off); got != 0 {
				t.Fatalf("a strip inside the view asked at off %d parked %s at %d, want 0", off, id, got)
			}
		}
	}
}

// TestNeighborOverStripRects pins that Neighbor reads strip rects as they are:
// the strip's own geometry, no change to its signature or its tie rules.
func TestNeighborOverStripRects(t *testing.T) {
	s := NewStrip([]string{"a", "b", "c"}, 100)
	area := Rect{X: 0, Y: 1, W: 100, H: 28}
	rects := map[string]Rect{}
	StripRects(s, area, s.Gap, 0, rects)
	if got := Neighbor(rects, "a", "right"); got != "b" {
		t.Fatalf("neighbor right of a = %q, want b", got)
	}
	if got := Neighbor(rects, "c", "left"); got != "b" {
		t.Fatalf("neighbor left of c = %q, want b", got)
	}
	if got := Neighbor(rects, "b", "up"); got != "" {
		t.Fatalf("a strip has no pane up from b, got %q", got)
	}
}

// TestSplitSizesAndChildBoxRectsUnchanged pins the tree arithmetic the strip
// work must not touch.
func TestSplitSizesAndChildBoxRectsUnchanged(t *testing.T) {
	root := &Node{Dir: "row", Kids: []*Node{{Pane: "a"}, {Pane: "b"}, {Pane: "c"}}}
	area := Rect{X: 0, Y: 0, W: 100, H: 20}
	boxes := ChildBoxRects(root, area)
	if len(boxes) != 3 {
		t.Fatalf("boxes %+v", boxes)
	}
	total := 0
	for _, b := range boxes {
		total += b.W
		if b.Y != area.Y || b.H != area.H {
			t.Fatalf("box %+v does not span the area", b)
		}
	}
	if total != area.W {
		t.Fatalf("boxes sum to %d, want the area width %d", total, area.W)
	}
	if boxes[0].X != 0 || boxes[1].X != boxes[0].W || boxes[2].X != boxes[0].W+boxes[1].W {
		t.Fatalf("boxes are not adjacent: %+v", boxes)
	}
	if got := SplitSizes(root, 100); len(got) != 3 || got[0]+got[1]+got[2] != 100 {
		t.Fatalf("SplitSizes(100) = %v, want three counts summing to 100", got)
	}
	if got := SplitSizes(&Node{Dir: "row", Kids: root.Kids, Sizes: []float64{2, 1, 1}}, 100); got[0] != 50 || got[1] != 25 || got[2] != 25 {
		t.Fatalf("SplitSizes weighted = %v, want 50 25 25", got)
	}
	if got := SplitSizes(root, 2); len(got) != 3 || got[0] != 1 || got[1] != 1 || got[2] != 1 {
		t.Fatalf("SplitSizes under one cell per child = %v, want 1 1 1", got)
	}
}
