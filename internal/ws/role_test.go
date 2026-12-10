package ws

import (
	"strings"
	"testing"
)

func TestWithRole(t *testing.T) {
	t.Setenv("VERSECAM_ROLE", "dev")
	if got := withRole("claude", "--mcp-config x"); got != "--mcp-config x" {
		t.Fatalf("dev no debe tocar los flags: %q", got)
	}
	t.Setenv("VERSECAM_ROLE", "pm")
	got := withRole("claude", "--mcp-config x")
	if !strings.Contains(got, "--append-system-prompt '") || !strings.Contains(got, "--disallowedTools '"+pmDisallowed+"'") {
		t.Fatalf("pm sin flags de rol: %q", got)
	}
	if strings.Contains(got, "\n") {
		t.Fatal("el comando no puede llevar saltos de linea")
	}
	if withRole("codex", "") != "" || withRole("kimi --x", "--x") != "--x" {
		t.Fatal("solo claude recibe los flags de rol")
	}
	if again := withRole("claude", got); again != got {
		t.Fatal("no debe duplicar el prompt")
	}
}
