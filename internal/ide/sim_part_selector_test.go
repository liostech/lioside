package ide

import (
	"fmt"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/liostech/lioside/internal/sim"
)

func TestSimPartSelectorDialogCategoriesThumbnailsAndVirtualization(t *testing.T) {
	a := &App{Sim: newSimState()}
	a.Sim.AddModalOpen = true
	view := func(c *ui.Context) {
		c.SetTheme(NewZedTheme())
		ui.Column(c).Fill().Children(func() {
			a.renderAddSimComponentDialog(c)
		})
	}
	tt := ui.NewTester(view, 1000, 720)
	tt.Frame()

	// Category filter chips render with counts.
	catalog := sim.PartCatalog()
	catCounts := map[string]int{}
	for _, sp := range catalog {
		catCounts[sp.Category]++
	}
	allChip := fmt.Sprintf("All (%d)", len(catalog))
	displayChip := fmt.Sprintf("Display (%d)", catCounts["Display"])
	commChip := fmt.Sprintf("Communication (%d)", catCounts["Communication"])
	if !tt.HasText(allChip) || !tt.HasText(displayChip) || !tt.HasText(commChip) {
		t.Fatalf("expected category filter chips with counts, got %v", tt.Texts())
	}
	titleRect, ok := tt.Find("Add Lioslab Component")
	if !ok {
		t.Fatalf("expected dialog title")
	}

	// Virtualized grid: only visible cards are built, not all 115 parts.
	built := 0
	for _, sp := range catalog {
		if hasExactText(tt.Texts(), sp.Name) {
			built++
		}
	}
	if built == 0 {
		t.Fatalf("expected visible part cards in grid")
	}
	if built >= 50 {
		t.Fatalf("expected virtualized grid to build only visible cards, built %d of %d", built, len(catalog))
	}

	// Scrolling brings later virtualized cards into view without building the whole catalog.
	if hasExactText(tt.Texts(), "logic-schmitt") {
		t.Fatalf("expected last catalog part not to be built before scrolling")
	}
	for i := 0; i < 5; i++ {
		tt.Scroll(500, 420, 0, 600)
		tt.Frame()
	}
	if !hasExactText(tt.Texts(), "logic-schmitt") {
		t.Fatalf("expected scrolling to build last catalog part")
	}
	builtAfterScroll := 0
	for _, sp := range catalog {
		if hasExactText(tt.Texts(), sp.Name) {
			builtAfterScroll++
		}
	}
	if builtAfterScroll >= 50 {
		t.Fatalf("expected virtualized grid to stay partial after scrolling, built %d of %d", builtAfterScroll, len(catalog))
	}

	// Category click filters the grid and resets the scroll position to the top.
	if err := tt.Click(displayChip); err != nil {
		t.Fatalf("failed to click Display category: %v", err)
	}
	tt.Frame()
	if !hasExactText(tt.Texts(), "ssd1306") {
		t.Fatalf("expected Display parts from the top after category filter")
	}
	if hasExactText(tt.Texts(), "buzzer") {
		t.Fatalf("expected Output part buzzer to be filtered out")
	}
	if r, ok := tt.Find("Add Lioslab Component"); !ok || r.X != titleRect.X || r.Y != titleRect.Y {
		t.Fatalf("expected dialog bounds to stay fixed across categories, got %+v want %+v", r, titleRect)
	}

	// Switching to a category with only 3 parts keeps the same dialog bounds.
	if err := tt.Click(commChip); err != nil {
		t.Fatalf("failed to click Communication category: %v", err)
	}
	tt.Frame()
	if !hasExactText(tt.Texts(), "lora-sx1278") {
		t.Fatalf("expected Communication parts after category filter")
	}
	if r, ok := tt.Find("Add Lioslab Component"); !ok || r.X != titleRect.X || r.Y != titleRect.Y {
		t.Fatalf("expected dialog bounds to stay fixed for small categories, got %+v want %+v", r, titleRect)
	}

	// Clicking All restores the full catalog.
	if err := tt.Click(allChip); err != nil {
		t.Fatalf("failed to click All category: %v", err)
	}
	tt.Frame()
	if !hasExactText(tt.Texts(), "led") {
		t.Fatalf("expected All category to show led")
	}

	// Search filters across categories.
	a.Sim.PartSearch = "servo"
	tt.Frame()
	if !tt.HasText("servo") {
		t.Fatalf("expected servo in search results")
	}
	if hasExactText(tt.Texts(), "led") {
		t.Fatalf("expected led filtered out by search")
	}

	// Clicking a card adds the part and closes the dialog.
	if err := tt.Click("Add servo"); err != nil {
		t.Fatalf("failed to click servo card: %v", err)
	}
	tt.Frame()
	if a.Sim.AddModalOpen {
		t.Fatalf("expected dialog to close after adding part")
	}
	found := false
	for _, p := range a.Sim.Bench.Diagram.Parts {
		if p.Type == "servo" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected servo part to be added to diagram")
	}

	// Empty state offers clearing filters and restores results.
	a.Sim.AddModalOpen = true
	a.Sim.PartSearch = "no-such-part-xyz"
	tt.Frame()
	if !tt.HasText("No components match") {
		t.Fatalf("expected empty state message")
	}
	if err := tt.Click("Clear Filters"); err != nil {
		t.Fatalf("failed to click Clear Filters: %v", err)
	}
	tt.Frame()
	if !hasExactText(tt.Texts(), "led") {
		t.Fatalf("expected clear filters to restore results")
	}
}

func hasExactText(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
