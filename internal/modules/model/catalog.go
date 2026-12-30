// Package model defines the READ-ONLY AI model catalog.
//
// Models are part of the implementation — they are NOT created by users and
// NOT stored in the database. Each model belongs to exactly one modality
// (video, audio, image, text) and declares which credential provider it needs.
// Per-tenant credentials live in the `credential` module.
package model

import "strings"

// Modality of a model.
type Modality string

const (
	ModalityVideo Modality = "video"
	ModalityAudio Modality = "audio"
	ModalityImage Modality = "image"
	ModalityText  Modality = "text"
)

// CredentialProvider identifies whose credentials a model requires.
type CredentialProvider string

const (
	ProviderBytePlus   CredentialProvider = "byteplus"
	ProviderGemini     CredentialProvider = "gemini"
	ProviderAnthropic  CredentialProvider = "anthropic"
	ProviderHiggsfield CredentialProvider = "higgsfield"
	// ProviderMuapi is MuAPI: one API in front of many video models. Models
	// are named "muapi/<model-id>" and each id is its own route.
	ProviderMuapi CredentialProvider = "muapi"
)

// ModelType distinguishes how a model is served:
//   - "api": external provider HTTP API (per-tenant credentials).
//   - "downloaded": weights executed by the inference worker (gRPC). Listed
//     live from the worker; never cached by Synapta.
type ModelType string

const (
	TypeAPI        ModelType = "api"
	TypeDownloaded ModelType = "downloaded"
)

// IsValidType reports whether the type filter string is one of the two.
func IsValidType(s string) bool {
	switch ModelType(strings.ToLower(s)) {
	case TypeAPI, TypeDownloaded:
		return true
	}
	return false
}

// Model is a single catalog entry (defined in code, immutable at runtime).
type Model struct {
	// Name is the stable identifier clients send in generation requests.
	Name string `json:"name"`
	// Modality: video | audio | image | text.
	Modality Modality `json:"modality"`
	// Generator name registered in the agency pipeline that serves this model.
	Generator string `json:"generator"`
	// CredentialProvider whose per-tenant credential is required.
	// Empty for downloaded models (they run on our own worker).
	CredentialProvider CredentialProvider `json:"credential_provider,omitempty"`
	// Type: "api" | "downloaded". Derived from Downloaded at init.
	Type ModelType `json:"type"`
	// Downloaded carries inference-worker details; nil for API models.
	Downloaded *DownloadedModel `json:"downloaded,omitempty"`
	// BaseURL is the provider API base origin (scheme://host[/path]).
	BaseURL string `json:"base_url,omitempty"`
	// Endpoint is the provider API route appended to BaseURL.
	Endpoint string `json:"endpoint,omitempty"`
	// ImageEndpoint is the model's verified image-to-video twin route. When a
	// generation request carries reference images, the core submits to this
	// route instead of Endpoint (text-to-video schemas silently drop image
	// fields, which would ignore the user's reference entirely).
	ImageEndpoint string `json:"image_endpoint,omitempty"`
	// ReferenceEndpoint is the model's multi-reference route (image_urls /
	// video_urls / audio_urls arrays). Used when the request carries more than
	// one reference, which the single-image i2v route cannot express.
	ReferenceEndpoint string `json:"reference_endpoint,omitempty"`
	// GallerySync: uploads reference files to the BytePlus asset library
	// before generation and references them as asset://<id>.
	GallerySync bool `json:"gallery_sync"`
	// MaxReferences is how many input reference images the model accepts.
	// Zero means the model is text-only (or the capability is unknown), so
	// tools that depend on reference images can filter it out.
	MaxReferences int `json:"max_references,omitempty"`
	// Reasoning reports that a text model accepts reasoning controls. The
	// agency "brain" only offers text models with this flag, so image/video
	// generators and plain chat models never leak into that picker.
	Reasoning bool `json:"reasoning,omitempty"`
	// InputModalities lists what a text model can read besides text (image,
	// video, audio, file), as the provider declares it. Empty when unknown.
	InputModalities []string `json:"input_modalities,omitempty"`
	// DisplayName for UIs.
	DisplayName string `json:"display_name"`
	// Recommended marks the platform-curated efficient models (master pref).
	Recommended bool `json:"recommended,omitempty"`
	// RecommendTags holds the master's recommendation labels (empty when
	// not recommended).
	RecommendTags []string `json:"recommend_tags,omitempty"`
	// Favorite marks a master or tenant favorite: it sorts first in listings.
	Favorite bool `json:"favorite,omitempty"`
	// Metadata holds the master's free key-value notes for this model (costs,
	// warnings, …). Empty when the catalog row has none.
	Metadata map[string]string `json:"metadata,omitempty"`
	// Defaults the UI can offer (ratios, resolutions, durations).
	Defaults Defaults `json:"defaults"`
	// WorkerID identifies the paired GPU that reported this entry when the
	// catalog comes from bridge snapshots. Empty for central/live entries:
	// there the worker is the back's own, addressed by BM_WORKER_ADDR.
	WorkerID string `json:"worker_id,omitempty"`
	// WorkerName is that GPU's display name, so the UI can say where a
	// download will run.
	WorkerName string `json:"worker_name,omitempty"`
	// WorkerVersion is the bridge agent version behind the snapshot: the UI
	// can spot a stale agent still reporting an old catalog.
	WorkerVersion string `json:"worker_version,omitempty"`
}

