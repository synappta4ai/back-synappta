package writingcopilot

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"synapta/internal/utils"
)

const maxTranslateChars = 12000

var (
	translateTimecode = regexp.MustCompile(`(?mi)^\s*TIMECODE\s*:.*$`)
	translateHeader   = regexp.MustCompile(`(?mi)^\s*PROMPT\s+\d+.*$`)
)

type translateRequest struct {
	Text           string `json:"text"`
	TargetLanguage string `json:"target_language"` // es | en
	Model          string `json:"model"`
}

type translateResponse struct {
	Text  string `json:"text"`
	Model string `json:"model"`
	Usage *usage `json:"usage,omitempty"`
}

const translateSystemPrompt = `You are a professional translator for video and image generation prompts.
Translate the user's prompt into the requested target language with natural, cinematic wording.
Preserve exactly, without changing or translating: @asset tags, PROMPT/SHOT headers, TIMECODE values, numbers, ratios, units, markdown code fences and line breaks.
Keep technical camera, lens, lighting and color vocabulary accurate in the target language.
Return only the translated prompt. No explanations, comments, quotes or surrounding prose.`

// Translate handles POST /writing-copilot/translate.
func (m *Module) Translate(c *gin.Context) {
	if !Enabled() {
		utils.Error(c, http.StatusServiceUnavailable, "el traductor de prompts esta deshabilitado")
		return
	}
	var req translateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		utils.BadRequest(c, err.Error())
		return
	}
	req.Text = strings.TrimSpace(req.Text)
	if req.Text == "" {
		utils.BadRequest(c, "falta el texto a traducir")
		return
	}
	if len(req.Text) > maxTranslateChars {
		utils.BadRequest(c, fmt.Sprintf("el texto supera los %d caracteres", maxTranslateChars))
		return
	}
	target := strings.ToLower(strings.TrimSpace(req.TargetLanguage))
	if target != "es" && target != "en" {
		utils.BadRequest(c, "target_language invalido: usa es o en")
		return
	}
	language := "Spanish"
	if target == "en" {
		language = "English"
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
	ctx, cancel := context.WithTimeout(c.Request.Context(), callTimeout)
	defer cancel()
	message := []map[string]any{{
		"role":    "user",
		"content": "Translate to " + language + ":\n\n" + req.Text,
	}}
	budget := maxTokensFor(model, 1)
	started := time.Now()
	text, u, err := m.brain.chat(ctx, provider, cred, model, translateSystemPrompt, message, 0.2, budget)
	if err != nil {
		utils.Error(c, http.StatusBadGateway, err.Error())
		return
	}
	text = strings.TrimSpace(text)
	text = preserveStructuredLines(req.Text, text)
	log.Printf("[writingcopilot] translate provider=%s model=%s target=%s chars_in=%d chars_out=%d in=%s",
		provider, model, target, len(req.Text), len(text), time.Since(started).Round(time.Millisecond))
	utils.Success(c, translateResponse{Text: text, Model: model, Usage: &u})
}

// preserveStructuredLines restores the exact TIMECODE and PROMPT header lines
// from the source, because the translator sometimes rewrites the timecode
// separator or the header title even when asked to preserve them.
func preserveStructuredLines(source, translated string) string {
	lines := strings.Split(translated, "\n")
	for _, pattern := range []*regexp.Regexp{translateTimecode, translateHeader} {
		originals := pattern.FindAllString(source, -1)
		if len(originals) == 0 {
			continue
		}
		index := 0
		for i, line := range lines {
			if !pattern.MatchString(line) {
				continue
			}
			if index < len(originals) {
				lines[i] = originals[index]
			}
			index++
		}
	}
	return strings.Join(lines, "\n")
}
