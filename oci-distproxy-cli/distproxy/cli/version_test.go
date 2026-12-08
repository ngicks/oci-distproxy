package cli

import (
	"strings"
	"testing"
)

func TestRenderVersion(t *testing.T) {
	var b strings.Builder

	if err := RenderVersion(&b, "v1.2.3"); err != nil {
		t.Fatal(err)
	}

	if b.String() != "v1.2.3\n" {
		t.Errorf("RenderVersion = %q, want one line", b.String())
	}
}
