package vcmcp

// Herramientas propias del MCP de versecam. Cada una recibe los argumentos
// ya decodificados y devuelve texto para el agente.

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"versecam/internal/android"
	"versecam/internal/browser"
	"versecam/internal/config"
	"versecam/internal/tmuxx"
	"versecam/internal/uievents"
	"versecam/internal/ws"
)

type handler func(s *server, args map[string]any) (string, error)

type toolDef struct {
	name, desc string
	props      map[string]any
	required   []string
	fn         handler
}

func str(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func num(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }

var worktreeArg = str("Id del worktree (ver la herramienta worktrees). Por defecto, el tuyo.")

var toolDefs = []toolDef{
	{"context", "Donde estas: workspace, tu worktree, raiz, ramas por repo, servicios corriendo con sus puertos, tu sesion y el estado del navegador del worktree. Llamala al empezar una tarea en versecam.",
		nil, nil, toolContext},
	{"worktrees", "Lista los worktrees del workspace: rama, servicios arriba y las conversaciones de IA de cada uno con su estado y tarea actual.",
		nil, nil, toolWorktrees},
	{"create_worktree", "Crea un worktree (worker) del workspace como lo hace versecam: dentro de su carpeta workers/<name>/<repo>, registrado en el manifiesto y visible en el panel con sus servicios. Usala SIEMPRE en vez de git worktree add a mano.",
		map[string]any{
			"name":   str("Nombre del worker (letras, numeros, . _ -). Es la carpeta workers/<name>."),
			"repos":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Repos del principal que entran al worker, rutas relativas (p.ej. monorepos/komerza-backoffice). Solo en workspaces con manifiesto; vacio = worker sin repos."},
			"branch": str("Rama: si existe se usa, si no se crea desde el HEAD del principal. Por defecto, el nombre del worker."),
		},
		[]string{"name"}, toolCreateWorktree},
	{"start_conversation", "Abre una conversacion de IA NUEVA en otro worktree (o en el tuyo), con el perfil del workspace y el MCP de versecam atado a ese worktree: su navegador, sus servicios y su contexto son los de ese worktree. Usala cuando el usuario pida trabajar o probar algo en otro worktree: no lo hagas desde aqui, que se cruzarian las vistas. El prompt debe ser autocontenido.",
		map[string]any{
			"worktree": str("Id del worktree donde abrirla (ver worktrees)."),
			"prompt":   str("Primer mensaje para la nueva conversacion: tarea completa y autocontenida."),
			"model": map[string]any{"type": "string", "enum": []string{"opus", "sonnet"},
				"description": "Modelo del agente delegado (solo aplica si el perfil del worktree es claude). Decidelo por la complejidad de la tarea: opus (por defecto) para lo que pide criterio, como diseño o arquitectura, bugs dificiles, cambios que cruzan back y front o requisitos ambiguos; sonnet para tareas mecanicas y bien acotadas, como seguir un patron que ya existe, renombrar, escribir tests de algo hecho, ajustar estilos, o probar en el navegador o el emulador y reportar. Ante la duda, opus: corregir a un agente que se equivoco cuesta mas que lo que se ahorra."},
		},
		[]string{"worktree", "prompt"}, toolStartConversation},
	{"conversations", "Lista las conversaciones de IA activas en todo el workspace (sesion, worktree, estado, tarea, % de contexto). La sesion sirve para read_conversation y send_to_conversation.",
		nil, nil, toolConversations},
	{"read_conversation", "Lee las ultimas lineas de la pantalla de otra conversacion (lo que el agente esta mostrando o respondio).",
		map[string]any{"session": str("Sesion (de conversations)."), "lines": num("Lineas a leer, por defecto 120, maximo 600.")},
		[]string{"session"}, toolReadConversation},
	{"send_to_conversation", "Escribe un mensaje en otra conversacion de IA y lo envia (como si el usuario lo tecleara). El mensaje llega con un encabezado que dice quien lo manda. Debe ser autocontenido: el otro agente no ve tu contexto. No lo uses para escribirte a ti mismo.",
		map[string]any{"session": str("Sesion destino (de conversations)."), "message": str("Mensaje a enviar.")},
		[]string{"session", "message"}, toolSendConversation},
	{"services", "Servicios del worktree: estado, puertos, memoria e id (el id es el que va en service_action y service_logs).",
		map[string]any{"worktree": worktreeArg}, nil, toolServices},
	{"service_action", "Arranca, detiene o reinicia un servicio del worktree.",
		map[string]any{"service": str("Id del servicio (de services)."), "action": map[string]any{"type": "string", "enum": []string{"start", "stop", "restart"}}, "worktree": worktreeArg},
		[]string{"service", "action"}, toolServiceAction},
	{"service_logs", "Ultimas lineas de log de un servicio del worktree.",
		map[string]any{"service": str("Id del servicio (de services)."), "lines": num("Lineas, por defecto 200, maximo 1000."), "worktree": worktreeArg},
		[]string{"service"}, toolServiceLogs},
	{"git_changes", "Archivos que trae la rama del worktree contra su base, por repo, con estado (M/A/D/R), rama actual y +/- lineas.",
		map[string]any{"worktree": worktreeArg}, nil, toolGitChanges},
	{"git_diff", "Diff de la rama del worktree contra su base. Sin path: el diff completo de un repo (recortado). Con path: el de ese archivo.",
		map[string]any{"repo": str("Repo (de git_changes); opcional si solo hay uno o si path lo determina."), "path": str("Archivo relativo al repo o a la raiz del worktree; opcional."), "worktree": worktreeArg},
		nil, toolGitDiff},
	{"show_file", "Abre un archivo o carpeta en el explorador de versecam para que el usuario lo vea (se despliega el arbol y se selecciona).",
		map[string]any{"path": str("Ruta absoluta o relativa a la raiz del worktree."), "note": str("Mensaje corto para el usuario, opcional."), "worktree": worktreeArg},
		[]string{"path"}, toolShowFile},
	{"show_url", "Abre una URL en el navegador del worktree y lleva al usuario a la seccion BR de versecam para que la vea. Acepta localhost:3000, una URL o texto a buscar.",
		map[string]any{"url": str("URL a abrir."), "note": str("Mensaje corto para el usuario, opcional.")},
		[]string{"url"}, toolShowURL},
	{"notify", "Notificacion de escritorio para el usuario. Usala con moderacion: tarea larga terminada, bloqueo o decision pendiente.",
		map[string]any{"title": str("Titulo corto."), "message": str("Detalle.")},
		[]string{"title"}, toolNotify},
}

var ownHandlers = map[string]handler{}

func init() {
	for _, t := range toolDefs {
		ownHandlers[t.name] = t.fn
	}
}

func ownTools() []any {
	out := make([]any, 0, len(toolDefs))
	for _, t := range toolDefs {
		if hiddenForRole(t.name) {
			continue
		}
		props := t.props
		if props == nil {
			props = map[string]any{}
		}
		schema := map[string]any{"type": "object", "properties": props}
		if len(t.required) > 0 {
			schema["required"] = t.required
		}
		out = append(out, map[string]any{"name": t.name, "description": t.desc, "inputSchema": schema})
	}
	return out
}

// pmHidden: herramientas que el rol pm no ofrece a su IA (ver
// config/role.go): no levanta entornos locales ni revisa diffs. git_changes
// se queda: dice que trae la rama, que es lo que hay que probar.
var pmHidden = map[string]bool{
	"git_diff": true, "services": true, "service_action": true, "service_logs": true,
}

func hiddenForRole(name string) bool { return config.IsPM() && pmHidden[name] }

// --- helpers ---------------------------------------------------------------

func argStr(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func argInt(args map[string]any, key string, def, max int) int {
	n := def
	if f, ok := args[key].(float64); ok && f > 0 {
		n = int(f)
	}
	if n > max {
		n = max
	}
	return n
}

func (s *server) target(args map[string]any) (string, config.WorktreeEntry, error) {
	id := argStr(args, "worktree")
	if id == "" {
		id = s.worker
	}
	entries, err := ws.AllEntries()
	if err != nil {
		return "", config.WorktreeEntry{}, err
	}
	entry, ok := entries[id]
	if !ok {
		return "", config.WorktreeEntry{}, fmt.Errorf("worktree desconocido: %s", id)
	}
	return id, entry, nil
}

func (s *server) workerSummary(id string) (ws.WorkerSummary, bool) {
	for _, w := range ws.List().Workers {
		if w.ID == id {
			return w, true
		}
	}
	return ws.WorkerSummary{}, false
}

// selfSession: la sesion tmux del agente que lanzo este MCP.
func selfSession() string {
	pane := os.Getenv("TMUX_PANE")
	if pane == "" {
		return ""
	}
	out, err := exec.Command("tmux", "display-message", "-p", "-t", pane, "#S").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// sessionWorker: a que worktree del workspace pertenece una sesion de agente.
func sessionWorker(sess string) (string, bool) {
	entries, _ := ws.AllEntries()
	best, bestLen := "", 0
	for id := range entries {
		base := ws.AgentSession(id)
		if (sess == base || strings.HasPrefix(sess, base+"-")) && len(base) > bestLen {
			best, bestLen = id, len(base)
		}
	}
	return best, best != ""
}

func servicePorts(svc ws.ServiceState) string {
	if len(svc.Ports) == 0 {
		return ""
	}
	parts := make([]string, len(svc.Ports))
	for i, p := range svc.Ports {
		parts[i] = fmt.Sprintf(":%d", p)
	}
	return " " + strings.Join(parts, " ")
}

func serviceID(svc ws.ServiceState) string {
	if svc.ID != "" {
		return svc.ID
	}
	return svc.Name
}

func agentLine(a ws.AgentState) string {
	line := fmt.Sprintf("%s [%s]", a.Session, orDash(a.Status))
	if a.Label != "" {
		line += " " + a.Label
	}
	if a.CtxPct > 0 {
		line += fmt.Sprintf(" ctx %d%%", a.CtxPct)
	}
	if a.Task != "" {
		line += " — " + a.Task
	}
	if a.Activity != "" && a.Activity != a.Task {
		line += " (" + a.Activity + ")"
	}
	return line
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func agentsOf(w ws.WorkerSummary) []ws.AgentState {
	if len(w.Agents) > 0 {
		return w.Agents
	}
	if w.Agent.Running {
		return []ws.AgentState{w.Agent}
	}
	return nil
}

// --- herramientas ----------------------------------------------------------

func toolContext(s *server, _ map[string]any) (string, error) {
	id, entry, err := s.target(nil)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "workspace: %s (%s)\nworktree: %s\nraiz: %s\n", config.ActiveWSName, config.WSRoot, id, entry.Root)
	if s.self != "" {
		fmt.Fprintf(&b, "tu sesion: %s\n", s.self)
	}
	if entry.PortBase > 0 {
		fmt.Fprintf(&b, "puertos del worker: %d-%d (port_base %d; sus servicios corren con VEL_PORT_BASE)\n", entry.PortBase, entry.PortBase+ws.PortStep-1, entry.PortBase)
	} else if id == ws.PrincipalID {
		b.WriteString("puertos: los de siempre del proyecto (el principal no tiene port_base)\n")
	}
	if entry.DBName != "" {
		fmt.Fprintf(&b, "base de datos: %s\n", entry.DBName)
	}
	b.WriteString("repos:\n")
	for _, p := range entry.Projects {
		dir := filepath.Join(entry.Root, p.Name)
		branch, _ := ws.GitOut(dir, "branch", "--show-current")
		fmt.Fprintf(&b, "  %s  rama %s\n", p.Name, orDash(strings.TrimSpace(branch)))
	}
	if len(entry.Projects) == 0 {
		branch, _ := ws.GitOut(entry.Root, "branch", "--show-current")
		fmt.Fprintf(&b, "  .  rama %s\n", orDash(strings.TrimSpace(branch)))
	}
	if w, ok := s.workerSummary(id); ok {
		up := []string{}
		for _, svc := range w.Services {
			if svc.Running {
				up = append(up, serviceID(svc)+servicePorts(svc))
			}
		}
		fmt.Fprintf(&b, "servicios: %d/%d arriba", w.ServicesUp, w.ServicesAll)
		if len(up) > 0 {
			b.WriteString(" — " + strings.Join(up, ", "))
		}
		b.WriteString("\n")
	}
	port := browser.Port(s.ws, id)
	state := "apagado (se abre solo al usar una herramienta de navegador)"
	if browser.Alive(port) {
		state = "abierto"
	}
	fmt.Fprintf(&b, "navegador del worktree: %s, el usuario lo ve en la seccion BR\n", state)
	if phone, ok := android.AttachedPhone(s.ws, id); ok {
		fmt.Fprintf(&b, "Android del worktree: telefono fisico %s (%s), el usuario lo ve en el panel Android (android_disconnect para volver al emulador)\n", phone.Phone, phone.AVD)
	} else if inst, ok := android.Load(s.ws, id); ok {
		fmt.Fprintf(&b, "emulador Android del worktree: encendido (%s, %s), el usuario lo ve en el panel Android\n", inst.AVD, inst.Serial())
	} else {
		b.WriteString("emulador Android del worktree: apagado (se enciende solo al usar una herramienta android_*)\n")
	}
	return b.String(), nil
}

func toolWorktrees(s *server, _ map[string]any) (string, error) {
	view := ws.List()
	var b strings.Builder
	for _, w := range view.Workers {
		mark := ""
		if w.ID == s.worker {
			mark = "  <- tu worktree"
		}
		name := w.Ticket
		if name == "" {
			name = w.ID
		}
		fmt.Fprintf(&b, "%s (id %s)%s\n  raiz %s  rama %s  servicios %d/%d\n", name, w.ID, mark, w.Root, orDash(w.Branch), w.ServicesUp, w.ServicesAll)
		if w.Description != "" {
			fmt.Fprintf(&b, "  %s\n", w.Description)
		}
		for _, a := range agentsOf(w) {
			fmt.Fprintf(&b, "  IA %s\n", agentLine(a))
		}
	}
	if b.Len() == 0 {
		return "no hay worktrees en este workspace", nil
	}
	return b.String(), nil
}

func toolCreateWorktree(s *server, args map[string]any) (string, error) {
	name := argStr(args, "name")
	if name == "" {
		return "", errors.New("falta name")
	}
	var repos []string
	if raw, ok := args["repos"].([]any); ok {
		for _, r := range raw {
			if v, ok := r.(string); ok && strings.TrimSpace(v) != "" {
				repos = append(repos, strings.TrimSpace(v))
			}
		}
	}
	if len(repos) > 0 && config.ManifestPath == "" {
		return "", errors.New("este workspace no usa manifiesto: el worker es un worktree del repo principal, sin repos")
	}
	if err := ws.CreateWorktreeOnBranch(name, repos, argStr(args, "branch")); err != nil {
		return "", err
	}
	entries, err := ws.AllEntries()
	if err != nil {
		return "worker " + name + " creado", nil
	}
	entry := entries[name]
	var b strings.Builder
	fmt.Fprintf(&b, "worker %s creado en %s\n", name, entry.Root)
	if entry.PortBase > 0 {
		fmt.Fprintf(&b, "puertos: %d-%d (port_base %d)\n", entry.PortBase, entry.PortBase+ws.PortStep-1, entry.PortBase)
	}
	for _, p := range entry.Projects {
		fmt.Fprintf(&b, "  %s  rama %s\n", p.Name, orDash(p.Branch))
	}
	return b.String(), nil
}

func toolStartConversation(s *server, args map[string]any) (string, error) {
	id, entry, err := s.target(args)
	if err != nil {
		return "", err
	}
	prompt := argStr(args, "prompt")
	if prompt == "" {
		return "", errors.New("falta prompt")
	}
	// Igual que el boton del panel: si ya hay un agente, otra pestaña (-2, -3...).
	base := ws.AgentSession(id)
	sess := base
	for i := 2; tmuxx.HasSession(sess); i++ {
		sess = fmt.Sprintf("%s-%d", base, i)
	}
	model := argStr(args, "model")
	if model == "" {
		model = "opus"
	}
	if model != "opus" && model != "sonnet" {
		return "", fmt.Errorf("model debe ser opus o sonnet, no %q", model)
	}
	// --model solo lo entiende claude; kimi/codex arrancan con el suyo.
	flags := ""
	if cmd, _ := config.ResolveProfile(id); isClaudeCmd(cmd) {
		flags = "--model " + model
	} else {
		model = ""
	}
	header := fmt.Sprintf("[abierta por %s desde el worktree %s] ", orDash(s.self), s.worker)
	if err := ws.AgentStart(sess, entry.Root, header+prompt, flags, id); err != nil {
		return "", err
	}
	ws.MarkDelegated(sess, s.self, model)
	_ = uievents.Push(s.ws, uievents.Event{Kind: "agent", Worker: id, Note: "nueva conversacion de IA: " + sess})
	with := ""
	if model != "" {
		with = " con " + model
	}
	return fmt.Sprintf("conversacion %s abierta%s en el worktree %s (%s). Seguila con read_conversation / send_to_conversation.", sess, with, id, entry.Root), nil
}

func toolConversations(s *server, _ map[string]any) (string, error) {
	var b strings.Builder
	for _, w := range ws.List().Workers {
		for _, a := range agentsOf(w) {
			if !a.Running || a.Session == "" {
				continue
			}
			mark := ""
			if a.Session == s.self {
				mark = "  <- esta conversacion (tu)"
			}
			fmt.Fprintf(&b, "%s  worktree %s%s\n", agentLine(a), w.ID, mark)
		}
	}
	if b.Len() == 0 {
		return "no hay otras conversaciones activas", nil
	}
	return b.String(), nil
}

func checkSession(s *server, sess string) (string, error) {
	if sess == "" {
		return "", errors.New("falta session")
	}
	worker, ok := sessionWorker(sess)
	if !ok || !tmuxx.Exists(sess) {
		return "", fmt.Errorf("no hay una conversacion %q en este workspace (ver conversations)", sess)
	}
	return worker, nil
}

func toolReadConversation(s *server, args map[string]any) (string, error) {
	sess := argStr(args, "session")
	if _, err := checkSession(s, sess); err != nil {
		return "", err
	}
	out := strings.TrimRight(tmuxx.Capture(sess, argInt(args, "lines", 120, 600)), "\n ")
	if out == "" {
		return "(pantalla vacia)", nil
	}
	return out, nil
}

func toolSendConversation(s *server, args map[string]any) (string, error) {
	sess, message := argStr(args, "session"), argStr(args, "message")
	worker, err := checkSession(s, sess)
	if err != nil {
		return "", err
	}
	if sess == s.self {
		return "", errors.New("esa es tu propia conversacion")
	}
	if message == "" {
		return "", errors.New("falta message")
	}
	from := s.worker
	if s.self != "" {
		from += ", sesion " + s.self
	}
	text := fmt.Sprintf("[mensaje de otra IA via versecam (worktree %s)]\n%s", from, message)
	if err := ws.SessionSend(sess, text); err != nil {
		return "", err
	}
	return fmt.Sprintf("enviado a %s (worktree %s). Puedes leer su respuesta con read_conversation.", sess, worker), nil
}

func toolServices(s *server, args map[string]any) (string, error) {
	id, _, err := s.target(args)
	if err != nil {
		return "", err
	}
	w, ok := s.workerSummary(id)
	if !ok || len(w.Services) == 0 {
		return "este worktree no tiene servicios configurados ni detectados", nil
	}
	var b strings.Builder
	for _, svc := range w.Services {
		state := "detenido"
		if svc.Running {
			state = "corriendo"
		}
		line := fmt.Sprintf("%s  %s%s", serviceID(svc), state, servicePorts(svc))
		if svc.Kind != "" {
			line += "  (" + svc.Kind + ")"
		}
		if svc.MemKB > 0 {
			line += fmt.Sprintf("  %d MB", svc.MemKB/1024)
		}
		if svc.Desc != "" {
			line += "  — " + svc.Desc
		}
		b.WriteString(line + "\n")
	}
	return b.String(), nil
}

func toolServiceAction(s *server, args map[string]any) (string, error) {
	_, entry, err := s.target(args)
	if err != nil {
		return "", err
	}
	out, err := ws.ServiceDo(entry.Root, argStr(args, "service"), argStr(args, "action"))
	if err != nil {
		if out != "" {
			return "", fmt.Errorf("%v\n%s", err, out)
		}
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		out = "ok"
	}
	return out, nil
}

func toolServiceLogs(s *server, args map[string]any) (string, error) {
	id, entry, err := s.target(args)
	if err != nil {
		return "", err
	}
	out, err := ws.ServiceLogsAny(id, entry.Root, argStr(args, "service"), argInt(args, "lines", 200, 1000))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		return "(sin logs)", nil
	}
	return out, nil
}

func toolGitChanges(s *server, args map[string]any) (string, error) {
	id, _, err := s.target(args)
	if err != nil {
		return "", err
	}
	changes := ws.BranchChanges(id)
	if len(changes) == 0 {
		return "la rama no trae cambios contra su base", nil
	}
	byRepo := map[string][]ws.DiffEntry{}
	for _, c := range changes {
		byRepo[c.Repo] = append(byRepo[c.Repo], c)
	}
	repos := make([]string, 0, len(byRepo))
	for r := range byRepo {
		repos = append(repos, r)
	}
	sort.Strings(repos)
	var b strings.Builder
	for _, repo := range repos {
		list := byRepo[repo]
		dir := list[0].Dir
		branch, _ := ws.GitOut(dir, "branch", "--show-current")
		stat := ""
		if list[0].Base != "" {
			stat, _ = ws.GitOut(dir, "diff", "--shortstat", list[0].Base)
		}
		fmt.Fprintf(&b, "%s  rama %s  %d archivos  %s\n", orDash(repo), orDash(strings.TrimSpace(branch)), len(list), strings.TrimSpace(stat))
		for i, c := range list {
			if i == 200 {
				fmt.Fprintf(&b, "  ... y %d mas\n", len(list)-200)
				break
			}
			fmt.Fprintf(&b, "  %s %s\n", c.Status, c.Path)
		}
	}
	return b.String(), nil
}

const maxDiff = 60000

func toolGitDiff(s *server, args map[string]any) (string, error) {
	id, entry, err := s.target(args)
	if err != nil {
		return "", err
	}
	repo, path := argStr(args, "repo"), argStr(args, "path")
	changes := ws.BranchChanges(id)
	var pick *ws.DiffEntry
	for i := range changes {
		c := &changes[i]
		if repo != "" && c.Repo != repo {
			continue
		}
		if path != "" {
			full := filepath.Join(c.Dir, c.Path)
			if path != c.Path && filepath.Join(entry.Root, path) != full && path != full {
				continue
			}
		}
		if pick == nil {
			pick = c
		}
		if repo == "" && path == "" && c.Repo != pick.Repo {
			return "", errors.New("hay varios repos con cambios: indica repo (ver git_changes)")
		}
	}
	if pick == nil {
		return "", errors.New("no hay cambios para ese repo/archivo (ver git_changes)")
	}
	gitArgs := []string{"diff", "--no-color"}
	if pick.Base != "" {
		gitArgs = append(gitArgs, pick.Base)
	}
	if path != "" {
		gitArgs = append(gitArgs, "--", pick.Path)
	}
	out, err := ws.GitOut(pick.Dir, gitArgs...)
	if err != nil {
		return "", err
	}
	if path != "" && strings.TrimSpace(out) == "" && pick.Status == "A" {
		raw, _ := os.ReadFile(filepath.Join(pick.Dir, pick.Path))
		out = "(archivo nuevo sin seguimiento)\n" + string(raw)
	}
	if len(out) > maxDiff {
		out = out[:maxDiff] + fmt.Sprintf("\n... recortado (%d bytes en total); pide un archivo con path", len(out))
	}
	return out, nil
}

func toolShowFile(s *server, args map[string]any) (string, error) {
	id, _, err := s.target(args)
	if err != nil {
		return "", err
	}
	root, err := ws.RepoRootFor(id)
	if err != nil {
		return "", err
	}
	path := argStr(args, "path")
	if path == "" {
		return "", errors.New("falta path")
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, path)
	}
	abs = filepath.Clean(abs)
	if _, err := os.Stat(abs); err != nil {
		return "", fmt.Errorf("no existe: %s", abs)
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", fmt.Errorf("%s esta fuera del worktree %s", abs, id)
	}
	if err := uievents.Push(s.ws, uievents.Event{Kind: "file", Worker: id, Path: filepath.ToSlash(rel), Note: argStr(args, "note")}); err != nil {
		return "", err
	}
	return fmt.Sprintf("abierto en el explorador de versecam: %s (si la app esta abierta)", rel), nil
}

func toolShowURL(s *server, args map[string]any) (string, error) {
	u, err := browser.Navigate(s.ws, s.worker, argStr(args, "url"))
	if err != nil {
		return "", err
	}
	_ = uievents.Push(s.ws, uievents.Event{Kind: "url", Worker: s.worker, URL: u, Note: argStr(args, "note")})
	return "abierto en el navegador del worktree (seccion BR): " + u, nil
}

func toolNotify(s *server, args map[string]any) (string, error) {
	title := argStr(args, "title")
	if title == "" {
		return "", errors.New("falta title")
	}
	ws.Notify(title, argStr(args, "message"))
	return "notificacion enviada", nil
}

// isClaudeCmd: el comando del perfil lanza claude (y no kimi/codex).
func isClaudeCmd(cmd string) bool {
	fields := strings.Fields(cmd)
	return len(fields) == 0 || filepath.Base(fields[0]) == "claude"
}
