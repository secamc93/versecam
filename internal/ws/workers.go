package ws

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"versecam/internal/config"
	"versecam/internal/execx"
	"versecam/internal/tmuxx"
)

type WorkerSummary struct {
	ID          string         `json:"id"`
	Ticket      string         `json:"ticket"`
	Description string         `json:"description"`
	Root        string         `json:"root"`
	IsPrincipal bool           `json:"is_principal"`
	PortBase    int            `json:"port_base"`
	PHPPort     int            `json:"php_port"`
	DBName      string         `json:"db_name"`
	DBReady     bool           `json:"db_ready"`
	RepoCount   int            `json:"repo_count"`
	Branch      string         `json:"branch,omitempty"`
	ServicesUp  int            `json:"services_up"`
	ServicesAll int            `json:"services_all"`
	MemKB       int64          `json:"mem_kb"`
	Agents      []AgentState   `json:"agents,omitempty"`
	LastAct     int64          `json:"last_activity"`
	Services    []ServiceState `json:"services,omitempty"`
	Agent       AgentState     `json:"agent"`
	Externals   []ClaudeProc   `json:"externals"`
}

// workerMemKB suma el RSS de todo lo que el worker tiene vivo: el agente, los
// servicios vel y los claudes sueltos abiertos en su raiz.
func workerMemKB(snap *procSnapshot, agent AgentState, services []ServiceState, externals []ClaudeProc) int64 {
	var total int64
	if agent.PID != "" {
		total += snap.treeRSSKB(agent.PID)
	}
	for _, service := range services {
		if service.Running && service.PID != "" {
			total += snap.treeRSSKB(service.PID)
		}
	}
	for _, proc := range externals {
		total += snap.treeRSSKB(strconv.Itoa(proc.PID))
	}
	return total
}

type WorkerDetail struct {
	WorkerSummary
	Repos    []RepoState    `json:"repos"`
	Services []ServiceState `json:"services"`
	PRs      []PullRequest  `json:"prs"`
}

// PrincipalID identifica el workspace principal, que no esta en el manifiesto
// pero tambien se mueve: ahi se corren agentes sin ticket asignado.
const PrincipalID = "principal"

// ErrNotFound: el id de worker no existe en el manifiesto.
var ErrNotFound = errors.New("worker no encontrado")

var workerNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// CreateTicketWorktree crea el universo de un ticket. Con manifiesto vel se
// agrega la entrada con la raiz creada y SIN proyectos: el worktree nace
// vacio y los repos se agregan cuando el analisis aclare cuales toca. Sin
// manifiesto, git worktree con rama nueva (el repo es el proyecto).
func CreateTicketWorktree(name string) error {
	return CreateWorktree(name, nil)
}

// CreateWorktree crea un worker. Con manifiesto, repos (rutas relativas al
// principal, p.ej. "back/komerza-api") son los repos que nacen como git
// worktree dentro de workers/<name>/<repo>, todos en la rama <name>. Sin repos
// el worker nace vacio (flujo de ticket: se llenan despues).
func CreateWorktree(name string, repos []string) error {
	return CreateWorktreeOnBranch(name, repos, "")
}

// CreateWorktreeOnBranch es CreateWorktree con rama explicita (p.ej.
// "fase-5/siigo-conexion"): se usa la existente o se crea desde el HEAD del
// principal. Vacia = la rama se llama como el worker. Todo worker nace dentro
// del workspace (WorkersDir), nunca en una carpeta hermana ni fuera del proyecto.
func CreateWorktreeOnBranch(name string, repos []string, branch string) error {
	if branch == "" {
		branch = name
	}
	if !workerNameRe.MatchString(name) {
		return errors.New("nombre de worker invalido: " + name)
	}
	entries, err := AllEntries()
	if err == nil {
		if _, exists := entries[name]; exists {
			return errors.New("el worker " + name + " ya existe")
		}
	}
	if config.ManifestPath != "" {
		if err := createManifestWorktree(name, repos, branch); err != nil {
			return err
		}
		return runWorkerInit(name)
	}
	// Sin manifiesto el principal es el repo: el worker va en su workers/ y esa
	// carpeta se excluye del git del principal para que no salga como cambio.
	if err := excludeWorkersDir(config.PrincipalDir); err != nil {
		return err
	}
	if _, err = addWorktree(config.PrincipalDir, filepath.Join(config.WorkersDir, name), branch); err != nil {
		return err
	}
	return runWorkerInit(name)
}

