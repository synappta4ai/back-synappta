// Package camera loads the camera-movement library and exposes it to the
// brains (DoP / Prohancer) that must choose a movement by id.
//
// The canonical document is front-synappta/src/assets/camera_movements.md
// (the front generates shared/components/camera/camera-movements.ts from it).
// This package embeds a byte-identical copy because the back is its own git
// repo; camera_test.go keeps the parser honest against the document.
package camera

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"
)

//go:embed data/camera_movements.md
var rawMovements string

// Entry is one camera movement of the library.
type Entry struct {
	// ID is the slug used by the app (same ids as the front catalog).
	ID string
	// Code is the library code, e.g. "SHOT 08".
	Code string
	// Name is the human name, e.g. "Dolly in".
	Name string
	// Family groups the movement, e.g. "DOLLY / TRACK".
	Family string
	// Prompt is the instruction injected in the final prompt.
	Prompt string
}

var defaultCatalog = sync.OnceValues(func() ([]Entry, error) {
	return Parse(rawMovements)
})

// Default returns the embedded catalog in document order.
func Default() ([]Entry, error) {
	return defaultCatalog()
}

// Parse builds the catalog from the markdown library.
func Parse(raw string) ([]Entry, error) {
	body := strings.TrimPrefix(raw, "\ufeff")
	body = strings.ReplaceAll(body, "\r\n", "\n")
	body = strings.ReplaceAll(body, "\r", "\n")

	entries := make([]Entry, 0, 48)
	seen := map[string]bool{}
	family := ""
	var current *Entry
	flushed := true

	flush := func() {
		if current == nil || flushed {
			return
		}
		current.Prompt = strings.TrimSpace(strings.Join(strings.Fields(current.Prompt), " "))
		flushed = true
	}

	for _, rawLine := range strings.Split(body, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "**SHOT "):
			flush()
			head := strings.TrimRight(strings.TrimPrefix(line, "**"), "* ")
			code, name, ok := strings.Cut(head, "|")
			if !ok {
				return nil, fmt.Errorf("camera: encabezado sin nombre: %q", line)
			}
			entry := Entry{
				Code:   strings.TrimSpace(code),
				Name:   strings.TrimSpace(name),
				Family: family,
			}
			entry.ID = Slug(entry.Name)
			if entry.ID == "" {
				return nil, fmt.Errorf("camera: movimiento sin id: %q", line)
			}
			if seen[entry.ID] {
				return nil, fmt.Errorf("camera: id duplicado %q", entry.ID)
			}
			seen[entry.ID] = true
			entries = append(entries, entry)
			current = &entries[len(entries)-1]
			flushed = false
		case strings.HasPrefix(line, "**") && strings.HasSuffix(line, "**") && !strings.Contains(line, "|"):
			flush()
			current = nil
			family = strings.Trim(line, "* ")
		default:
			if current == nil {
				continue
			}
			text := strings.TrimSpace(strings.TrimPrefix(line, "**"))
			if text == "" {
				continue
			}
			if current.Prompt == "" {
				current.Prompt = text
			} else {
				current.Prompt += " " + text
			}
		}
	}
	flush()

	if len(entries) == 0 {
		return nil, errors.New("camera: el documento no contiene movimientos")
	}
	for _, entry := range entries {
		if entry.Prompt == "" {
			return nil, fmt.Errorf("camera: el movimiento %q no tiene prompt", entry.ID)
		}
	}
	return entries, nil
}

// Lookup resolves a movement by id (or by slugged name). Returns the canonical
// entry so the caller can normalise the user/brain input.
func Lookup(value string) (Entry, bool) {
	entries, err := Default()
	if err != nil {
		return Entry{}, false
	}
	want := Slug(value)
	if want == "" {
		return Entry{}, false
	}
	for _, entry := range entries {
		if entry.ID == want {
			return entry, true
		}
	}
	return Entry{}, false
}

// Slug converts a movement name into the id used by the app.
func Slug(value string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.TrimSpace(value) {
		r = unicode.ToLower(r)
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// Index renders a compact catalogue for a brain to choose from:
// `FAMILY: id (Name) · id (Name)` one line per family, in document order.
func Index() string {
	entries, err := Default()
	if err != nil {
		return ""
	}
	var order []string
	byFamily := map[string][]string{}
	for _, entry := range entries {
		family := entry.Family
		if family == "" {
			family = "OTHER"
		}
		if _, ok := byFamily[family]; !ok {
			order = append(order, family)
		}
		byFamily[family] = append(byFamily[family], entry.ID+" ("+entry.Name+")")
	}
	lines := make([]string, 0, len(order))
	for _, family := range order {
		lines = append(lines, family+": "+strings.Join(byFamily[family], " · "))
	}
	return strings.Join(lines, "\n")
}
