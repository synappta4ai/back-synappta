package writingcopilot

import (
	_ "embed"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"synapta/internal/camera"
	"synapta/internal/looks"
)

// dopDirectiveRaw is the Director of Photography brain: the doctrine that
// turns a bare prompt (or one with a loose art direction) into a directed
// frame, and chooses the look and camera ids from the embedded catalogues.
//
//go:embed "prompts/dop-directive.md"
var dopDirectiveRaw string

// dopDoctrine is the DoP brain plus the two catalogue indices the decision
// block must pick from. Both are data: they are injected at call time from
// internal/looks and internal/camera so the doctrine never hardcodes ids.
var dopDoctrine = sync.OnceValue(func() string {
	body := strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(dopDirectiveRaw, "\ufeff"), "\r\n", "\n"))
	lookIndex := ""
	if catalog, err := looks.Default(); err == nil {
		lookIndex = catalog.Index()
	}
	return body + "\n\n## LOOK INDEX (valid look_id values for the DOP DECISION BLOCK)\n" + lookIndex +
		"\n\n## CAMERA INDEX (valid camera_id values for the DOP DECISION BLOCK)\n" + camera.Index()
})

// refinePick is the photographic decision the DoP took for one cut. The front
// prefills the per-cut look/camera selects with it; the user can still change
// them (a per-cut override wins on the next pass).
type refinePick struct {
	Index         int    `json:"index"`
	LookID        string `json:"look_id,omitempty"`
	LookIntensity string `json:"look_intensity,omitempty"`
	CameraID      string `json:"camera_id,omitempty"`
}

var (
	dopFence     = regexp.MustCompile("(?is)```[ \t]*dop[ \t]*\\r?\\n(.*?)```")
	dopPickLine  = regexp.MustCompile(`(?i)^\s*DOP\s+(\d+)\s*:\s*(.+?)\s*$`)
	dopPickPairs = regexp.MustCompile(`([a-zA-Z_]+)\s*=\s*([a-zA-Z0-9_.-]+)`)
)

// extractDopPicks removes the DOP DECISION BLOCK from the answer and returns
// the validated picks. Unknown look/camera ids are dropped with a warning so
// the front never receives an id the catalogue cannot assemble.
func extractDopPicks(text string) (string, []refinePick, []string) {
	matches := dopFence.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return text, nil, nil
	}
	var warnings []string
	picks := make([]refinePick, 0, 4)
	seen := map[int]bool{}
	for _, match := range matches {
		if len(match) < 2 {
			continue
		}
		for _, raw := range strings.Split(match[1], "\n") {
			line := dopPickLine.FindStringSubmatch(raw)
			if line == nil {
				continue
			}
			index := 0
			if _, err := fmt.Sscanf(line[1], "%d", &index); err != nil || index < 1 || index > maxShotsPerPiece {
				continue
			}
			if seen[index] {
				continue
			}
			pick := refinePick{Index: index}
			for _, pair := range dopPickPairs.FindAllStringSubmatch(line[2], -1) {
				key := strings.ToLower(pair[1])
				value := pair[2]
				switch key {
				case "look":
					catalog, err := looks.Default()
					if err != nil {
						continue
					}
					resolved, found := catalog.Lookup(value)
					if !found {
						warnings = append(warnings, fmt.Sprintf("corte %d: look %q no existe en el catalogo; se omitio", index, value))
						continue
					}
					pick.LookID = resolved.ID
				case "intensity":
					pick.LookIntensity = string(looks.NormalizeLevel(value))
				case "camera":
					resolved, found := camera.Lookup(value)
					if !found {
						warnings = append(warnings, fmt.Sprintf("corte %d: movimiento de camara %q no existe en el catalogo; se omitio", index, value))
						continue
					}
					pick.CameraID = resolved.ID
				}
			}
			if pick.LookID == "" && pick.CameraID == "" {
				continue
			}
			if pick.LookID != "" && pick.LookIntensity == "" {
				pick.LookIntensity = string(looks.LevelMedium)
			}
			seen[index] = true
			picks = append(picks, pick)
		}
	}
	clean := strings.TrimSpace(dopFence.ReplaceAllString(text, ""))
	if len(picks) == 0 {
		warnings = append(warnings, "el cerebro no devolvio decisiones de direccion de fotografia")
	}
	return clean, picks, warnings
}