// Puertos por worker: cada uno recibe un bloque propio [port_base,
// port_base+PortStep) para correr su copia completa de la app en paralelo.
// El principal no tiene bloque: usa los puertos de siempre.
const (
	PortBaseStart = 20000
	PortStep      = 100
)

// nextPortBase: el primer bloque libre segun el manifiesto.
func nextPortBase(entries map[string]json.RawMessage) int {
	used := map[int]bool{}
	for _, raw := range entries {
		var e struct {
			PortBase int `json:"port_base"`
		}
		if json.Unmarshal(raw, &e) == nil && e.PortBase > 0 {
			used[e.PortBase] = true
		}
	}
	base := PortBaseStart
	for used[base] {
		base += PortStep
	}
	return base
}

// WorkerEnv: el contexto que reciben los servicios y el init de un worker
// (vacio en el principal, salvo la raiz del workspace). Lo usan los scripts
// del proyecto para calcular puertos, base de datos, etc.
func WorkerEnv(id string) []string {
	env := []string{"VEL_WS_ROOT=" + config.WSRoot}
	if id == "" || id == PrincipalID {
		return append(env, "VEL_WORKER=", "VEL_PORT_BASE=", "VEL_WORKER_ROOT="+config.WSRoot)
	}
	entries, err := AllEntries()
	if err != nil {
		return env
	}
	entry, ok := entries[id]
	if !ok {
		return env
	}
	base := ""
	if entry.PortBase > 0 {
		base = strconv.Itoa(entry.PortBase)
	}
	return append(env, "VEL_WORKER="+id, "VEL_PORT_BASE="+base, "VEL_DB_NAME="+entry.DBName, "VEL_WORKER_ROOT="+entry.Root)
}

// runWorkerInit corre <raiz>/.vel-worker-init si el proyecto lo tiene (p.ej.
// crear la base de datos del worker). Si falla, el worker queda creado y el
// error se informa: se puede reintentar a mano.
func runWorkerInit(name string) error {
	script := filepath.Join(config.WSRoot, ".vel-worker-init")
	fi, err := os.Stat(script)
	if err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
		return nil
	}
	entries, err := AllEntries()
	if err != nil {
		return err
	}
	root := entries[name].Root
	out, err := execx.RunTimeoutEnv(10*time.Minute, root, WorkerEnv(name), script, name)
	if err != nil {
		return fmt.Errorf("worker %s creado, pero .vel-worker-init fallo: %s", name, strings.TrimSpace(out))
	}
	return nil
}

// excludeWorkersDir agrega WorkersDir al .git/info/exclude del repo si cae
// dentro de el (idempotente). Sin esto los worktrees aparecen como archivos
// sin seguimiento del principal.
func excludeWorkersDir(repo string) error {
	rel, err := filepath.Rel(repo, config.WorkersDir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return nil
	}
	gitDir := filepath.Join(repo, ".git")
	if fi, err := os.Stat(gitDir); err != nil || !fi.IsDir() {
		return nil
	}
	path := filepath.Join(gitDir, "info", "exclude")
	line := "/" + filepath.ToSlash(rel) + "/"
	raw, _ := os.ReadFile(path)
	for _, l := range strings.Split(string(raw), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	prefix := ""
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		prefix = "\n"
	}
	_, err = f.WriteString(prefix + line + "\n")
	return err
}

