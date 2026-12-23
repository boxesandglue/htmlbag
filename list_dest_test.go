package htmlbag

import (
	"testing"

	"github.com/boxesandglue/boxesandglue/backend/node"
)

// destCounts counts the destinations in the tree by name.
func destCounts(vl *node.VList) map[string]int {
	counts := map[string]int{}
	var walk func(n node.Node)
	walk = func(n node.Node) {
		for ; n != nil; n = n.Next() {
			switch v := n.(type) {
			case *node.VList:
				walk(v.List)
			case *node.HList:
				walk(v.List)
			case *node.StartStop:
				if v.Action == node.ActionDest {
					if name, ok := v.Value.(string); ok {
						counts[name]++
					}
				}
			}
		}
	}
	walk(vl.List)
	return counts
}

// The id of a list item is one destination, at its text. The marker took the
// settings of the item along with the id and set the destination a second
// time, so a trace showed two labels on top of each other.
func TestListItemIDIsOneDestination(t *testing.T) {
	for _, tc := range []struct{ name, html string }{
		{"ol", `<ol><li id="a">First</li><li id="b">Second</li></ol>`},
		{"ul", `<ul><li id="a">First</li><li id="b">Second</li></ul>`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			counts := destCounts(buildHTML(t, floatBuilder(t), tc.html))
			for _, id := range []string{"a", "b"} {
				if counts[id] != 1 {
					t.Errorf("destination %q is set %d times, want 1", id, counts[id])
				}
			}
		})
	}
}
