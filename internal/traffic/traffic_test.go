package traffic

import "testing"

func TestLayouts(t *testing.T) {
	for _, p := range []Plan{{300, 2, 1, 1, 15, 25, ""}, {1, 300, 1, 1, 10, 20, ""}, {1, 300, 300, 9, 12, 25, ""}, {3, 6, 3, 2, 5, 12, ""}} {
		if err := p.Validate(); err != nil {
			t.Fatal(err)
		}
		total := 0
		for i := 0; i < p.Peers; i++ {
			for j := 0; j < p.Publishers; j++ {
				if p.Wants(i, j) {
					if i == j {
						t.Fatal("self subscription")
					}
					total++
				}
			}
		}
		if p.Edges() != total*p.Rooms {
			t.Fatalf("layout %v gives %d", p, total)
		}
	}
}
func TestLimit(t *testing.T) {
	for _, p := range []Plan{{300, 300, 1, 1, 12, 25, ""}, {1, 300, 1, 1, 12, 25, "unrelated"}, {1, 6, 3, 2, 0, 12, ""}, {1, 100, 2, 3, 4, 50, ""}} {
		if p.Validate() == nil {
			t.Error("invalid plan", p)
		}
	}
}