// createManifestWorktree agrega la entrada al manifiesto vel preservando
// intactas las demas (se parsea como RawMessage: solo se toca la nueva).
func createManifestWorktree(name string, repos []string, branch string) error {
	known := map[string]bool{}
	for _, repo := range PrincipalRepos() {
		known[repo] = true
	}
	for _, repo := range repos {
		if !known[repo] {
			return errors.New("repo desconocido en el principal: " + repo)
		}
	}
	entries := map[string]json.RawMessage{}
	raw, err := os.ReadFile(config.ManifestPath)
	if err == nil {
		if err := json.Unmarshal(raw, &entries); err != nil {
			return errors.New("manifiesto ilegible: " + err.Error())
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	root := filepath.Join(config.WorkersDir, name)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	projects := []config.WorktreeProject{}
	for _, repo := range repos {
		got, err := addWorktree(filepath.Join(config.PrincipalDir, repo), filepath.Join(root, repo), branch)
		if err != nil {
			return errors.New(repo + ": " + err.Error())
		}
		projects = append(projects, config.WorktreeProject{Name: repo, Mode: "rw", Branch: got})
	}
	entry, err := json.Marshal(map[string]any{
		"root": root, "projects": projects,
		"port_base":  nextPortBase(entries),
		"created_at": time.Now().Format(time.RFC3339),
	})
	if err != nil {
		return err
	}
	entries[name] = entry
	out, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(config.ManifestPath, out, 0o644)
}

// addWorktree crea dst como git worktree de src en la rama branch (nueva
// desde el HEAD del principal, o la existente si ya estaba creada).
func addWorktree(src, dst, branch string) (string, error) {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	out, err := execx.RunTimeout(60*time.Second, src, "git", "worktree", "add", "-b", branch, dst)
	if err != nil && strings.Contains(out, "already exists") {
		out, err = execx.RunTimeout(60*time.Second, src, "git", "worktree", "add", dst, branch)
	}
	if err != nil {
		return "", errors.New(strings.TrimSpace(out))
	}
	return branch, nil
}

// PrincipalRepos: los repos git del principal como rutas relativas
// ("." si el principal mismo es el repo).
func PrincipalRepos() []string {
	var out []string
	for _, repo := range workspaceRepos(config.PrincipalDir) {
		rel, err := filepath.Rel(config.PrincipalDir, repo)
		if err == nil {
			out = append(out, rel)
		}
	}
	return out
}

func splitWorkerID(id string) (ticket, description string) {
	if id == PrincipalID {
		return "PRINCIPAL", "workspace sin ticket"
	}
	if config.ManifestPath == "" {
		return id, ""
	}
	parts := strings.SplitN(id, "-", 3)
	if len(parts) >= 3 {
		return parts[0] + "-" + parts[1], strings.ReplaceAll(parts[2], "-", " ")
	}
	return id, ""
}

// principalEntry deja al workspace principal con la misma forma que un worker
// para que el resto del panel no tenga que tratarlo como caso especial.
func principalEntry() config.WorktreeEntry {
	entry := config.WorktreeEntry{Root: config.WSRoot}
	// Repos directos (principal/api) o anidados (back/komerza-api); si el
	// root mismo es el repo, queda como proyecto "." para ver rama y estado.
	for _, repo := range PrincipalRepos() {
		entry.Projects = append(entry.Projects, config.WorktreeProject{Name: repo, Mode: "rw"})
	}
	return entry
}

// repoRoot es donde viven los repos del contexto: en principal cuelgan de
// principal/, en un worker cuelgan de la raiz del worker.
func repoRoot(id string, entry config.WorktreeEntry) string {
	if id == PrincipalID {
		return config.PrincipalDir
	}
	return entry.Root
}

func AllEntries() (map[string]config.WorktreeEntry, error) {
	manifest, err := config.LoadManifest()
	if err != nil {
		return nil, err
	}
	manifest[PrincipalID] = principalEntry()
	// Sin manifiesto vel, los universos paralelos son los git worktrees del
	// repo: cada uno es una copia completa del proyecto con su propia rama.
	if config.ManifestPath == "" {
		for id, entry := range gitWorktreeEntries() {
			manifest[id] = entry
		}
	}
	return manifest, nil
}

func gitWorktreeEntries() map[string]config.WorktreeEntry {
	out := map[string]config.WorktreeEntry{}
	for _, repo := range workspaceRepos(config.PrincipalDir) {
		addRepoWorktrees(out, repo)
	}
	return out
}

// workspaceRepos: si la raiz es un repo git, solo ella. Si no (workspace con
// varios repos, p.ej. back/x, front/y, monorepos/z), los repos de adentro
// hasta 2 niveles de profundidad. Solo cuenta .git como directorio: un .git
// archivo es un worktree, no un repo principal.
func workspaceRepos(root string) []string {
	if _, err := os.Stat(filepath.Join(root, ".git")); err == nil {
		return []string{root}
	}
	var repos []string
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if depth > 2 {
			return
		}
		items, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, it := range items {
			name := it.Name()
			if !it.IsDir() || strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" {
				continue
			}
			sub := filepath.Join(dir, name)
			if sub == config.WorkersDir {
				continue
			}
			if fi, err := os.Stat(filepath.Join(sub, ".git")); err == nil && fi.IsDir() {
				repos = append(repos, sub)
				continue
			}
			walk(sub, depth+1)
		}
	}
	walk(root, 1)
	return repos
}