// DownloadedModel describes a model whose weights run on the inference
// worker. Every field is reported live by the worker's ListModels
// RPC; Synapta never persists or caches it.
type DownloadedModel struct {
	// Mode as the worker reports it: image | video | tts | audio.
	Mode string `json:"mode"`
	// Engine: diffusers | v1_bridge | mock.
	Engine string `json:"engine"`
	// Pipeline family inside the worker's engine factory.
	Pipeline string `json:"pipeline"`
	// Repo is the Hugging Face repository holding the weights.
	Repo string `json:"repo,omitempty"`
	// Steps the worker runs by default for this model.
	Steps int32 `json:"steps"`
	// VRAMGb is the worker's declared VRAM requirement.
	VRAMGb int32 `json:"vram_gb"`
	// Family groups related models (sd, sdxl, wan, ...).
	Family string `json:"family,omitempty"`
	// Tasks the model can do (text-to-image, image-to-video, ...). Empty on
	// workers older than the field; the panel then derives a fallback label.
	Tasks []string `json:"tasks,omitempty"`
	// Available: false when the worker lists the model but cannot run it
	// (missing provider configuration, weights not downloaded, or an
	// unmounted external volume).
	Available bool `json:"available"`
	// Downloaded reports complete weights on disk. It is what the panel uses
	// to offer "delete weights" instead of "download"; Available is not the
	// same question (a mounted-volume or engine check can differ).
	Downloaded bool `json:"downloaded"`
	// Downloading reports an in-progress background weights download.
	Downloading bool `json:"downloading"`
	// DownloadPercent is the live 0-100 progress of that download.
	DownloadPercent float32 `json:"download_percent"`
	// SizeBytes is the on-disk weight size when downloaded (0 otherwise).
	SizeBytes int64 `json:"size_bytes"`
	// DownloadError carries the last download failure, if any.
	DownloadError string `json:"download_error,omitempty"`
	// DownloadPath is the absolute path the worker reports for the weights
	// on its own disk. Empty when it has no weights folder (or an older
	// worker that predates the field). Never rewritten here: the path means
	// nothing on the back's filesystem.
	DownloadPath string `json:"download_path,omitempty"`
	// Notes from the worker catalog.
	Notes string `json:"notes,omitempty"`
}

// Defaults enumerates the options a modality supports.
type Defaults struct {
	Ratios      []string `json:"ratios,omitempty"`
	Resolutions []string `json:"resolutions,omitempty"`
	Durations   []int    `json:"durations,omitempty"`
}

