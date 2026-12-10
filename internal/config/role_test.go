package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSaveRoleKeepsConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("VERSECAM_ROLE", "")
	if RoleChosen() {
		t.Fatal("sin config.json el rol no esta elegido")
	}
	if err := SaveRole("pm"); err != nil {
		t.Fatal(err)
	}
	if !RoleChosen() || Role() != RolePM {
		t.Fatalf("tras guardar: chosen=%v role=%s", RoleChosen(), Role())
	}

	path := filepath.Join(home, ".config", "versecam", "config.json")
	orig := `{"profiles":[{"name":"p","cmd":"kimi"}],"workspaces":[{"name":"a","root":"/r"}],"campo_futuro":{"x":1}}`
	if err := os.WriteFile(path, []byte(orig), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SaveRole("dev"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["role"] != "dev" || got["campo_futuro"] == nil || len(got["workspaces"].([]any)) != 1 || len(got["profiles"].([]any)) != 1 {
		t.Fatalf("SaveRole perdio campos: %s", raw)
	}
}