// addRepoWorktrees agrega los worktrees secundarios de un repo (no el
// checkout principal ni los que ya no existen en disco).
func addRepoWorktrees(out map[string]config.WorktreeEntry, repo string) {
	raw, err := execx.RunTimeout(10*time.Second, repo, "git", "worktree", "list", "--porcelain")
	if err != nil {
		return
	}
	var path, branch string
	flush := func() {
		_, statErr := os.Stat(path)
		if path != "" && path != config.PrincipalDir && path != repo && statErr == nil {
			out[filepath.Base(path)] = config.WorktreeEntry{
				Root:     path,
				Projects: []config.WorktreeProject{{Name: ".", Mode: "rw", Branch: branch}},
			}
		}
		path, branch = "", ""
	}
	for _, line := range strings.Split(raw, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			path = strings.TrimSpace(strings.TrimPrefix(line, "worktree "))
		case strings.HasPrefix(line, "branch refs/heads/"):
			branch = strings.TrimPrefix(strings.TrimSpace(line), "branch refs/heads/")
		}
	}
	flush()
}

// localDatabases lista las databases del contenedor local de una sola vez.
// Consultar una por worker seria un docker exec por fila.
func localDatabases() map[string]bool {
	out := map[string]bool{}
	if config.DBContainer == "" {
		return out
	}
	raw, err := execx.RunTimeout(15*time.Second, "", "docker", "exec", config.DBContainer,
		"mysql", "-u", config.DBUser, "-p"+config.DBPass, "-N", "-B", "-e", "SHOW DATABASES")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(raw, "\n") {
		name := strings.TrimSpace(line)
		if name != "" {
			out[name] = true
		}
	}
	return out
}

type WorkspaceView struct {
	Workers   []WorkerSummary `json:"workers"`
	Externals []ClaudeProc    `json:"externals"`
}

func List() WorkspaceView {
	// Sin proyecto abierto (el panel esta en el selector) no hay nada que
	// listar: mirar el manifiesto con el contexto vacio inventaria un worker
	// "principal" apuntando a la nada.
	if !config.Ready() {
		return WorkspaceView{}
	}
	entries, err := AllEntries()
	if err != nil {
		return WorkspaceView{}
	}
	reassignMigratedSessions(entries)
	defs := LoadServiceDefs()
	live := LiveSessions()
	databases := localDatabases()
	snap := snapshotProcs()

	roots := map[string]string{}
	for id, entry := range entries {
		roots[id] = entry.Root
	}
	byWorker, loose := classifyProcs(scanClaudeProcs(), roots)

	out := make([]WorkerSummary, 0, len(entries))
	for id, entry := range entries {
		ticket, description := splitWorkerID(id)

		// En principal las sesiones de vel no llevan sufijo de ticket.
		sessionKey := id
		if id == PrincipalID {
			sessionKey = ""
		}
		services := ServicesForWorker(repoRoot(id, entry), sessionKey, defs, live)
		// Memoria por servicio: la usa el panel derecho de servicios del TUI.
		for i := range services {
			if services[i].Running && services[i].PID != "" {
				services[i].MemKB = snap.treeRSSKB(services[i].PID)
			}
		}

		up := 0
		for _, svc := range services {
			if svc.Running {
				up++
			}
		}

		summary := WorkerSummary{
			ID:          id,
			Ticket:      ticket,
			Description: description,
			Root:        entry.Root,
			IsPrincipal: id == PrincipalID,
			PortBase:    entry.PortBase,
			DBName:      entry.DBName,
			DBReady:     entry.DBName == "" || databases[entry.DBName],
			RepoCount:   len(entry.Projects),
			ServicesUp:  up,
			ServicesAll: len(services),
			Externals:   byWorker[id],
		}
		summary.Agents = workerAgents(id)
		if len(summary.Agents) > 0 {
			summary.Agent = summary.Agents[0]
		} else {
			summary.Agent = AgentStateFor(id)
		}
		if entry.PortBase > 0 {
			summary.PHPPort = entry.PortBase + 8
		}
		if summary.Description == "" && len(entry.Projects) > 0 && entry.Projects[0].Branch != "" {
			summary.Description = entry.Projects[0].Branch
		}
		// La rama del primer repo del worker (la del ticket): para la
		// etiqueta de la tarjeta.
		if len(entry.Projects) > 0 {
			dir := filepath.Join(repoRoot(id, entry), entry.Projects[0].Name)
			if entry.Projects[0].Name == "." {
				dir = repoRoot(id, entry)
			}
			if branch := repoBranch(dir); branch != "" {
				summary.Branch = branch
			} else if entry.Projects[0].Branch != "" {
				summary.Branch = entry.Projects[0].Branch
			}
		}
		// El % de la statusline del agente es el exacto (sabe la ventana
		// real); el transcript solo es respaldo cuando no esta en pantalla.
		if summary.Agent.Running && summary.Agent.CtxPct == 0 {
			summary.Agent.CtxPct = contextPct(entry.Root)
		}
		summary.Services = services
		summary.MemKB = workerMemKB(snap, summary.Agent, services, summary.Externals)
		// Ultima actividad de IA: la sesion tmux del agente o el transcript
		// mas reciente escrito en ese root.
		if summary.Agent.Running {
			summary.LastAct = tmuxx.SessionActivity(summary.Agent.Session)
		}
		if transcriptAct := lastAIActivity(repoRoot(id, entry)); transcriptAct > summary.LastAct {
			summary.LastAct = transcriptAct
		}
		out = append(out, summary)
	}

	// El worker con IA activa mas reciente arriba; empate: principal y ticket.
	sort.Slice(out, func(i, j int) bool {
		if out[i].LastAct != out[j].LastAct {
			return out[i].LastAct > out[j].LastAct
		}
		if out[i].IsPrincipal != out[j].IsPrincipal {
			return out[i].IsPrincipal
		}
		return out[i].ID < out[j].ID
	})
	return WorkspaceView{Workers: out, Externals: loose}
}

