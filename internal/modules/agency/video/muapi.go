// MuAPI video generator.
//
// MuAPI (https://muapi.ai) is a single API in front of many video models
// (Veo, Kling, Wan, Sora, …). Each model is its own route: POST
// {base}/api/v1/{model-id} submits the job and returns a request id,
// GET {base}/api/v1/predictions/{id}/result polls it, and the finished clip
// arrives in outputs[0].
//
// Auth is the tenant's own key in the x-api-key header (no bearer scheme).
// Catalog entries are named "muapi/<model-id>", so Match only claims that
// prefix and the curated catalog keeps its own generators.
package agencyvideo

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"synapta/config"
	"synapta/internal/modules/agency"
	"synapta/internal/utils"
)

const (
	// MuapiBaseURL is the provider's API origin.
	MuapiBaseURL = "https://api.muapi.ai"
	// muapiPrefix namespaces every MuAPI model in the catalog.
	muapiPrefix = "muapi/"
	// muapiPredictionsPath is the poll route: results are addressed by
	// request id, not by model.
	muapiPredictionsPath = "/api/v1/predictions/"
	// muapiTimeout bounds a submit/poll round-trip. Generations take
	// minutes; polling is driven by the core.
	muapiTimeout = 120 * time.Second
)

// MuapiGenerator runs async video generation through MuAPI.
type MuapiGenerator struct {
	httpClient *http.Client
}

// NewMuapiGenerator builds the MuAPI video generator.
func NewMuapiGenerator() *MuapiGenerator {
	return &MuapiGenerator{httpClient: &http.Client{Timeout: muapiTimeout}}
}

// Name returns the generator name declared by the catalog entries.
func (g *MuapiGenerator) Name() string { return "muapi" }

// ContentType returns "video".
func (g *MuapiGenerator) ContentType() string { return "video" }

// Match reports whether the model name is a MuAPI model ("muapi/<id>").
func (g *MuapiGenerator) Match(modelName string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(modelName)), muapiPrefix)
}

// Validate checks the request against the MuAPI constraints shared by its
// video models. Durations and resolutions differ per model, so only the outer
// range is enforced here; the provider rejects the rest with its own message.
func (g *MuapiGenerator) Validate(req *agency.GeneratorRequest) error {
	errs := agency.ValidateCommon(req)
	if errs.HasErrors() {
		return errs
	}
	if !g.Match(req.Model) {
		errs.Add("model", "is not a MuAPI model (expected muapi/<model-id>)")
	}
	if req.Ratio != "" && !ValidRatios[req.Ratio] {
		errs.Add("ratio", "unsupported value: "+req.Ratio)
	}
	if req.Resolution != "" && !ValidResolutionsVideo[req.Resolution] {
		errs.Add("resolution", "must be one of: 480p, 720p, 1080p")
	}
	if req.Duration < 0 || req.Duration > 30 {
		errs.Add("duration", "must be between 1 and 30 seconds")
	}
	if errs.HasErrors() {
		return errs
	}
	return nil
}

// Generate submits the video job. The provider's request id becomes the task
// id, so GetStatus can poll it without extra state.
func (g *MuapiGenerator) Generate(req *agency.GeneratorRequest) (*agency.GeneratorResult, error) {
	payload := g.BuildPayload(req)

	result, err := g.doRequest(req.BaseURL+req.Endpoint, http.MethodPost, payload, muapiKey(req))
	if err != nil {
		return nil, err
	}

	taskID, _ := result["request_id"].(string)
	if taskID == "" {
		taskID, _ = result["id"].(string)
	}
	if taskID == "" {
		return nil, fmt.Errorf("no request id in MuAPI response")
	}

	return &agency.GeneratorResult{
		TaskID:  taskID,
		Model:   req.Model,
		Status:  config.STATUS_RUNNING,
		Outputs: []agency.OutputResource{},
		Raw:     result,
	}, nil
}

