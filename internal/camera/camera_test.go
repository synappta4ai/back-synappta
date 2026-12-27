package camera

import (
	"strings"
	"testing"
)

func TestParseEmbeddedLibrary(t *testing.T) {
	entries, err := Default()
	if err != nil {
		t.Fatalf("Default() error: %v", err)
	}
	if len(entries) != 46 {
		t.Fatalf("se esperaban 46 movimientos, se encontraron %d", len(entries))
	}
	seen := map[string]bool{}
	for _, entry := range entries {
		if entry.ID == "" || entry.Name == "" || entry.Family == "" || entry.Prompt == "" {
			t.Errorf("entrada incompleta: %+v", entry)
		}
		if seen[entry.ID] {
			t.Errorf("id duplicado %q", entry.ID)
		}
		seen[entry.ID] = true
		if strings.Contains(entry.Prompt, "**") {
			t.Errorf("el prompt de %q conserva asteriscos de markdown", entry.ID)
		}
	}
}

func TestLookupByIDAndName(t *testing.T) {
	for _, want := range []string{"dolly-in", "static-shot", "follow-shot-over-the-shoulder", "body-mounted-camera-snorricam", "pass-through-objects", "orbit-counterclockwise"} {
		entry, ok := Lookup(want)
		if !ok {
			t.Fatalf("Lookup(%q) no encontró el movimiento", want)
		}
		if entry.ID != want {
			t.Errorf("Lookup(%q) devolvió id %q", want, entry.ID)
		}
	}
	entry, ok := Lookup("Dolly In")
	if !ok || entry.ID != "dolly-in" {
		t.Errorf("Lookup por nombre falló: %+v ok=%v", entry, ok)
	}
	if _, ok := Lookup("movimiento-inexistente"); ok {
		t.Error("Lookup aceptó un id inexistente")
	}
}

func TestIndexListsEveryID(t *testing.T) {
	idx := Index()
	entries, err := Default()
	if err != nil {
		t.Fatalf("Default() error: %v", err)
	}
	for _, entry := range entries {
		if !strings.Contains(idx, entry.ID) {
			t.Errorf("Index() no incluye %q", entry.ID)
		}
	}
	if len([]rune(idx)) > 4000 {
		t.Errorf("Index() demasiado largo: %d runas", len([]rune(idx)))
	}
}
