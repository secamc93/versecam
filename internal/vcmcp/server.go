// Package vcmcp: el MCP propio de versecam (`versecam mcp <ws> <worker>
// [raiz]`). Cada agente Claude que lanza versecam lo trae; le da contexto
// del worktree, otras conversaciones, servicios, git y la forma de mostrarle
// cosas al usuario en la app. Las herramientas del navegador vienen de
// chrome-devtools-mcp, corriendo detras de este mismo servidor y apuntado al
// Chromium del worktree (el que se ve en la seccion BR).
//
// Protocolo: JSON-RPC 2.0 por stdio, un mensaje por linea (MCP stdio).
package vcmcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"

	"versecam/internal/android"
	"versecam/internal/config"
	"versecam/internal/uievents"
)

const serverVersion = "1.0.0"

type rpcMsg struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type server struct {
	ws, worker, root string
	self             string // sesion tmux de este agente (para no escribirse a si mismo)

	outMu sync.Mutex
	out   io.Writer

	child *child // chrome-devtools-mcp (puede ser nil si no hay node)

	andMu  sync.Mutex
	andDev *android.Device // emulador del worktree (android.go), perezoso
}

// Run atiende al cliente MCP hasta que cierre stdin.
func Run(wsName, worker, wsRoot string) error {
	initWorkspace(wsName, wsRoot)
	s := &server{ws: config.ActiveWSName, worker: worker, root: wsRoot, out: os.Stdout, self: selfSession()}
	s.child = startChild(s.ws, worker, func(m rpcMsg) { s.write(m) })

	reader := bufio.NewReaderSize(os.Stdin, 1<<20)
	var wg sync.WaitGroup
	for {
		line, err := reader.ReadBytes('\n')
		if len(strings.TrimSpace(string(line))) > 0 {
			var msg rpcMsg
			if json.Unmarshal(line, &msg) == nil {
				wg.Add(1)
				go func() { defer wg.Done(); s.handle(msg) }()
			}
		}
		if err != nil {
			break
		}
	}
	wg.Wait()
	if s.child != nil {
		s.child.close()
	}
	return nil
}

// initWorkspace: el workspace por nombre (config.json) o, si es uno abierto
// a mano que no esta en la config, por su raiz.
func initWorkspace(name, root string) {
	config.LoadState()
	for _, w := range config.Workspaces() {
		if w.Name == name {
			config.InitWorkspace(w)
			return
		}
	}
	if root == "" {
		root, _ = os.Getwd()
	}
	config.InitWorkspace(config.AdHocWorkspace(root))
}

func (s *server) write(m rpcMsg) {
	m.JSONRPC = "2.0"
	raw, err := json.Marshal(m)
	if err != nil {
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	_, _ = s.out.Write(append(raw, '\n'))
}

func (s *server) reply(id json.RawMessage, result any) {
	raw, _ := json.Marshal(result)
	s.write(rpcMsg{ID: id, Result: raw})
}

func (s *server) fail(id json.RawMessage, code int, msg string) {
	s.write(rpcMsg{ID: id, Error: &rpcError{Code: code, Message: msg}})
}

func (s *server) handle(msg rpcMsg) {
	isRequest := len(msg.ID) > 0 && msg.Method != ""
	switch msg.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(msg.Params, &p)
		if p.ProtocolVersion == "" {
			p.ProtocolVersion = "2025-06-18"
		}
		s.reply(msg.ID, map[string]any{
			"protocolVersion": p.ProtocolVersion,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "versecam", "version": serverVersion},
			"instructions":    s.instructions(),
		})
	case "ping":
		s.reply(msg.ID, map[string]any{})
	case "tools/list":
		tools := ownTools()
		if s.child != nil {
			tools = append(tools, s.child.tools()...)
		}
		s.reply(msg.ID, map[string]any{"tools": tools})
	case "tools/call":
		s.callTool(msg)
	default:
		if isRequest {
			s.fail(msg.ID, -32601, "metodo no soportado: "+msg.Method)
		}
	}
}

