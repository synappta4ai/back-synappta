package looks

import (
	"strings"
	"testing"
)

func TestIndexListsEveryLook(t *testing.T) {
	catalog, err := Default()
	if err != nil {
		t.Fatalf("Default() error: %v", err)
	}
	idx := catalog.Index()
	if !strings.Contains(idx, "CORE LIGHTING SCHEMES:") || !strings.Contains(idx, "PRACTICAL / SPECIAL SOURCES:") {
		t.Errorf("Index() sin encabezados esperados:\n%s", idx)
	}
	for id := range catalog.Looks {
		if !strings.Contains(idx, id+" (") {
			t.Errorf("Index() no incluye el look %q", id)
		}
	}
	if len([]rune(idx)) > 5000 {
		t.Errorf("Index() demasiado largo: %d runas", len([]rune(idx)))
	}
}
