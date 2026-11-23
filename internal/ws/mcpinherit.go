package ws

// Herencia de MCP: un agente abierto en un worker tiene los mismos MCP que el
// principal, en cualquier proyecto.
//
//   - Los del proyecto (.mcp.json del principal) los encuentra claude solo,
//     subiendo carpetas desde el worker, pero la aprobacion es por carpeta: se
//     copia la del principal (.claude/settings*.json) al
//     .claude/settings.local.json del worker para que no pregunte ni queden
//     fuera.
//   - Los locales (`claude mcp add`, guardados por carpeta en .claude.json de
//     la config de claude) se pasan en el --mcp-config del agente.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
)

func readJSONMap(path string) map[string]any {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func stringList(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, it := range items {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// inheritProjectMCPApproval aprueba en el worker los servidores del .mcp.json
// del principal: todos menos los que el principal tiene deshabilitados.
// Respeta lo demas que haya en el settings.local.json del worker.
func inheritProjectMCPApproval(wsRoot, workerRoot string) {
	project := readJSONMap(filepath.Join(wsRoot, ".mcp.json"))
	servers, _ := project["mcpServers"].(map[string]any)
	if len(servers) == 0 {
		return
	}
	disabled := map[string]bool{}
	for _, name := range []string{"settings.json", "settings.local.json"} {
		for _, s := range stringList(readJSONMap(filepath.Join(wsRoot, ".claude", name))["disabledMcpjsonServers"]) {
			disabled[s] = true
		}
	}
	path := filepath.Join(workerRoot, ".claude", "settings.local.json")
	local := readJSONMap(path)
	if local == nil {
		if _, err := os.Stat(path); err == nil {
			return // existe pero no es JSON valido: no se pisa
		}
		local = map[string]any{}
	}
	enabled := map[string]bool{}
	for _, s := range stringList(local["enabledMcpjsonServers"]) {
		enabled[s] = true
	}
	changed := false
	for name := range servers {
		if !disabled[name] && !enabled[name] {
			enabled[name] = true
			changed = true
		}
	}
	if !changed {
		return
	}
	names := make([]string, 0, len(enabled))
	for name := range enabled {
		names = append(names, name)
	}
	sort.Strings(names)
	local["enabledMcpjsonServers"] = names
	raw, err := json.MarshalIndent(local, "", "  ")
	if err != nil {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0o755) != nil {
		return
	}
	_ = os.WriteFile(path, append(raw, '\n'), 0o644)
}

// claudeStateFile: .claude.json de la config de claude que usa el agente
// (CLAUDE_CONFIG_DIR del perfil o la de siempre).
func claudeStateFile(env map[string]string) string {
	if dir := env["CLAUDE_CONFIG_DIR"]; dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, ".claude.json")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".claude.json")
}

// principalLocalMCP: los MCP locales del principal (alcance local de claude).
func principalLocalMCP(wsRoot string, env map[string]string) map[string]any {
	state := readJSONMap(claudeStateFile(env))
	projects, _ := state["projects"].(map[string]any)
	proj, _ := projects[filepath.Clean(wsRoot)].(map[string]any)
	servers, _ := proj["mcpServers"].(map[string]any)
	if len(servers) == 0 {
		return nil
	}
	return servers
}
