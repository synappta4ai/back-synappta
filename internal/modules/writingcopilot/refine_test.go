package writingcopilot

import (
	"strings"
	"testing"
)

func TestRefineSystemPromptIncludesPremiumStandard(t *testing.T) {
	prompt := refineSystemPrompt("BASE SKILL")
	for _, want := range []string{
		"BASE SKILL",
		"PROHANCER MODE",
		"PROHANCER PREMIUM POLISH",
		"rule of thirds",
		"micro-expression",
		"skin realism",
		"Motivated source",
	} {
		if !strings.Contains(strings.ToLower(prompt), strings.ToLower(want)) {
			t.Errorf("refineSystemPrompt() no contiene %q", want)
		}
	}
}

func TestBuildRefineMessageKeepsPremiumBaseline(t *testing.T) {
	message := buildRefineMessage(
		refineRequest{
			Prompt:          "una nina jugando a la pelota",
			Format:          refineFormatVideo,
			UserInstruction: "solo hacelo mas calido",
		},
		refineFormatVideo,
		1,
	)
	for _, want := range []string{
		"MANDATORY PREMIUM BASELINE",
		"acting direction",
		"micro-expressions",
		"scene mood",
		"camera movement",
		"light direction and color",
		"USER REFINEMENT REQUEST",
		"specific adjustment",
		"solo hacelo mas calido",
	} {
		if !strings.Contains(message, want) {
			t.Errorf("buildRefineMessage() no contiene %q", want)
		}
	}
}

func TestBuildPromptOverridesKeepsPerCutLookAndCamera(t *testing.T) {
	block := buildPromptOverrides([]refinePromptOverride{
		{Index: 1, LookID: "three-point", LookIntensity: "medium", CameraMovements: "Slow dolly in"},
		{Index: 2, Look: "warm natural light", CameraMovements: "Handheld tracking"},
	}, refineFormatVideo)
	for _, want := range []string{
		"PER-CUT LOOK/CAMERA OVERRIDES",
		"Cut 1:",
		"LOOK - THREE-POINT",
		"Slow dolly in",
		"Cut 2:",
		"warm natural light",
		"Handheld tracking",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("buildPromptOverrides() no contiene %q", want)
		}
	}
}

func TestRefineManifestTagsAndRoles(t *testing.T) {
	manifest := refineManifest([]refineAsset{
		{Name: "capitan.jpg", Tag: "@capitan.jpg", Kind: "image", Role: "person"},
		{Kind: "audio", Role: "voiceover"},
		{Kind: "video", Role: "reference"},
	})
	for _, want := range []string{
		"@capitan.jpg = identity reference: the on-screen person \"capitan.jpg\"",
		"@Audio1 = voice-over audio reference: narrator voice and tone",
		"@Video1 = reference video clip: camera work, framing and edit rhythm",
	} {
		if !strings.Contains(manifest, want) {
			t.Errorf("refineManifest() = %q, falta %q", manifest, want)
		}
	}
}

func TestParseRefinedPromptsReadsTimecodesAndTitles(t *testing.T) {
	text := "```\nPROMPT 1 de 2 | OPENING SHOT\nTIMECODE: 00:00–00:05\nWide shot of the product on a wooden table.\n```\n\n" +
		"```\nPROMPT 2 de 2 | CLOSE UP\nTIMECODE: 00:05–00:10\nMacro shot of condensation on the glass.\n```"
	prompts := parseRefinedPrompts(text, refineFormatVideo)
	if len(prompts) != 2 {
		t.Fatalf("parseRefinedPrompts() = %d prompts, se esperaban 2", len(prompts))
	}
	if prompts[0].Title != "OPENING SHOT" || prompts[0].Timecode != "00:00–00:05" {
		t.Errorf("primer prompt inesperado: %+v", prompts[0])
	}
	if prompts[1].Title != "CLOSE UP" || prompts[1].Timecode != "00:05–00:10" {
		t.Errorf("segundo prompt inesperado: %+v", prompts[1])
	}
}

func TestParseRefinedPromptsImageKeepsOne(t *testing.T) {
	text := "```\nPROMPT 1 de 2 | A\nFirst frame.\n```\n\n```\nPROMPT 2 de 2 | B\nSecond frame.\n```"
	prompts := parseRefinedPrompts(text, refineFormatImage)
	if len(prompts) != 1 {
		t.Fatalf("parseRefinedPrompts(image) = %d prompts, se esperaba 1", len(prompts))
	}
}
