package writingcopilot

import (
	"context"
	_ "embed"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"synapta/internal/looks"
	"synapta/internal/utils"
)

const (
	refineFormatVideo = "video"
	refineFormatImage = "image"
	maxRefineAssets   = 24
	maxRefineChars    = 15000
)

// refineAsset mirrors one uploaded reference asset and the label the user gave
// it in the Prohancer UI.
type refineAsset struct {
	FileID string `json:"file_id"`
	Name   string `json:"name"`
	Tag    string `json:"tag"`
	Kind   string `json:"kind"` // image | video | audio
	Role   string `json:"role"` // person | product | environment | prop | voiceover | music | dialogue
}

// refinePromptOverride pins a look and/or camera direction to one cut of the
// refined prompt. It wins over the global look/camera for that cut.
type refinePromptOverride struct {
	Index           int    `json:"index"`
	Look            string `json:"look"`
	LookID          string `json:"look_id"`
	LookIntensity   string `json:"look_intensity"`
	LookSource      string `json:"look_source"`
	LookRef         string `json:"look_ref"`
	Lighting        string `json:"lighting"`
	CameraMovements string `json:"camera_movements"`
}

// refineRequest is POST /writing-copilot/refine.
type refineRequest struct {
	Prompt          string        `json:"prompt"`
	Format          string        `json:"format"` // video | image
	Model           string        `json:"model"`
	ShotCount       *int          `json:"shot_count"`
	CutsPerShot     *int          `json:"cuts_per_shot"`
	TotalDurationS  *float64      `json:"total_duration_s"`
	AspectRatio     string        `json:"aspect_ratio"`
	TargetModel     string        `json:"target_model"`
	Assets          []refineAsset `json:"assets"`
	Look            string        `json:"look"`
	LookID          string        `json:"look_id"`
	LookIntensity   string        `json:"look_intensity"`
	LookSource      string        `json:"look_source"`
	LookRef         string        `json:"look_ref"`
	Lighting        string        `json:"lighting"`
	CameraMovements string        `json:"camera_movements"`
	// PromptOverrides pins a look/camera to specific cuts of the answer.
	PromptOverrides []refinePromptOverride `json:"prompt_overrides"`
	Notes           string                 `json:"notes"`
	// UserInstruction is the free-form improvement the user wants for the
	// prompt. It is a specific adjustment: the premium baseline still applies.
	UserInstruction string `json:"user_instruction"`
}

// refinePrompt is one structured prompt of the answer.
type refinePrompt struct {
	Index    int    `json:"index"`
	Title    string `json:"title,omitempty"`
	Timecode string `json:"timecode,omitempty"`
	Prompt   string `json:"prompt"`
}

// refineResponse is the structured answer of the Prohancer.
type refineResponse struct {
	Text     string         `json:"text"`
	Format   string         `json:"format"`
	Prompts  []refinePrompt `json:"prompts"`
	Picks    []refinePick   `json:"picks,omitempty"`
	Model    string         `json:"model"`
	Usage    *usage         `json:"usage,omitempty"`
	Warnings []string       `json:"warnings,omitempty"`
}

