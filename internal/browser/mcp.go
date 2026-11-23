package browser

// Piezas para el MCP de versecam (internal/vcmcp): donde esta npx, que
// version de chrome-devtools-mcp corre detras y el --mcp-config del agente.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
)

// MCPPackage: version probada de chrome-devtools-mcp (fija: @latest haria
// una consulta a npm en cada arranque del agente).
const MCPPackage = "chrome-devtools-mcp@1.13.0"

// FindNpx: el del PATH o, si el proceso no tiene nvm cargado (app lanzada
// desde el escritorio), la version de node mas nueva de ~/.nvm.
func FindNpx() (string, error) {
	if p, err := exec.LookPath("npx"); err == nil {
		return p, nil
	}
	home, _ := os.UserHomeDir()
	matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "npx"))
	if len(matches) == 0 {
		return "", fmt.Errorf("no se encontro npx (node) para chrome-devtools-mcp")
	}
	sort.Strings(matches)
	return matches[len(matches)-1], nil
}

// MCPConfigFile escribe el --mcp-config del agente del worker y devuelve su
// ruta: el servidor "versecam" (`versecam mcp <ws> <worker> <raiz>`) mas los
// servidores extra que hereda del principal (los locales de claude).
func MCPConfigFile(ws, worker, wsRoot, versecamBin string, extra map[string]any) (string, error) {
	dir := Dir(ws, worker)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	servers := map[string]any{}
	for name, def := range extra {
		servers[name] = def
	}
	servers["versecam"] = map[string]any{
		"command": versecamBin,
		"args":    []string{"mcp", ws, worker, wsRoot},
	}
	cfg := map[string]any{"mcpServers": servers}
	raw, _ := json.MarshalIndent(cfg, "", "  ")
	path := filepath.Join(dir, "mcp.json")
	return path, os.WriteFile(path, raw, 0o600)
}

// CLIPath: el binario versecam (CLI). Desde la app de escritorio el
// ejecutable actual es versecam-desktop, que no tiene el subcomando mcp.
func CLIPath() string {
	if exe, err := os.Executable(); err == nil && filepath.Base(exe) == "versecam" {
		return exe
	}
	if p, err := exec.LookPath("versecam"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "bin", "versecam")
}
