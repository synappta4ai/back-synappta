package writingcopilot

import (
	"strings"
	"testing"
)

func TestRefineSystemPromptIncludesDopDoctrineAndCatalogs(t *testing.T) {
	prompt := refineSystemPrompt("BASE SKILL")
	for _, want := range []string{
		"DOP — DIRECTOR OF PHOTOGRAPHY DECISION ENGINE",
		"GENRE DECISION MATRIX",
		"DOP DECISION BLOCK",
		"## LOOK INDEX",
		"## CAMERA INDEX",
		"rembrandt (Rembrandt)",
		"dolly-in (Dolly in)",
		"static-shot (Static shot)",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("refineSystemPrompt() no contiene %q", want)
		}
	}
}

func TestDopDoctrineIsCompact(t *testing.T) {
	doctrine := dopDoctrine()
	if doctrine == "" {
		t.Fatal("dopDoctrine() vacío")
	}
	// The doctrine rides inside every refine call: keep it from ballooning.
	if n := len([]rune(doctrine)); n > 16000 {
		t.Errorf("dopDoctrine() demasiado grande: %d runas", n)
	}
	// Ids come from the catalogues, never hardcoded in the doctrine.
	body := strings.Split(doctrine, "## LOOK INDEX")[0]
	if strings.Contains(body, "CORE LIGHTING SCHEMES:") {
		t.Error("el índice de looks quedó dentro de la doctrina fija")
	}
}

func TestExtractDopPicksStripsBlockAndValidates(t *testing.T) {
	text := "```\nPROMPT 1 de 2 | OPENING\nTIMECODE: 00:00–00:04\nWide shot of a woman opening a bakery door.\n```\n\n" +
		"```\nPROMPT 2 de 2 | CLOSE UP\nTIMECODE: 00:04–00:08\nClose-up of her hands on the dough.\n```\n\n" +
		"```dop\nDOP 1: look=Rembrandt intensity=strong camera=dolly-in\nDOP 2: look=low-key intensity=medium camera=moving-made-up\n```\n"

	clean, picks, warnings := extractDopPicks(text)
	if strings.Contains(clean, "DOP 1:") || strings.Contains(clean, "```dop") {
		t.Errorf("el bloque dop quedó en el texto:\n%s", clean)
	}
	if len(picks) != 2 {
		t.Fatalf("se esperaban 2 picks, se obtuvieron %d: %+v", len(picks), picks)
	}
	if picks[0].Index != 1 || picks[0].LookID != "rembrandt" || picks[0].LookIntensity != "strong" || picks[0].CameraID != "dolly-in" {
		t.Errorf("pick 1 inesperado: %+v", picks[0])
	}
	if picks[1].Index != 2 || picks[1].LookID != "low-key" || picks[1].CameraID != "" {
		t.Errorf("pick 2 inesperado: %+v", picks[1])
	}
	if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, " "), "moving-made-up") {
		t.Errorf("se esperaba warning por el movimiento inexistente: %v", warnings)
	}

	prompts := parseRefinedPrompts(normalizePromptFences(clean), refineFormatVideo)
	if len(prompts) != 2 {
		t.Fatalf("se esperaban 2 prompts, se obtuvieron %d", len(prompts))
	}
	for _, prompt := range prompts {
		if strings.Contains(prompt.Prompt, "DOP ") {
			t.Errorf("el pick contaminó el prompt %d:\n%s", prompt.Index, prompt.Prompt)
		}
	}
}

func TestExtractDopPicksWithoutBlockLeavesTextAlone(t *testing.T) {
	clean, picks, warnings := extractDopPicks("```\nPROMPT 1 de 1 | SHOT\nA frame.\n```")
	if len(picks) != 0 || len(warnings) != 0 {
		t.Errorf("sin bloque dop no debía haber picks ni warnings: %+v %v", picks, warnings)
	}
	if !strings.Contains(clean, "PROMPT 1 de 1") {
		t.Error("el texto sin bloque dop se perdió")
	}
}

func TestExtractDopPicksWarnsOnEmptyBlock(t *testing.T) {
	clean, picks, warnings := extractDopPicks("```\nPROMPT 1 de 1 | SHOT\nA frame.\n```\n```dop\n\n```")
	if len(picks) != 0 {
		t.Errorf("no debía haber picks: %+v", picks)
	}
	if strings.Contains(clean, "```dop") {
		t.Errorf("el bloque dop vacío quedó en el texto:\n%s", clean)
	}
	if len(warnings) != 1 {
		t.Errorf("se esperaba un warning por bloque vacío: %v", warnings)
	}
}

func TestExtractDopPicksDropsUnknownLook(t *testing.T) {
	text := "x\n```dop\nDOP 1: look=no-such-look camera=static-shot\n```"
	_, picks, warnings := extractDopPicks(text)
	if len(picks) != 1 || picks[0].LookID != "" || picks[0].CameraID != "static-shot" {
		t.Fatalf("pick inesperado: %+v", picks)
	}
	if len(warnings) == 0 || !strings.Contains(warnings[0], "no-such-look") {
		t.Errorf("warning esperado del look inexistente: %v", warnings)
	}
}

func TestBuildRefineMessageEndsWithDopReminder(t *testing.T) {
	message := buildRefineMessage(refineRequest{
		Prompt: "un auto en la lluvia",
		Format: refineFormatVideo,
	}, refineFormatVideo, 1)
	if !strings.HasSuffix(message, dopReminder) {
		t.Error("el recordatorio del bloque dop debe cerrar el turno del usuario")
	}
	if !strings.Contains(message, "DOP DECISION BLOCK") || !strings.Contains(message, "DOP 1: look=") {
		t.Errorf("recordatorio dop incompleto:\n%s", dopReminder)
	}
}

func TestInferDopPicksReadsLookAndCameraFromText(t *testing.T) {
	prompts := []refinePrompt{
		{
			Index:  1,
			Prompt: "Low-angle wide shot at night, teal-and-orange grade with dense blacks. Camera: a rapid whip pan to the right that follows the car.",
		},
		{
			Index:  2,
			Prompt: "Medium close-up of her hands, soft window light modelling the skin, static composition against the wall.",
		},
		{
			Index:  3,
			Prompt: "A plain description without any photographical word at all.",
		},
	}
	picks := inferDopPicks(prompts, refineFormatVideo)
	if len(picks) != 2 {
		t.Fatalf("se esperaban 2 picks (cortes 1 y 2), se obtuvieron %+v", picks)
	}
	if picks[0].Index != 1 || picks[0].LookID != "teal-and-orange" || picks[0].CameraID != "whip-pan-right" || picks[0].LookIntensity == "" {
		t.Errorf("pick 1 inesperado: %+v", picks[0])
	}
	if picks[1].Index != 2 || picks[1].LookID != "window-light" || picks[1].CameraID != "" {
		t.Errorf("pick 2 inesperado: %+v", picks[1])
	}
}