// dopWordRe splits normalized text into single spaces.
var dopWordRe = regexp.MustCompile(`\s+`)

// normalizeForMatch lowercases, folds hyphens/underscores into spaces and drops
// the filler words that separate an imperative from its target ("pan to the
// right" == "pan right").
func normalizeForMatch(value string) string {
	replacer := strings.NewReplacer("-", " ", "_", " ", "/", " ", ",", " ", ".", " ", ";", " ", ":", " ")
	text := strings.ToLower(replacer.Replace(value))
	text = dopWordRe.ReplaceAllString(text, " ")
	text = strings.ReplaceAll(text, " to the ", " ")
	text = strings.ReplaceAll(text, " the ", " ")
	return " " + strings.TrimSpace(text) + " "
}

// phraseIn reports whether the normalized phrase appears as whole words.
func phraseIn(haystack, phrase string) bool {
	phrase = strings.TrimSpace(phrase)
	if phrase == "" {
		return false
	}
	return strings.Contains(haystack, " "+phrase+" ")
}

// inferDopPicks is the safety net when the brain forgets the DOP DECISION
// BLOCK: it reads each final prompt and recognises the look and camera ids
// that were actually written into it. It never invents a decision — a cut with
// no recognizable cue stays without a pick.
func inferDopPicks(prompts []refinePrompt, format string) []refinePick {
	catalog, err := looks.Default()
	if err != nil {
		return nil
	}
	entries, err := camera.Default()
	if err != nil {
		entries = nil
	}
	// Longest phrases first so "whip pan right" wins over "pan right".
	type candidate struct {
		id     string
		phrase string
	}
	lookCandidates := make([]candidate, 0, len(catalog.Order)*2)
	for _, id := range catalog.Order {
		look := catalog.Looks[id]
		lookCandidates = append(lookCandidates,
			candidate{id: look.ID, phrase: normalizeForMatch(look.Name)},
			candidate{id: look.ID, phrase: normalizeForMatch(look.ID)},
		)
	}
	cameraCandidates := make([]candidate, 0, len(entries)*2)
	for _, entry := range entries {
		cameraCandidates = append(cameraCandidates,
			candidate{id: entry.ID, phrase: normalizeForMatch(entry.Name)},
			candidate{id: entry.ID, phrase: normalizeForMatch(entry.ID)},
		)
	}
	byLength := func(list []candidate) []candidate {
		sorted := append([]candidate(nil), list...)
		for i := 1; i < len(sorted); i++ {
			for j := i; j > 0 && len(sorted[j].phrase) > len(sorted[j-1].phrase); j-- {
				sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
			}
		}
		return sorted
	}
	lookCandidates = byLength(lookCandidates)
	cameraCandidates = byLength(cameraCandidates)

	match := func(text string, list []candidate) string {
		for _, item := range list {
			if len(strings.TrimSpace(item.phrase)) < 4 {
				continue
			}
			if phraseIn(text, item.phrase) {
				return item.id
			}
		}
		return ""
	}

	picks := make([]refinePick, 0, len(prompts))
	for _, prompt := range prompts {
		text := normalizeForMatch(prompt.Prompt)
		pick := refinePick{Index: prompt.Index}
		if id := match(text, lookCandidates); id != "" {
			pick.LookID = id
			pick.LookIntensity = string(looks.LevelMedium)
		}
		if len(entries) > 0 {
			if id := match(text, cameraCandidates); id != "" {
				pick.CameraID = id
			}
		}
		if pick.LookID != "" || pick.CameraID != "" {
			picks = append(picks, pick)
		}
	}
	return picks
}
