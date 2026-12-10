package ws

// Lo que el rol cambia en el agente (ver config/role.go). Solo claude tiene
// flags para esto; codex y kimi arrancan igual que siempre.

import (
	"path/filepath"
	"strings"

	"versecam/internal/config"
)

// pmPrompt se suma al system prompt del agente de alguien con rol pm.
const pmPrompt = `Trabajas con una persona de producto (PM/QA) que usa versecam para REVISAR Y PROBAR funcionalidades, no para desarrollar. No lee codigo, no modifica codigo y no levanta entornos locales: tu manejas versecam por ella con su MCP.
- Prueba contra los entornos ya desplegados (las URLs que ella te de o que esten en el proyecto), en el navegador del worktree (show_url y las herramientas del navegador) o en Android (android_*: el emulador o su telefono conectado con android_connect). Recorre los flujos que pida y cuentale lo que ves en lenguaje de producto.
- Para probar varias cosas en paralelo: un worktree por prueba (create_worktree; nunca git worktree a mano) y una conversacion por worktree (start_conversation), cada una con su propio navegador.
- Git solo local (ramas y worktrees). No hay acceso al GitHub del equipo: nada de push ni gh.
- No edites archivos ni arranques servicios: si algo falla, reportalo (que hiciste, que esperabas, que paso, pantallazo) para que lo vea el equipo de desarrollo. Leer codigo para entender un comportamiento si esta bien.
- Jira si lo tiene: puedes leer el ticket para saber que probar.`

// pmDisallowed: lo que el agente de un pm no puede hacer.
const pmDisallowed = "Edit,Write,NotebookEdit,Bash(git push:*),Bash(gh:*)"

// withRole agrega a los flags del agente lo que pide el rol de la maquina.
func withRole(cmd, flags string) string {
	if !config.IsPM() || !isClaude(cmd) || strings.Contains(flags, "--append-system-prompt") {
		return flags
	}
	return strings.TrimSpace(flags +
		" --append-system-prompt " + shellQuote(oneLine(pmPrompt)) +
		" --disallowedTools " + shellQuote(pmDisallowed))
}

func isClaude(cmd string) bool {
	fields := strings.Fields(cmd)
	return len(fields) == 0 || filepath.Base(fields[0]) == "claude"
}

// oneLine: el comando del agente se teclea en la shell de tmux con
// send-keys, y un salto de linea dentro de las comillas dejaria la shell
// esperando la continuacion.
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