// prohancerDirective is appended to the Writing Copilot skill to turn it into
// an input refiner: it keeps the skill's prompt vocabulary but forces the
// output to be structured per format, with timecodes, tags, look and camera.
const prohancerDirective = `## PROHANCER MODE — REFINE AND STRUCTURE AN EXISTING PROMPT

You are the Prompt Refiner. The user gives you an existing prompt (often vague, too short or unstructured), a target format, a number of cuts, an asset manifest with tagged references, a look block and camera directions. Rewrite the input into clean, generative prompts.

Rules:
1. Preserve the user's intent, subject, product and story. Never invent new characters, products or locations.
2. Label every element with the exact reference tag from the manifest the first time it appears (@filename). Reuse the same tag consistently afterwards; never rename a tag. Image assets are attached as vision blocks in the same order they appear in the manifest. If the manifest is empty, write no @tags at all and never invent reference files.
3. Fix the structure: clear subject, action, setting, props, lighting, look, camera, style and continuity. Expand vague or short indications with concrete, filmable detail.
4. Integrate the selected look coherently into every prompt and never contradict it. Apply the selected camera directions in the stated order.
5. VIDEO: split the prompt into exactly the requested number of cuts. Each cut is a self-contained prompt ready for a text-to-video model. Add a timecode computed over the requested total duration (if no duration is given, use about 4 seconds per cut). Keep continuity of people, wardrobe, props, location and light across cuts. Format every cut exactly like this, inside its own code fence:

PROMPT n de N | SHORT TITLE IN UPPERCASE
TIMECODE: MM:SS–MM:SS
<final video prompt in English>

6. IMAGE: produce exactly one self-contained final image prompt in English, with no timecode and no cut headers. Include the look and the camera framing, angle and lens direction. Format it inside a code fence:

PROMPT 1 de 1 | SHORT TITLE IN UPPERCASE
<final image prompt in English>

7. Return only the fenced prompts plus the single DOP DECISION BLOCK required by the DoP doctrine, with no explanations, questions, notes or other markdown prose outside them.

8. Apply the PROHANCER PREMIUM POLISH standard included below to every prompt: keep the idea, then add the cinematography, light, composition, acting, micro-expression and texture details that make the result production-ready. Premium detail must be physical and visible, never generic filler.

9. Treat this as a fresh prompt unless the manifest contains a video reference. Never assume a source video exists, never write "the reference", "the master", "frame-by-frame", "matching @video1" or similar when no video asset is in the manifest. Build the shot from the user's prompt, the look and the camera direction.

10. The premium standard is mandatory and always applies, even when the user gives a short prompt or no instruction. If a USER REFINEMENT REQUEST is present, treat it as a specific adjustment on top of that baseline: apply the requested change, but never remove or weaken the premium layers (acting direction, micro-expressions, emotion, scene mood, camera/color, composition, texture). If the request conflicts with the baseline, keep the baseline and adapt the request.

11. If PER-CUT LOOK/CAMERA OVERRIDES are present, apply each look and camera direction to its own cut only; that per-cut choice wins over the global look/camera for that cut, without removing any premium layer.`

const mandatoryBaseline = `MANDATORY PREMIUM BASELINE (always apply to every cut and image, even if the user does not ask for it): character objective and acting direction, facial micro-expressions, emotional subtext, body language, scene mood and atmosphere, motivated camera movement, lens and framing, composition, light direction and color, and physical texture/realism (skin pores, fabric, props, environment). The user adjustment is additive: it may change specific details, but it must never remove or weaken these layers.`

// prohancerPremiumRaw is the permanent premium-polish standard: cinematography,
// advertising and acting/micro-expression direction distilled from the writing
// skills. It is appended to every refine call so the agent always elevates the
// prompt instead of only restructuring it.
//
//go:embed "prompts/prohancer-premium.md"
var prohancerPremiumRaw string

// prohancerPremium strips the BOM and normalises CRLF.
func prohancerPremium() string {
	return strings.TrimSpace(strings.ReplaceAll(strings.TrimPrefix(prohancerPremiumRaw, "\ufeff"), "\r\n", "\n"))
}

// refineSystemPrompt assembles the skill, the refine contract, the premium
// polish standard and the DoP decision engine (with the look and camera
// catalogues) used by every refine request.
func refineSystemPrompt(base string) string {
	parts := []string{strings.TrimSpace(base), prohancerDirective}
	if premium := prohancerPremium(); premium != "" {
		parts = append(parts, premium)
	}
	if dop := dopDoctrine(); dop != "" {
		parts = append(parts, dop)
	}
	return strings.Join(parts, "\n\n")
}

// RegisterRefine is called from Module.Register.
func (m *Module) registerRefine(g *gin.RouterGroup) {
	g.POST("/refine", m.Refine)
}

