package agencyvideo

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"synapta/internal/modules/agency"
)

// muapiServer mimics the MuAPI video routes: POST /api/v1/<model-id> submits,
// GET /api/v1/predictions/<id>/result polls, and the clip is a plain file.
func muapiServer(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/veo3-fast-text-to-video", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("submit method = %s, want POST", r.Method)
		}
		if r.Header.Get("x-api-key") != "key" {
			t.Errorf("submit x-api-key = %q, want key", r.Header.Get("x-api-key"))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"request_id":"req-1","status":"processing"}`))
	})
	mux.HandleFunc("/api/v1/predictions/req-1/result", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "key" {
			t.Errorf("poll x-api-key = %q, want key", r.Header.Get("x-api-key"))
		}
		clip := "http://" + r.Host + "/clip.mp4"
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"completed","outputs":["` + clip + `"]}`))
	})
	mux.HandleFunc("/clip.mp4", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("fake-mp4-bytes"))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func muapiRequest() *agency.GeneratorRequest {
	return &agency.GeneratorRequest{
		Model:      "muapi/veo3-fast-text-to-video",
		Endpoint:   "/api/v1/veo3-fast-text-to-video",
		Content:    []agency.ContentItem{{Type: "text", Text: "a red panda astronaut"}},
		Duration:   8,
		Ratio:      "16:9",
		Resolution: "720p",
		APIKey:     "key",
	}
}

func TestMuapiMatch(t *testing.T) {
	g := NewMuapiGenerator()
	cases := map[string]bool{
		"muapi/veo3-fast-text-to-video": true,
		"MuAPI/wan2.2-text-to-video":    true,
		"openrouter/google/veo-3.1":     false,
		"dreamina-seedance-2-0-260128":  false,
		"higgsfield-soul-2-standard":    false,
		"Wan2.2-TI2V-5B":                false,
		"":                              false,
	}
	for name, want := range cases {
		if got := g.Match(name); got != want {
			t.Errorf("Match(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestMuapiBuildPayload(t *testing.T) {
	g := NewMuapiGenerator()
	req := muapiRequest()
	req.Content = append(req.Content, agency.ContentItem{Type: "image", DataURL: "https://cdn/x.png"})
	p := g.BuildPayload(req)

	if p["prompt"] != "a red panda astronaut." {
		t.Fatalf("prompt = %v", p["prompt"])
	}
	if p["aspect_ratio"] != "16:9" || p["resolution"] != "720p" || p["duration"] != 8 {
		t.Fatalf("payload = %v", p)
	}
	if p["image_url"] != "https://cdn/x.png" {
		t.Fatalf("image_url = %v, want the reference image", p["image_url"])
	}
	if _, ok := p["model"]; ok {
		t.Fatalf("payload must not carry the model id (it travels in the URL): %v", p)
	}
}

func TestMuapiGenerateAndStatus(t *testing.T) {
	t.Chdir(t.TempDir())
	srv := muapiServer(t)
	g := NewMuapiGenerator()

	req := muapiRequest()
	req.BaseURL = srv.URL
	res, err := g.Generate(req)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if res.TaskID != "req-1" || res.Status != "running" {
		t.Fatalf("submit = %+v", res)
	}

	st, err := g.GetStatus("req-1", "key", srv.URL, req.Endpoint)
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if st.Status != "succeeded" {
		t.Fatalf("status = %+v", st)
	}
	if len(st.Outputs) != 1 || st.Outputs[0].URL == "" || st.Outputs[0].LocalURL == "" {
		t.Fatalf("outputs = %+v", st.Outputs)
	}
}

func TestMuapiStatusAndErrors(t *testing.T) {
	if got := muapiStatus(map[string]interface{}{"status": "processing"}); got != "running" {
		t.Errorf("processing = %q, want running", got)
	}
	if got := muapiStatus(map[string]interface{}{"status": "failed"}); got != "failed" {
		t.Errorf("failed = %q, want failed", got)
	}
	if got := muapiStatus(map[string]interface{}{"status": "cancelled"}); got != "cancelled" {
		t.Errorf("cancelled = %q, want cancelled", got)
	}
	if got := muapiStatus(map[string]interface{}{"status": "completed"}); got != "succeeded" {
		t.Errorf("completed = %q, want succeeded", got)
	}
	if got := muapiVideoURL(map[string]interface{}{"status": "completed"}); got != "" {
		t.Errorf("url without outputs = %q, want empty", got)
	}
}

func TestMuapiValidate(t *testing.T) {
	g := NewMuapiGenerator()
	if err := g.Validate(muapiRequest()); err != nil {
		t.Fatalf("valid request: %v", err)
	}

	badResolution := muapiRequest()
	badResolution.Resolution = "8K"
	if err := g.Validate(badResolution); err == nil {
		t.Fatal("expected resolution error")
	}

	badRatio := muapiRequest()
	badRatio.Ratio = "7:3"
	if err := g.Validate(badRatio); err == nil {
		t.Fatal("expected ratio error")
	}

	badDuration := muapiRequest()
	badDuration.Duration = 45
	if err := g.Validate(badDuration); err == nil {
		t.Fatal("expected duration error")
	}

	foreign := muapiRequest()
	foreign.Model = "dreamina-seedance-2-0-260128"
	if err := g.Validate(foreign); err == nil {
		t.Fatal("expected foreign-model error")
	}

	if err := g.CancelTask("req-1", "", "", ""); err == nil ||
		!strings.Contains(err.Error(), "cannot be cancelled") {
		t.Fatalf("cancel = %v, want honest unsupported error", err)
	}
}

func TestMuapiGenerateWithoutIDFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"processing"}`))
	}))
	t.Cleanup(srv.Close)

	req := muapiRequest()
	req.BaseURL = srv.URL
	if _, err := NewMuapiGenerator().Generate(req); err == nil ||
		!strings.Contains(err.Error(), "no request id") {
		t.Fatalf("Generate without id = %v, want 'no request id' error", err)
	}
}
