package writingcopilot

import (
	"strings"
	"testing"
)

func TestPreserveStructuredLinesKeepsTimecodeAndHeader(t *testing.T) {
	source := "PROMPT 1 de 1 | TEST\nTIMECODE: 00:00–00:05\nWide shot of @Chica.jpg."
	translated := "PROMPT 1 de 1 | PRUEBA\nTIMECODE: 00:0000:05\nPlano general de @Chica.jpg."
	got := preserveStructuredLines(source, translated)
	for _, want := range []string{
		"PROMPT 1 de 1 | TEST",
		"TIMECODE: 00:00–00:05",
		"Plano general de @Chica.jpg.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("preserveStructuredLines() = %q, falta %q", got, want)
		}
	}
	if strings.Contains(got, "00:0000:05") {
		t.Errorf("conservo el timecode corrupto: %q", got)
	}
}