// catalog is the single source of truth for every API model Synapta can run.
// Downloaded models are NOT listed here: they arrive live from the worker
// (see live.go). init() labels every static entry as TypeAPI.
var catalog = []Model{
	// ─── Video ────────────────────────────────────────────────
	{
		Name: "dreamina-seedance-2-0-260128", Modality: ModalityVideo,
		Generator: "seedance", CredentialProvider: ProviderBytePlus,
		BaseURL:     "https://ark.ap-southeast.bytepluses.com/api/v3",
		Endpoint:    "/contents/generations/tasks",
		DisplayName: "Seedance 2.0",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
			Resolutions: []string{"480p", "720p", "1080p"},
			Durations:   []int{5, 10},
		},
	},
	{
		Name: "dreamina-seedance-2-0-gallery", Modality: ModalityVideo,
		Generator: "seedance-gallery", CredentialProvider: ProviderBytePlus,
		BaseURL:     "https://ark.ap-southeast.bytepluses.com/api/v3",
		Endpoint:    "/contents/generations/tasks",
		GallerySync: true, DisplayName: "Seedance 2.0 Gallery",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
			Resolutions: []string{"480p", "720p", "1080p"},
			Durations:   []int{5, 10},
		},
	},
	{
		Name: "dreamina-seedance-2-5-260628", Modality: ModalityVideo,
		Generator: "seedance25", CredentialProvider: ProviderBytePlus,
		BaseURL:     "https://ark.ap-southeast.bytepluses.com/api/v3",
		Endpoint:    "/contents/generations/tasks",
		DisplayName: "Seedance 2.5",
		Defaults: Defaults{
			Ratios:      []string{"adaptive", "16:9", "9:16", "1:1", "4:3", "3:4", "21:9"},
			Resolutions: []string{"480p", "720p", "1080p"},
			Durations:   []int{5, 30},
		},
	},

	// ─── Image ────────────────────────────────────────────────
	// Order matters: the front resolves "Automático" to the first image
	// model of this list, so Higgsfield (single API key) comes before
	// BytePlus/Google ones. Curated additions — Endpoint IDs verified
	// against docs.higgsfield.ai.
	{
		Name: "higgsfield-soul-2-standard", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/higgsfield-ai/soul/v2/standard",
		DisplayName: "Soul 2",
		Defaults: Defaults{
			Ratios: []string{"1:1", "4:3", "3:4", "3:2", "2:3", "5:4", "4:5", "16:9", "9:16", "21:9"},
			// The standard tier only accepts 720p/1080p (the provider rejects
			// 2K/4K here with "resolution: '2K' is not one of [...]").
			Resolutions: []string{"720p", "1080p"},
		},
	},
	{
		Name: "higgsfield-ideogram-4-0", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:       "https://api.higgsfield.ai",
		Endpoint:      "/ideogram/v4.0",
		DisplayName:   "Ideogram 4.0",
		MaxReferences: 1,
		Defaults: Defaults{
			Ratios:      []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "5:4", "4:5"},
			Resolutions: nil, // no resolution tier: rendering_speed-driven
		},
	},
	{
		Name: "higgsfield-recraft-4-1", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/recraft/v4.1/text-to-image",
		DisplayName: "Recraft 4.1",
		Defaults: Defaults{
			Ratios:      []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "5:4", "4:5"},
			Resolutions: []string{"1K"},
		},
	},
	// Curated additions — Endpoint IDs verified against docs.higgsfield.ai
	// and the official JS/Python SDK examples (2026-10). They share the
	// generic payload (prompt + aspect_ratio); the generator adds
	// family-specific fields only for soul/ideogram/recraft.
	{
		Name: "higgsfield-flux-kontext-max", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/flux-pro/kontext/max/text-to-image",
		DisplayName: "Flux Kontext Max",
		Defaults: Defaults{
			Ratios: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"},
		},
	},
	{
		Name: "higgsfield-seedream-4-0", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/bytedance/seedream/v4/text-to-image",
		DisplayName: "Seedream 4.0",
		Defaults: Defaults{
			Ratios: []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3"},
		},
	},
	{
		Name: "higgsfield-marketing-studio", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/marketing-studio/image",
		DisplayName: "Marketing Studio Image",
		Defaults: Defaults{
			Ratios: []string{"1:1", "16:9", "9:16", "4:3", "3:4"},
		},
	},
	{
		Name: "higgsfield-marketing-sunburst", Modality: ModalityImage,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/marketing-studio/image/sunburst",
		DisplayName: "Marketing Studio Sunburst",
		Defaults: Defaults{
			Ratios: []string{"1:1", "16:9", "9:16", "4:3", "3:4"},
		},
	},
	{
		Name: "dola-seedream-5-0-pro-260628", Modality: ModalityImage,
		Generator: "seedream", CredentialProvider: ProviderBytePlus,
		BaseURL:       "https://ark.ap-southeast.bytepluses.com/api/v3",
		Endpoint:      "/images/generations",
		DisplayName:   "Dola Seedream 5.0 Pro",
		MaxReferences: 10,
		Defaults: Defaults{
			Ratios:      []string{"1:1", "16:9", "9:16", "4:3", "3:4"},
			Resolutions: []string{"720p", "1080p", "2K"},
		},
	},
	{
		Name: "gemini-nano-banana", Modality: ModalityImage,
		Generator: "gemini-nano", CredentialProvider: ProviderGemini,
		BaseURL:       "https://generativelanguage.googleapis.com",
		Endpoint:      "/v1beta/models/gemini-nano-banana:generateContent",
		DisplayName:   "Gemini Nano Banana",
		MaxReferences: 3,
		Defaults: Defaults{
			Ratios:      []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4"},
			Resolutions: []string{"1K", "2K", "4K"},
		},
	},
	{
		Name: "gemini-3-pro-image-preview", Modality: ModalityImage,
		Generator: "gemini-nano-pro", CredentialProvider: ProviderGemini,
		BaseURL:       "https://generativelanguage.googleapis.com",
		Endpoint:      "/v1beta/models/gemini-3-pro-image-preview:generateContent",
		DisplayName:   "Gemini 3 Pro Image",
		MaxReferences: 14,
		Defaults: Defaults{
			Ratios:      []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4"},
			Resolutions: []string{"1K", "2K", "4K"},
		},
	},
	{
		Name: "gemini-3.1-flash-image-preview", Modality: ModalityImage,
		Generator: "gemini-nano", CredentialProvider: ProviderGemini,
		BaseURL:       "https://generativelanguage.googleapis.com",
		Endpoint:      "/v1beta/models/gemini-3.1-flash-image-preview:generateContent",
		DisplayName:   "Gemini 3.1 Flash Image",
		MaxReferences: 14,
		Defaults: Defaults{
			Ratios:      []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4"},
			Resolutions: []string{"1K", "2K", "4K"},
		},
	},

	// ─── Text ─────────────────────────────────────────────────
	{
		Name: "claude-text", Modality: ModalityText,
		Generator: "claude-text", CredentialProvider: ProviderAnthropic,
		BaseURL:     "https://api.anthropic.com",
		Endpoint:    "/v1/messages",
		DisplayName: "Claude Text",
		Reasoning:   true,
	},

	// ─── Video (Higgsfield) ──────────────────────────────────
	{
		Name: "higgsfield-kling-3-0-turbo-t2v", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/kling-video/v3.0-turbo/text-to-video",
		DisplayName: "Kling 3.0 Turbo",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16", "1:1"},
			Resolutions: []string{"720p", "1080p"},
			Durations:   []int{3, 5, 10, 15},
		},
	},
	{
		Name: "higgsfield-wan-2-6-reference", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:           "https://api.higgsfield.ai",
		Endpoint:          "/wan/v2.6/reference-to-video",
		ReferenceEndpoint: "/wan/v2.6/reference-to-video",
		DisplayName:       "Wan 2.6 Reference",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16", "1:1", "4:3", "3:4"},
			Resolutions: []string{"720p", "1080p"},
			Durations:   []int{5, 10},
		},
	},
	// Curated additions — Endpoint IDs verified against docs.higgsfield.ai.
	// ImageEndpoint routes a t2v model with reference images to its verified
	// image-to-video twin (the strict t2v schema silently DROPS unknown fields
	// like image_urls, so the reference image would be ignored).
	{
		Name: "higgsfield-seedance-2-5-t2v", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:           "https://api.higgsfield.ai",
		Endpoint:          "/bytedance/seedance-2.5/text-to-video",
		ImageEndpoint:     "/bytedance/seedance-2.5/image-to-video",
		ReferenceEndpoint: "/bytedance/seedance-2.5/reference-to-video",
		DisplayName:       "Seedance 2.5",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "4:3", "1:1", "3:4", "9:16", "21:9"},
			Resolutions: []string{"480p", "720p"},
			Durations:   []int{4, 5, 8, 10, 15, 20, 25, 30},
		},
	},
	{
		Name: "higgsfield-seedance-2-5-i2v", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:           "https://api.higgsfield.ai",
		Endpoint:          "/bytedance/seedance-2.5/image-to-video",
		ReferenceEndpoint: "/bytedance/seedance-2.5/reference-to-video",
		DisplayName:       "Seedance 2.5 (Imagen a Video)",
		Defaults: Defaults{
			Ratios:      nil, // framing follows the input image
			Resolutions: []string{"480p", "720p"},
			Durations:   []int{4, 5, 8, 10, 15, 20, 25, 30},
		},
	},
	// Seedance 2.5 multi-reference: images, audio and video ride together as
	// ingredients (image_urls / audio_urls / video_urls) and aspect_ratio is
	// honoured. VideoMachine's default model.
	{
		Name: "higgsfield-seedance-2-5-reference", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:           "https://api.higgsfield.ai",
		Endpoint:          "/bytedance/seedance-2.5/reference-to-video",
		ReferenceEndpoint: "/bytedance/seedance-2.5/reference-to-video",
		DisplayName:       "Seedance 2.5 (Referencias)",
		Defaults: Defaults{
			Ratios:      []string{"9:16", "16:9", "4:3", "1:1", "3:4", "21:9"},
			Resolutions: []string{"480p", "720p"},
			Durations:   []int{4, 5, 8, 10, 15, 20, 25, 30},
		},
	},
	{
		Name: "higgsfield-minimax-h3-t2v", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/minimax/h3/text-to-video",
		DisplayName: "MiniMax H3 (2K)",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "4:3", "1:1", "3:4", "9:16", "21:9"},
			Resolutions: []string{"2K"},
			Durations:   []int{5, 8, 10, 12, 15},
		},
	},
	{
		Name: "higgsfield-ltx-2-5-pro-t2v", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/lightricks/ltx-2.5/text-to-video/pro",
		DisplayName: "LTX 2.5 Pro",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16"},
			Resolutions: []string{"720p", "1080p"},
			Durations:   []int{6, 8, 10},
		},
	},
	{
		Name: "higgsfield-happyhorse-1-1-t2v", Modality: ModalityVideo,
		Generator: "higgsfield", CredentialProvider: ProviderHiggsfield,
		BaseURL:     "https://api.higgsfield.ai",
		Endpoint:    "/alibaba/happy-horse/v1.1/text-to-video",
		DisplayName: "HappyHorse 1.1",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16", "1:1", "4:3", "3:4"},
			Resolutions: []string{"720p", "1080p"},
			Durations:   []int{3, 5, 8, 10, 15},
		},
	},

	// ─── Video (MuAPI) ────────────────────────────────────────
	// MuAPI hosts third-party models behind one key. The name carries the
	// provider prefix ("muapi/<model-id>") and each model id is its own
	// route under /api/v1. Durations and resolutions are the ones the
	// provider declares per model; empty means "whatever the provider
	// defaults to".
	{
		Name: "muapi/veo3-fast-text-to-video", Modality: ModalityVideo,
		Generator: "muapi", CredentialProvider: ProviderMuapi,
		BaseURL:     "https://api.muapi.ai",
		Endpoint:    "/api/v1/veo3-fast-text-to-video",
		DisplayName: "Veo 3 Fast (MuAPI)",
		Defaults: Defaults{
			Ratios: []string{"16:9", "9:16"},
		},
	},
	{
		Name: "muapi/veo3.1-text-to-video", Modality: ModalityVideo,
		Generator: "muapi", CredentialProvider: ProviderMuapi,
		BaseURL:     "https://api.muapi.ai",
		Endpoint:    "/api/v1/veo3.1-text-to-video",
		DisplayName: "Veo 3.1 (MuAPI)",
		Defaults: Defaults{
			Ratios: []string{"16:9", "9:16"},
		},
	},
	{
		Name: "muapi/kling-v2.5-turbo-pro-t2v", Modality: ModalityVideo,
		Generator: "muapi", CredentialProvider: ProviderMuapi,
		BaseURL:     "https://api.muapi.ai",
		Endpoint:    "/api/v1/kling-v2.5-turbo-pro-t2v",
		DisplayName: "Kling 2.5 Turbo Pro (MuAPI)",
		Defaults: Defaults{
			Ratios:    []string{"16:9", "9:16", "1:1"},
			Durations: []int{5, 10},
		},
	},
	{
		Name: "muapi/wan2.2-text-to-video", Modality: ModalityVideo,
		Generator: "muapi", CredentialProvider: ProviderMuapi,
		BaseURL:     "https://api.muapi.ai",
		Endpoint:    "/api/v1/wan2.2-text-to-video",
		DisplayName: "Wan 2.2 (MuAPI)",
		Defaults: Defaults{
			Ratios:      []string{"16:9", "9:16"},
			Resolutions: []string{"480p", "720p"},
			Durations:   []int{5, 8},
		},
	},
	{
		Name: "muapi/openai-sora-2-text-to-video", Modality: ModalityVideo,
		Generator: "muapi", CredentialProvider: ProviderMuapi,
		BaseURL:     "https://api.muapi.ai",
		Endpoint:    "/api/v1/openai-sora-2-text-to-video",
		DisplayName: "Sora 2 (MuAPI)",
		Defaults: Defaults{
			Ratios:    []string{"16:9", "9:16"},
			Durations: []int{4, 8, 12, 16, 20},
		},
	},
}

