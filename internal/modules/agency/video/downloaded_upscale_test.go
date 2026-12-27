package agencyvideo

import (
	"context"
	"encoding/base64"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"synapta/internal/modules/agency"
	"synapta/internal/worker"
	inferencev1 "synapta/internal/worker/proto"

	"google.golang.org/grpc"
)

// captureWorker guarda lo que el generator manda al worker: la prueba de que
// la imagen del pedido llega en `reference_image`.
type captureWorker struct {
	inferencev1.UnimplementedInferenceServiceServer
	outputDir string

	mu     sync.Mutex
	image  []byte
	prompt string
	seen   bool
}

func (c *captureWorker) GenerateMedia(
	req *inferencev1.MediaGenerationRequest,
	srv inferencev1.InferenceService_GenerateMediaServer,
) error {
	c.mu.Lock()
	c.image = append([]byte(nil), req.ReferenceImage...)
	c.prompt = req.Prompt
	c.seen = true
	c.mu.Unlock()

	artifact := filepath.Join(c.outputDir, req.JobId+".png")
	if err := os.WriteFile(artifact, []byte("fake-png"), 0o644); err != nil {
		return err
	}
	return srv.Send(&inferencev1.GenerationProgressResponse{
		JobId: req.JobId, Status: "COMPLETED", Percentage: 100, OutputFilePath: artifact,
	})
}

func (c *captureWorker) request() (image []byte, prompt string, seen bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]byte(nil), c.image...), c.prompt, c.seen
}

func serveCapture(t *testing.T, c *captureWorker) string {
	t.Helper()
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv := grpc.NewServer()
	inferencev1.RegisterInferenceServiceServer(srv, c)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	return lis.Addr().String()
}

// waitRequest espera a que el worker reciba el job (el stream corre aparte).
func waitRequest(t *testing.T, c *captureWorker) ([]byte, string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if image, prompt, seen := c.request(); seen {
			return image, prompt
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("el worker no recibió el job")
	return nil, ""
}

func upscaleRequest(dataURL string) *agency.GeneratorRequest {
	return &agency.GeneratorRequest{
		Model:    "SD-x4-Upscaler",
		Content:  []agency.ContentItem{{Type: "image", DataURL: dataURL}},
		Duration: 0,
		Ratio:    "1:1",
	}
}

func TestUpscaleJobSendsTheDataURLImage(t *testing.T) {
	t.Chdir(t.TempDir())

	workerFake := &captureWorker{outputDir: t.TempDir()}
	g := NewDownloadedGenerator(worker.NewClient(), serveCapture(t, workerFake), ".")

	png := []byte("\x89PNG\r\n\x1a\nimage-bytes")
	dataURL := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)

	// Sin texto: un upscale se explica con la imagen del pedido.
	if _, err := g.Generate(upscaleRequest(dataURL)); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	image, prompt := waitRequest(t, workerFake)
	if string(image) != string(png) {
		t.Fatalf("reference_image = %q, want %q", image, png)
	}
	if prompt != "" {
		t.Fatalf("prompt = %q, want vacío", prompt)
	}
}

func TestUpscaleJobDownloadsThePublicImageURL(t *testing.T) {
	t.Chdir(t.TempDir())

	png := []byte("\x89PNG\r\n\x1a\nserved-image")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(png)
	}))
	t.Cleanup(server.Close)

	workerFake := &captureWorker{outputDir: t.TempDir()}
	g := NewDownloadedGenerator(worker.NewClient(), serveCapture(t, workerFake), ".")

	if _, err := g.Generate(upscaleRequest(server.URL + "/files/foto.png")); err != nil {
		t.Fatalf("Generate: %v", err)
	}

	image, _ := waitRequest(t, workerFake)
	if string(image) != string(png) {
		t.Fatalf("reference_image = %q, want %q", image, png)
	}
}

func TestDownloadedJobStillNeedsTextWithoutImage(t *testing.T) {
	t.Chdir(t.TempDir())

	workerFake := &captureWorker{outputDir: t.TempDir()}
	g := NewDownloadedGenerator(worker.NewClient(), serveCapture(t, workerFake), ".")

	req := &agency.GeneratorRequest{Model: "Wan2.1-T2V-1.3B", Ratio: "16:9"}
	if _, err := g.Generate(req); err == nil {
		t.Fatal("Generate sin texto ni imagen debía fallar")
	}
	_ = context.Background()
}
