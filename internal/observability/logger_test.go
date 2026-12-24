package observability

import (
	"bytes"
	"strings"
	"testing"
)

func TestNewLoggerWritesReadableConsoleLines(t *testing.T) {
	var output bytes.Buffer
	logger := newLogger(&output, "info")
	logger.Info("📩 incoming message", "from", "15550000001@s.whatsapp.net", "to", "15550000002@s.whatsapp.net")
	logger.Debug("hidden")

	got := output.String()
	for _, want := range []string{
		"level=🟢INFO",
		"msg=\"📩 incoming message\"",
		"from=15550000001@s.whatsapp.net",
		"to=15550000002@s.whatsapp.net",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("logger output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "hidden") {
		t.Fatalf("debug message should be filtered at info level:\n%s", got)
	}
}