// init labels the static catalog: every entry without worker details is an
// API model. Downloaded entries are merged at request time in live.go.
func init() {
	for i := range catalog {
		catalog[i].Type = TypeAPI
	}
}

// List returns every static API model, optionally filtered by modality.
// An empty modality returns all models.
func List(modality Modality) []Model {
	out := make([]Model, 0, len(catalog))
	for _, m := range catalog {
		if modality == "" || m.Modality == modality {
			out = append(out, m)
		}
	}
	return out
}

// ByName resolves an API model by its exact name (case-insensitive), or nil.
// Downloaded models are not resolvable here: they live on the worker only.
func ByName(name string) *Model {
	lower := strings.ToLower(strings.TrimSpace(name))
	for i := range catalog {
		if strings.ToLower(catalog[i].Name) == lower {
			return &catalog[i]
		}
	}
	return nil
}

// ByGenerator returns every model served by a given generator name.
func ByGenerator(generator string) []Model {
	var out []Model
	for _, m := range catalog {
		if m.Generator == generator {
			out = append(out, m)
		}
	}
	return out
}

// IsGalleryModel reports whether the model syncs assets to BytePlus gallery.
func IsGalleryModel(modelName string) bool {
	m := ByName(modelName)
	return m != nil && m.GallerySync
}

// IsValidModality reports whether the modality string is one of the four.
func IsValidModality(s string) bool {
	switch Modality(strings.ToLower(s)) {
	case ModalityVideo, ModalityAudio, ModalityImage, ModalityText:
		return true
	}
	return false
}

// imageResolutionPreference is the order image generations try: 2K first
// (video references need resolution), then the highest tier the model exposes.
var imageResolutionPreference = []string{"2K", "4K", "1080p", "1K", "720p", "480p"}

// PreferredImageResolution returns the best image resolution a model supports:
// 2K when available, otherwise the highest declared tier. Empty when the model
// does not expose resolution tiers (the provider decides).
func PreferredImageResolution(supported []string) string {
	for _, preferred := range imageResolutionPreference {
		for _, tier := range supported {
			if strings.EqualFold(strings.TrimSpace(tier), preferred) {
				return tier
			}
		}
	}
	if len(supported) > 0 {
		return supported[0]
	}
	return ""
}
