package codex_test

import (
	"testing"

	"github.com/delhombre/cxa/pkg/codex"
)

func TestValidateAccountName(t *testing.T) {
	for _, name := range []string{"personal", "work account", "client-2"} {
		if err := codex.ValidateAccountName(name); err != nil {
			t.Fatalf("valid name %q rejected: %v", name, err)
		}
	}
	for _, name := range []string{"", ".", "..", "../work", `team\work`, "team/work"} {
		if err := codex.ValidateAccountName(name); err == nil {
			t.Fatalf("unsafe name %q accepted", name)
		}
	}
}
