package ws

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestInheritProjectMCPApproval(t *testing.T) {
	ws := t.TempDir()
	worker := filepath.Join(ws, "workers", "w1")
	os.MkdirAll(filepath.Join(ws, ".claude"), 0o755)
	os.MkdirAll(filepath.Join(worker, ".claude"), 0o755)
	os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(`{"mcpServers":{"a":{},"b":{},"off":{}}}`), 0o644)
	os.WriteFile(filepath.Join(ws, ".claude", "settings.local.json"), []byte(`{"disabledMcpjsonServers":["off"]}`), 0o644)
	os.WriteFile(filepath.Join(worker, ".claude", "settings.local.json"), []byte(`{"permissions":{"allow":["x"]}}`), 0o644)

	inheritProjectMCPApproval(ws, worker)
	inheritProjectMCPApproval(ws, worker) // idempotente

	got := readJSONMap(filepath.Join(worker, ".claude", "settings.local.json"))
	if !reflect.DeepEqual(stringList(got["enabledMcpjsonServers"]), []string{"a", "b"}) {
		t.Fatalf("enabled = %v", got["enabledMcpjsonServers"])
	}
	if got["permissions"] == nil {
		t.Fatal("se perdio la config previa del worker")
	}
}

func TestPrincipalLocalMCP(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"projects":{"/ws":{"mcpServers":{"loc":{"command":"x"}}}}}`), 0o644)
	got := principalLocalMCP("/ws", map[string]string{"CLAUDE_CONFIG_DIR": dir})
	if _, ok := got["loc"]; !ok || len(got) != 1 {
		t.Fatalf("got %v", got)
	}
}
