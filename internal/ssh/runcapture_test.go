package ssh

import (
	"bytes"
	"strings"
	"testing"
)

// What a command prints beyond the limit is taken and dropped: it neither
// fills the memory nor stops the command.
func TestHeadWriter(t *testing.T) {
	var w headWriter
	chunk := bytes.Repeat([]byte("y\n"), 50*1024)
	for i := 0; i < 20; i++ {
		if n, err := w.Write(chunk); n != len(chunk) || err != nil {
			t.Fatal(n, err)
		}
	}
	if len(w.buf) != runCaptureLimit || !strings.HasSuffix(w.text(), "[output truncated]") {
		t.Errorf("%d kept", len(w.buf))
	}
	w = headWriter{}
	_, _ = w.Write([]byte("ok"))
	if w.text() != "ok" {
		t.Errorf("%q", w.text())
	}
}
