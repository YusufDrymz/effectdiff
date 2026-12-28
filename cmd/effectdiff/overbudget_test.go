package main

import (
	"slices"
	"testing"

	"github.com/YusufDrymz/effectdiff/internal/compare"
	"github.com/YusufDrymz/effectdiff/internal/i18n"
)

func TestOverBudgetResultIsIncomplete(t *testing.T) {
	c := comparison{overBudget: true}
	r := &report{}
	c.lineUp(r, []compare.Run{{}}, []compare.Run{{}})
	if !r.Incomplete || !slices.Contains(r.Warnings, i18n.T().Run.OverBudget) {
		t.Errorf("%v %v", r.Incomplete, r.Warnings)
	}
}
