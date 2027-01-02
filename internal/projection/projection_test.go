package projection

import "testing"

func TestSeparateChoices(t *testing.T) {
	var p *Plan
	if id, err := p.DefaultSRID(4326); err != nil || id != 4326 || p.AllowsGrid(7791) || p.AllowsWrite(7791) {
		t.Fatal("legacy behavior")
	}
	p = &Plan{Target: 7791, Grids: []int{7791}}
	if (&Plan{Grids: []int{7791}, Write: []int{32632}}).HasReadPolicy() || !p.HasReadPolicy() {
		t.Fatal("only feature read decisions activate the read policy")
	}
	if _, err := p.DefaultSRID(4326); err == nil || p.AllowsRead(7791) || !p.AllowsGrid(7791) {
		t.Fatal("grid cannot enable feature output")
	}
	p.Read = []int{7791}
	if id, err := p.DefaultSRID(4326); err != nil || id != 7791 || p.AllowsWrite(7791) {
		t.Fatal("read cannot enable write")
	}
}
