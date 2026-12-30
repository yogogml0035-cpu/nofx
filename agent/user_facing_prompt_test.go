package agent

import (
	"strings"
	"testing"
)

func TestCleanUserFacingReplyInstruction(t *testing.T) {
	if cleanUserFacingReplyInstruction == "" {
		t.Fatal("expected clean user-facing reply instruction to be defined")
	}
	for _, want := range []string{"business language", "field names", "codes", "raw errors"} {
		if !strings.Contains(cleanUserFacingReplyInstruction, want) {
			t.Fatalf("clean reply instruction missing %q: %q", want, cleanUserFacingReplyInstruction)
		}
	}
}
