package model

import "testing"

// El upscaler del worker usa mode "upscale" y se sirve por el flujo de imagen:
// el Estudio lo lista junto a los modelos de imagen y manda la imagen del job.
func TestUpscaleModeIsServedAsImage(t *testing.T) {
	if got := ModalityForWorkerMode("upscale"); got != ModalityImage {
		t.Fatalf("ModalityForWorkerMode(\"upscale\") = %q, want %q", got, ModalityImage)
	}
	// El modo crudo no se pierde: el panel lo muestra desde Downloaded.Mode.
	if got := workerModeToModality("video"); got != ModalityVideo {
		t.Fatalf("ModalityForWorkerMode(\"video\") = %q, want %q", got, ModalityVideo)
	}
}