// Refine handles POST /writing-copilot/refine.
func (m *Module) Refine(c *gin.Context) {
	if !Enabled() {
		utils.Error(c, http.StatusServiceUnavailable, "el refinador de prompts esta deshabilitado")
		return
	}
	var req refineRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	req.Prompt = strings.TrimSpace(req.Prompt)
	if req.Prompt == "" {
		utils.BadRequest(c, "falta el prompt a refinar")
		return
	}
	if len(req.Prompt) > maxRefineChars {
		utils.BadRequest(c, fmt.Sprintf("el prompt supera los %d caracteres", maxRefineChars))
		return
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if format == "" {
		format = refineFormatVideo
	}
	if format != refineFormatVideo && format != refineFormatImage {
		utils.BadRequest(c, "format invalido: usa video o image")
		return
	}
	if len(req.Assets) > maxRefineAssets {
		req.Assets = req.Assets[:maxRefineAssets]
	}

	shots := 1
	if format == refineFormatVideo {
		shots = 1
		if req.ShotCount != nil {
			shots = *req.ShotCount
		}
		if shots < 1 {
			shots = 1
		}
		if shots > maxShotsPerPiece {
			shots = maxShotsPerPiece
			req.ShotCount = &shots
		}
	} else {
		shots = 1
		req.ShotCount = &shots
	}

	hdl, ok := m.creds(c)
	if !ok {
		return
	}
	provider, cred, model, rerr := resolveBrain(hdl, req.Model)
	if rerr != nil {
		utils.BadRequest(c, rerr.Error())
		return
	}
	base, err := SystemPromptForVideoType("")
	if err != nil {
		utils.Error(c, http.StatusServiceUnavailable, "el skill del refinador no esta disponible")
		return
	}
	system := refineSystemPrompt(base)
	log.Printf("[writingcopilot] refine premium standard bytes=%d", len(prohancerPremium()))

	imageIDs := refineImageIDs(req.Assets)
	started := time.Now()
	log.Printf("[writingcopilot] refine provider=%s model=%s format=%s shots=%d assets=%d images=%d prompt_chars=%d instruction_chars=%d",
		provider, model, format, shots, len(req.Assets), len(imageIDs), len(req.Prompt), len(strings.TrimSpace(req.UserInstruction)))

	ctx, cancel := context.WithTimeout(c.Request.Context(), callTimeout)
	defer cancel()
	images := m.loadReferenceImages(c, imageIDs, provider)
	if len(images) > 0 {
		log.Printf("[writingcopilot] refine: %d imagen(es) de referencia enviadas al cerebro", len(images))
	}
	budgetShots := shots
	if format == refineFormatImage {
		budgetShots = 1
	}
	budget := maxTokensFor(model, budgetShots)
	message := buildRefineMessage(req, format, shots)
	text, u, err := m.brain.chat(ctx, provider, cred, model, system, buildRefineTurn(message, images), copilotTemperature(), budget)
	if err != nil {
		utils.Error(c, http.StatusBadGateway, err.Error())
		return
	}
	text, picks, pickWarnings := extractDopPicks(text)
	text = normalizePromptFences(text)
	prompts := parseRefinedPrompts(text, format)
	warnings := refineWarnings(format, shots, prompts)
	warnings = append(warnings, pickWarnings...)
	if len(prompts) > 0 && len(picks) == 0 {
		if inferred := inferDopPicks(prompts, format); len(inferred) > 0 {
			picks = inferred
			warnings = append(warnings, "el cerebro no reporto el bloque dop; se dedujeron look y camara desde el texto")
		}
	}
	if len(prompts) > 0 && len(picks) == 0 {
		warnings = append(warnings, "el cerebro no reporto look ni movimiento de camara para estos cortes")
	}
	log.Printf("[writingcopilot] refine listo en %s: %d chars, %d prompts, %d picks, tokens_in=%d tokens_out=%d",
		time.Since(started).Round(time.Millisecond), len(text), len(prompts), len(picks), u.PromptTokens, u.CompletionTokens)
	utils.Success(c, refineResponse{
		Text:     text,
		Format:   format,
		Prompts:  prompts,
		Picks:    picks,
		Model:    model,
		Usage:    &u,
		Warnings: warnings,
	})
}

// refineImageIDs returns the uploaded image ids the brain should see, keeping
// the submission order.
func refineImageIDs(assets []refineAsset) []string {
	ids := make([]string, 0, len(assets))
	for _, asset := range assets {
		if strings.ToLower(strings.TrimSpace(asset.Kind)) != "image" {
			continue
		}
		if id := strings.TrimSpace(asset.FileID); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// buildRefineTurn wraps the refine brief in a single user turn, with images as
// vision blocks when the brain supports them.
func buildRefineTurn(message string, images []map[string]any) []map[string]any {
	if len(images) == 0 {
		return []map[string]any{{"role": "user", "content": message}}
	}
	content := make([]map[string]any, 0, len(images)+1)
	content = append(content, map[string]any{"type": "text", "text": message})
	content = append(content, images...)
	return []map[string]any{{"role": "user", "content": content}}
}

// buildRefineMessage assembles the full brief: format, cut count, look, camera,
// tagged assets, notes and the original prompt.
func buildRefineMessage(req refineRequest, format string, shots int) string {
	sections := make([]string, 0, 10)
	label := "IMAGE"
	if format == refineFormatVideo {
		label = "VIDEO"
	}
	sections = append(sections, "TARGET FORMAT: "+label)
	if format == refineFormatVideo {
		sections = append(sections, "NUMBER OF CUTS: "+strconv.Itoa(shots))
		if req.CutsPerShot != nil && *req.CutsPerShot > 0 {
			sections = append(sections, "CUTS PER SHOT: "+strconv.Itoa(*req.CutsPerShot))
		}
		if req.TotalDurationS != nil && *req.TotalDurationS > 0 {
			sections = append(sections, "TOTAL DURATION: "+formatSeconds(*req.TotalDurationS)+" seconds")
		}
	}
	if value := strings.TrimSpace(req.AspectRatio); value != "" {
		sections = append(sections, "ASPECT RATIO: "+value)
	}
	if value := strings.TrimSpace(req.TargetModel); value != "" {
		sections = append(sections, "TARGET MODEL: "+value)
	}
	if look := refineLookBlock(req, format); look != "" {
		sections = append(sections, "LOOK (integrate coherently in every prompt):\n"+look)
	}
	if camera := strings.TrimSpace(req.CameraMovements); camera != "" {
		sections = append(sections, "CAMERA DIRECTION (apply in this order):\n"+camera)
	}
	if strings.TrimSpace(req.LookID) == "" && strings.TrimSpace(req.Look) == "" && strings.TrimSpace(req.CameraMovements) == "" && len(req.PromptOverrides) == 0 {
		sections = append(sections, "NO LOOK OR CAMERA WAS PROVIDED: the DoP decision engine chooses the look, the intensity and the camera movement for every cut from the LOOK INDEX and CAMERA INDEX, writes their consequences into each prompt, and reports the decision in the DOP DECISION BLOCK.")
	}
	if manifest := refineManifest(req.Assets); manifest != "" {
		sections = append(sections, "ASSETS (tagged references, use these exact tags):\n"+manifest)
	} else {
		sections = append(sections, "ASSETS: none provided. Do not use any @tag, do not assume a source video or reference file; describe every element plainly.")
	}
	if notes := strings.TrimSpace(req.Notes); notes != "" {
		sections = append(sections, "ADDITIONAL NOTES:\n"+notes)
	}
	sections = append(sections, mandatoryBaseline)
	if overrides := buildPromptOverrides(req.PromptOverrides, format); overrides != "" {
		sections = append(sections, overrides)
	}
	if instruction := strings.TrimSpace(req.UserInstruction); instruction != "" {
		sections = append(sections, "USER REFINEMENT REQUEST (specific adjustment on top of the mandatory baseline; apply it without removing premium layers):\n"+instruction)
	}
	sections = append(sections, "EXISTING PROMPT TO REFINE:\n"+req.Prompt)
	sections = append(sections, dopReminder)
	return strings.Join(sections, "\n\n")
}

// dopReminder closes the user turn so the model never forgets the decision
// block: the last thing it reads is the exact contract it must emit.
const dopReminder = "REMINDER — DOP DECISION BLOCK (MANDATORY): after the last fenced prompt, output exactly one fenced block tagged dop with one line per cut, nothing else inside it:\n\n```dop\nDOP 1: look=<look_id> intensity=<subtle|medium|strong> camera=<camera_id>\n```\n\nUse ids verbatim from the LOOK INDEX and CAMERA INDEX of the DoP doctrine; list every cut in order; never put these lines inside a prompt block and never add prose around the block."

// refineLookBlock resolves the look the same way the agent does, choosing the
// image or video mode depending on the target format.
func refineLookBlock(req refineRequest, format string) string {
	mode := looks.ModeVideo
	if format == refineFormatImage {
		mode = looks.ModeImage
	}
	assembled := ""
	if id := strings.TrimSpace(req.LookID); id != "" {
		if block, err := looks.Assemble(mode, id, looks.NormalizeLevel(req.LookIntensity), req.LookSource, req.LookRef); err == nil {
			assembled = block
		}
	}
	if text := strings.TrimSpace(req.Look); text != "" {
		if assembled != "" {
			return assembled + "\n\nLOOK DESCRIPTION: " + text
		}
		return text
	}
	if assembled != "" {
		return assembled
	}
	return strings.TrimSpace(req.Lighting)
}

// buildPromptOverrides writes the per-cut look and camera block. Each cut keeps
// its own direction; cuts without an override keep the global choice.
func buildPromptOverrides(overrides []refinePromptOverride, format string) string {
	if len(overrides) == 0 {
		return ""
	}
	blocks := make([]string, 0, len(overrides))
	for _, override := range overrides {
		if override.Index < 1 || override.Index > maxShotsPerPiece {
			continue
		}
		lines := []string{fmt.Sprintf("Cut %d:", override.Index)}
		look := refineLookBlock(refineRequest{
			Look:          override.Look,
			LookID:        override.LookID,
			LookIntensity: override.LookIntensity,
			LookSource:    override.LookSource,
			LookRef:       override.LookRef,
			Lighting:      override.Lighting,
		}, format)
		if look != "" {
			lines = append(lines, "LOOK:\n"+look)
		}
		if camera := strings.TrimSpace(override.CameraMovements); camera != "" {
			lines = append(lines, "CAMERA:\n"+camera)
		}
		if len(lines) > 1 {
			blocks = append(blocks, strings.Join(lines, "\n"))
		}
	}
	if len(blocks) == 0 {
		return ""
	}
	return "PER-CUT LOOK/CAMERA OVERRIDES (apply each to its own cut; they win over the global look/camera for that cut):\n" + strings.Join(blocks, "\n\n")
}

// refineManifest builds one line per asset, describing what the tag represents.
func refineManifest(assets []refineAsset) string {
	if len(assets) == 0 {
		return ""
	}
	lines := make([]string, 0, len(assets))
	counts := map[string]int{}
	for _, asset := range assets {
		kind := strings.ToLower(strings.TrimSpace(asset.Kind))
		if kind == "" {
			kind = "image"
		}
		tag := strings.TrimSpace(asset.Tag)
		if tag == "" {
			counts[kind]++
			prefix := "Image"
			switch kind {
			case "video":
				prefix = "Video"
			case "audio":
				prefix = "Audio"
			}
			tag = "@" + prefix + strconv.Itoa(counts[kind])
		}
		if !strings.HasPrefix(tag, "@") {
			tag = "@" + tag
		}
		name := strings.TrimSpace(asset.Name)
		quoted := ""
		if name != "" {
			quoted = " \"" + name + "\""
		}
		lines = append(lines, tag+" = "+refineRoleLabel(kind, asset.Role)+quoted)
	}
	return strings.Join(lines, "\n")
}

// refineRoleLabel translates the asset kind/role into the manifest wording.
func refineRoleLabel(kind, role string) string {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "person", "character", "identity":
		return "identity reference: the on-screen person"
	case "product":
		return "product reference: the user's product"
	case "environment", "location":
		return "environment reference: location and lighting"
	case "prop":
		return "prop reference: a key object in the scene"
	case "voiceover", "voice_over", "voice":
		return "voice-over audio reference: narrator voice and tone"
	case "music":
		return "music audio reference: soundtrack, rhythm and mood"
	case "dialogue":
		return "dialogue audio reference: spoken lines and delivery"
	}
	switch kind {
	case "video":
		return "reference video clip: camera work, framing and edit rhythm"
	case "audio":
		return "audio reference: soundtrack, rhythm and voice reference"
	default:
		return "visual reference"
	}
}

var (
	refineTimecodeLine = regexp.MustCompile(`(?mi)^\s*TIMECODE\s*:\s*(.+?)\s*$`)
	refineTitleLine    = regexp.MustCompile(`(?mi)^\s*(?:T[IÍ]TULO|TITLE)\s*:\s*(.+?)\s*$`)
	refineHeaderLine   = regexp.MustCompile(`(?mi)^\s*PROMPT\s+(\d+)\s*(?:de\s+(\d+))?\s*\|\s*(.+?)\s*$`)
)

// parseRefinedPrompts turns the model answer into structured prompts. It first
// uses the fenced blocks; if the model forgot the fences it falls back to the
// PROMPT n de N headers, and finally to the whole answer as a single prompt.
func parseRefinedPrompts(text string, format string) []refinePrompt {
	blocks := extractPrompts(text)
	if len(blocks) == 0 {
		blocks = splitByPromptHeaders(text)
	}
	if len(blocks) == 0 {
		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return []refinePrompt{}
		}
		blocks = []string{trimmed}
	}
	if format == refineFormatImage && len(blocks) > 1 {
		blocks = blocks[:1]
	}
	prompts := make([]refinePrompt, 0, len(blocks))
	for index, block := range blocks {
		prompts = append(prompts, refinePromptFrom(block, index+1))
	}
	return prompts
}

// splitByPromptHeaders splits plain text on "PROMPT n de N | title" lines.
func splitByPromptHeaders(text string) []string {
	lines := strings.Split(text, "\n")
	starts := make([]int, 0, 4)
	for index, line := range lines {
		if refineHeaderLine.MatchString(line) {
			starts = append(starts, index)
		}
	}
	if len(starts) == 0 {
		return nil
	}
	blocks := make([]string, 0, len(starts))
	for index, from := range starts {
		to := len(lines)
		if index+1 < len(starts) {
			to = starts[index+1]
		}
		block := strings.TrimSpace(strings.Join(lines[from:to], "\n"))
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	return blocks
}

// refinePromptFrom reads the title and timecode metadata of one block.
func refinePromptFrom(block string, index int) refinePrompt {
	prompt := refinePrompt{Index: index, Prompt: strings.TrimSpace(block)}
	if match := refineTitleLine.FindStringSubmatch(block); match != nil {
		prompt.Title = strings.TrimSpace(match[1])
	}
	if prompt.Title == "" {
		if match := refineHeaderLine.FindStringSubmatch(block); match != nil {
			prompt.Title = strings.TrimSpace(match[3])
		}
	}
	if match := refineTimecodeLine.FindStringSubmatch(block); match != nil {
		prompt.Timecode = strings.TrimSpace(match[1])
	}
	return prompt
}

// refineWarnings reports a cut-count mismatch so the UI can ask for a retry.
func refineWarnings(format string, shots int, prompts []refinePrompt) []string {
	if format != refineFormatVideo || shots <= 0 || len(prompts) == shots {
		return nil
	}
	return []string{fmt.Sprintf("se pidieron %d cortes y el cerebro devolvio %d; podes refinar de nuevo", shots, len(prompts))}
}