func Detail(id string, refreshPRs bool) (*WorkerDetail, error) {
	entries, err := AllEntries()
	if err != nil {
		return nil, err
	}
	entry, ok := entries[id]
	if !ok {
		return nil, ErrNotFound
	}

	ticket, description := splitWorkerID(id)
	base := repoRoot(id, entry)
	sessionKey := id
	if id == PrincipalID {
		sessionKey = ""
	}

	defs := LoadServiceDefs()
	services := ServicesForWorker(base, sessionKey, defs, LiveSessions())
	EnrichServicePorts(services)

	repos := make([]RepoState, len(entry.Projects))
	var wg sync.WaitGroup
	for i, project := range entry.Projects {
		wg.Add(1)
		go func(idx int, p config.WorktreeProject) {
			defer wg.Done()
			repos[idx] = repoState(base, p)
		}(i, project)
	}
	wg.Wait()

	up := 0
	for _, svc := range services {
		if svc.Running {
			up++
		}
	}

	roots := map[string]string{}
	for key, value := range entries {
		roots[key] = value.Root
	}
	byWorker, _ := classifyProcs(scanClaudeProcs(), roots)

	detail := &WorkerDetail{
		WorkerSummary: WorkerSummary{
			ID:          id,
			Ticket:      ticket,
			Description: description,
			Root:        entry.Root,
			IsPrincipal: id == PrincipalID,
			PortBase:    entry.PortBase,
			DBName:      entry.DBName,
			DBReady:     entry.DBName == "" || localDatabases()[entry.DBName],
			RepoCount:   len(entry.Projects),
			ServicesUp:  up,
			ServicesAll: len(services),
			Externals:   byWorker[id],
		},
		Repos:    repos,
		Services: services,
		PRs:      pullRequests(id, repos, refreshPRs),
	}
	detail.Agents = workerAgents(id)
	if len(detail.Agents) > 0 {
		detail.Agent = detail.Agents[0]
	} else {
		detail.Agent = AgentStateFor(id)
	}
	if entry.PortBase > 0 {
		detail.PHPPort = entry.PortBase + 8
	}
	detail.MemKB = workerMemKB(snapshotProcs(), detail.Agent, services, detail.Externals)
	if detail.Agent.Running && detail.Agent.CtxPct == 0 {
		detail.Agent.CtxPct = contextPct(entry.Root)
	}
	return detail, nil
}
