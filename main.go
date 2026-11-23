// versecam: panel de agentes Claude sobre tmux. Una TUI (default) y un panel
// web (-web) sobre el mismo backend: workers (git worktrees), agentes,
// servicios y voz local.
package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"versecam/internal/config"
	"versecam/internal/tmuxx"
	"versecam/internal/tui"
	"versecam/internal/vcmcp"
	"versecam/internal/webui"
	"versecam/internal/ws"
	webassets "versecam/web"
)

func main() {
	// Subcomando para el agente: el MCP de versecam (internal/vcmcp). Va
	// antes de flags y de abrir el proyecto: su stdout es el canal MCP y no
	// debe escribir nada mas.
	// mcp-browser: nombre viejo (configs escritos por versiones anteriores).
	if len(os.Args) >= 4 && (os.Args[1] == "mcp" || os.Args[1] == "mcp-browser") {
		root := ""
		if len(os.Args) >= 5 {
			root = os.Args[4]
		}
		if err := vcmcp.Run(os.Args[2], os.Args[3], root); err != nil {
			fmt.Fprintln(os.Stderr, "versecam mcp:", err)
			os.Exit(1)
		}
		return
	}
	addr := flag.String("addr", "127.0.0.1:9100", "direccion de escucha del modo web")
	webMode := flag.Bool("web", false, "levantar el servidor web en vez de la TUI")
	wsName := flag.String("ws", "", "workspace de ~/.config/versecam/config.json (default: por cwd)")
	notify := flag.Bool("notify", true, "notificaciones de escritorio cuando un agente queda en espera")
	flag.Parse()
	ws.NotificationsEnabled = *notify

	config.LoadState()
	// OpenProject y no InitWorkspace: el proyecto queda en los recientes, que
	// es lo que ofrece el selector de la app de escritorio.
	config.OpenProject(config.ResolveWorkspace(*wsName))
	// Antes de lanzar nada: un proxy muerto heredado por el servidor tmux deja
	// sin red a todos los agentes y servicios que abra el panel.
	deadProxies := tmuxx.SanitizeEnv()

	if !*webMode {
		tui.Run(deadProxies)
		return
	}
	log.Fatal(webui.Serve(*addr, webassets.FS))
}