// GetStatus polls the prediction and downloads the clip on completion. The
// poll route is addressed by request id, so the endpoint is not used: the URL
// is built from the API base only.
func (g *MuapiGenerator) GetStatus(taskID, apiKey, baseURL, endpoint string) (*agency.GeneratorResult, error) {
	statusURL := strings.TrimRight(baseURL, "/") + muapiPredictionsPath + taskID + "/result"
	result, err := g.doRequest(statusURL, http.MethodGet, nil, apiKey)
	if err != nil {
		return nil, err
	}

	status := muapiStatus(result)
	switch status {
	case config.STATUS_SUCCESS:
		videoURL := muapiVideoURL(result)
		if videoURL == "" {
			return &agency.GeneratorResult{
				TaskID: taskID, Model: "muapi", Status: "succeeded_no_url",
				Outputs: []agency.OutputResource{}, Raw: result,
				Error: "Job completed but no video URL was found in the response.",
			}, nil
		}
		localName := fmt.Sprintf("muapi_%d_%s.mp4", time.Now().UnixMilli(), taskID)
		outputs := []agency.OutputResource{{URL: videoURL, Type: "video"}}
		if local, derr := utils.SaveURLOutput(videoURL, localName); derr == nil {
			outputs[0].LocalURL = local
		}
		return &agency.GeneratorResult{
			TaskID: taskID, Model: "muapi", Status: status,
			Outputs: outputs, Raw: result,
		}, nil

	case config.STATUS_FAILED:
		return &agency.GeneratorResult{
			TaskID: taskID, Model: "muapi", Status: status,
			Outputs: []agency.OutputResource{}, Raw: result,
			Error: agency.ExtractError(result, "MuAPI video generation failed"),
		}, nil

	case config.STATUS_CANCELLED:
		return &agency.GeneratorResult{
			TaskID: taskID, Model: "muapi", Status: status,
			Outputs: []agency.OutputResource{}, Raw: result,
			Error: "MuAPI job was cancelled",
		}, nil
	}

	return &agency.GeneratorResult{
		TaskID: taskID, Model: "muapi", Status: status,
		Outputs: []agency.OutputResource{}, Raw: result,
	}, nil
}

// CancelTask reports that MuAPI documents no cancellation route: submitted
// jobs run to completion (or fail) on the provider side.
func (g *MuapiGenerator) CancelTask(taskID, apiKey, baseURL, endpoint string) error {
	return fmt.Errorf("MuAPI jobs cannot be cancelled once submitted")
}

// BuildPayload builds the MuAPI submit body. MuAPI takes the model id in the
// URL, so the payload carries only generation parameters. A reference image
// travels as image_url (the provider runs the model's image-to-video route).
func (g *MuapiGenerator) BuildPayload(req *agency.GeneratorRequest) map[string]interface{} {
	payload := map[string]interface{}{
		"prompt": agency.CompileContentText(req.Content),
	}
	if req.Ratio != "" {
		payload["aspect_ratio"] = req.Ratio
	}
	if req.Duration > 0 {
		payload["duration"] = req.Duration
	}
	if req.Resolution != "" {
		payload["resolution"] = req.Resolution
	}
	for _, item := range req.Content {
		if item.Type != "image" {
			continue
		}
		imageURL := strings.TrimSpace(item.DataURL)
		if imageURL == "" {
			imageURL = strings.TrimSpace(item.ID)
		}
		if imageURL != "" {
			payload["image_url"] = imageURL
			break
		}
	}
	return payload
}

// muapiKey returns the tenant's MuAPI key. The core passes it as APIKey (the
// plain secret); AuthKey is the fallback for callers that only carry that.
func muapiKey(req *agency.GeneratorRequest) string {
	if key := strings.TrimSpace(req.APIKey); key != "" {
		return key
	}
	return strings.TrimSpace(req.AuthKey)
}

// muapiStatus normalizes the provider status to Synapta's.
func muapiStatus(result map[string]interface{}) string {
	raw, _ := result["status"].(string)
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "completed", "succeeded", "success":
		return config.STATUS_SUCCESS
	case "failed", "error":
		return config.STATUS_FAILED
	case "cancelled", "canceled":
		return config.STATUS_CANCELLED
	default: // pending, processing, starting (and unknowns while polling)
		return config.STATUS_RUNNING
	}
}

// muapiVideoURL finds the finished clip in outputs[0] (the documented shape)
// with url / video_url as fallbacks.
func muapiVideoURL(result map[string]interface{}) string {
	if outputs, ok := result["outputs"].([]interface{}); ok {
		for _, raw := range outputs {
			if u, ok := raw.(string); ok && videoURLPattern.MatchString(strings.TrimSpace(u)) {
				return strings.TrimSpace(u)
			}
		}
	}
	for _, key := range []string{"url", "video_url"} {
		if u, ok := result[key].(string); ok && videoURLPattern.MatchString(strings.TrimSpace(u)) {
			return strings.TrimSpace(u)
		}
	}
	return ""
}

// doRequest sends a JSON request to the MuAPI API and decodes the answer.
// MuAPI authenticates with the x-api-key header only.
func (g *MuapiGenerator) doRequest(url, method string, body interface{}, apiKey string) (map[string]interface{}, error) {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("failed to marshal MuAPI payload: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		return nil, fmt.Errorf("failed to create MuAPI request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("x-api-key", key)
	}

	resp, err := g.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("MuAPI request failed: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return nil, fmt.Errorf("failed to read MuAPI response: %w", err)
	}

	var result map[string]interface{}
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("MuAPI response parse error: %s", truncateVideoBody(raw))
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("MuAPI error %d: %s", resp.StatusCode, agency.ExtractError(result, string(raw)))
	}
	return result, nil
}