func (s *server) callTool(msg rpcMsg) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		s.fail(msg.ID, -32602, err.Error())
		return
	}
	if hiddenForRole(p.Name) {
		s.reply(msg.ID, toolResult(p.Name+" no esta disponible con el rol "+config.Role(), true))
		return
	}
	if handler, ok := imageHandlers[p.Name]; ok {
		args := map[string]any{}
		_ = json.Unmarshal(p.Arguments, &args)
		content, err := handler(s, args)
		if err != nil {
			s.reply(msg.ID, toolResult(err.Error(), true))
			return
		}
		s.reply(msg.ID, map[string]any{"content": content, "isError": false})
		return
	}
	if handler, ok := ownHandlers[p.Name]; ok && handler != nil {
		args := map[string]any{}
		_ = json.Unmarshal(p.Arguments, &args)
		text, err := handler(s, args)
		if err != nil {
			s.reply(msg.ID, toolResult(err.Error(), true))
			return
		}
		s.reply(msg.ID, toolResult(text, false))
		return
	}
	if s.child == nil {
		s.reply(msg.ID, toolResult("herramienta desconocida: "+p.Name, true))
		return
	}
	// Modo testing: si la IA navega con el navegador del worktree, la app lo
	// abre (acoplado, con su entorno debajo) para que el usuario la vea probar.
	if p.Name == "navigate_page" || p.Name == "new_page" {
		var a struct {
			URL string `json:"url"`
		}
		_ = json.Unmarshal(p.Arguments, &a)
		_ = uievents.Push(s.ws, uievents.Event{Kind: "browse", Worker: s.worker, URL: a.URL})
	}
	result, rpcErr := s.child.call(p.Name, msg.Params)
	if rpcErr != nil {
		s.write(rpcMsg{ID: msg.ID, Error: rpcErr})
		return
	}
	s.write(rpcMsg{ID: msg.ID, Result: result})
}

func toolResult(text string, isError bool) map[string]any {
	return map[string]any{
		"content": []map[string]any{{"type": "text", "text": text}},
		"isError": isError,
	}
}

func (s *server) instructions() string {
	return fmt.Sprintf(`Estas corriendo dentro de versecam, el IDE local del usuario para orquestar agentes de terminal (claude, codex, kimi) sobre tmux y git worktrees. Workspace %q, worktree %q.

Lo que ve el usuario en versecam: tarjetas de worktrees con sus agentes, la terminal de cada conversacion, servicios, explorador de archivos con cambios de git, un navegador (seccion BR) y un emulador Android (panel Android).

Herramientas de este servidor:
- context / worktrees / conversations: donde estas y que mas esta pasando (otros worktrees y otras conversaciones de IA en paralelo).
- read_conversation / send_to_conversation: leer lo que dijo otra conversacion o mandarle un mensaje (coordinar trabajo entre worktrees: por ejemplo avisar al agente del front que cambio un contrato del back). Escribe mensajes autocontenidos: el otro agente no ve tu contexto.
- services / service_action / service_logs: estado, puertos, start/stop/restart y logs de los servicios del worktree. Revisa los logs antes de suponer por que algo falla.
- git_changes / git_diff: lo que trae la rama del worktree contra su base, por repo.
- show_file / show_url: mostrarle al usuario un archivo (se abre en el explorador de versecam) o una pagina (se abre en el navegador BR). Usalos cuando quieras que el usuario mire algo concreto.
- android_*: el emulador Android de este worktree, el MISMO que el usuario ve en vivo en el panel Android de versecam. android_ui_dump (arbol con textos, ids y centro de cada elemento) y android_screenshot para mirar; android_tap / android_swipe / android_type / android_key para usarlo; android_open_url y android_install_apk. La primera llamada arranca el emulador si estaba apagado (puede tardar un minuto). Desde el emulador, el localhost de la maquina es 10.0.2.2.
- notify: notificacion de escritorio para avisar algo importante (terminaste una tarea larga, necesitas una decision).

Navegador: las herramientas de navegador de este servidor (navigate_page, click, fill, take_snapshot, take_screenshot, evaluate_script, list_console_messages, list_network_requests...) manejan el Chromium de este worktree, el MISMO que el usuario ve en vivo en la seccion BR de versecam. Para abrir, probar, inspeccionar o modificar paginas web (por ejemplo localhost del proyecto) usa SIEMPRE estas herramientas y no otros navegadores ni MCPs de navegador. Si cambias el DOM con evaluate_script el usuario lo ve; recuerda que eso no cambia el codigo fuente.`, s.ws, s.worker)
}
