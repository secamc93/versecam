package ws

// Las tareas del agente NO se leen de la pantalla. Cada version del TUI de
// Claude las pinta distinto (colgando del spinner en 2.1.228, en un panel
// sobre el prompt en 2.1.229) y las borra en cuanto no queda ninguna abierta,
// asi que la pantalla es una fuente que se cae sola. La fuente estable es el
// transcript JSONL de la sesion: ahi quedan escritos TaskCreate y TaskUpdate
// con su id y su estado, y el archivo solo crece.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"versecam/internal/execx"
	"versecam/internal/tmuxx"
)

type Task struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Status  string `json:"status"` // pending | in_progress | completed
}

// TaskProgress resume la lista para el encabezado de la tarjeta.
func TaskProgress(tasks []Task) (done, total int, current string) {
	for _, task := range tasks {
		switch task.Status {
		case "completed":
			done++
		case "in_progress":
			if current == "" {
				current = task.Subject
			}
		}
	}
	return done, len(tasks), current
}

// agentPIDForSession devuelve el pid del CLI de agente que vive bajo el pane.
func agentPIDForSession(sess string) int {
	root, err := strconv.Atoi(strings.TrimSpace(tmuxx.PanePID(sess)))
	if err != nil {
		return 0
	}
	ancestors := map[int]bool{root: true}
	for _, pid := range agentProcs() {
		if isDescendantOf(pid, ancestors) {
			return pid
		}
	}
	return 0
}

// projectSlug replica como Claude nombra la carpeta del proyecto dentro de
// <config>/projects: la ruta con TODO lo que no sea alfanumerico cambiado por
// guion ("/home/user/Proyectos/demo" -> "-home-user-Proyectos-demo").
func projectSlug(dir string) string {
	var out strings.Builder
	for _, r := range dir {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out.WriteRune(r)
		default:
			out.WriteByte('-')
		}
	}
	return out.String()
}

// sessionIDForProc ata un proceso vivo con SU conversacion. Hace falta porque
// en un mismo proyecto puede haber varios claude a la vez (el del panel y el
// que alguien dejo abierto en una terminal) y el transcript no guarda el pid
// ni el entorno del proceso guarda el id de sesion. El unico hilo que los une
// es /tmp/claude-<uid>/<slug>/<sessionId>, que el CLI crea un segundo despues
// de arrancar: se busca el directorio que nacio junto con el proceso.
//
// Ese directorio solo identifica la PRIMERA sesion del proceso. /clear abre
// una sesion nueva (directorio y .jsonl nuevos) sin reiniciar el proceso, asi
// que entre las sesiones nacidas despues del arranque se prefiere la que tiene
// el transcript escrito mas recientemente en el config de ESTE proceso,
// descartando las que otro claude vivo del mismo proyecto ya tiene por suyas.
func sessionIDForProc(pid int, slug, projectDir string, started time.Time) string {
	if started.IsZero() {
		return ""
	}
	for _, base := range []string{os.TempDir(), "/tmp"} {
		births := sessionDirBirths(filepath.Join(base, fmt.Sprintf("claude-%d", os.Getuid()), slug))
		if len(births) == 0 {
			continue
		}
		claimed := map[string]bool{}
		for _, other := range agentProcs() {
			if other == pid {
				continue
			}
			otherCwd, err := os.Readlink("/proc/" + strconv.Itoa(other) + "/cwd")
			if err != nil || projectSlug(otherCwd) != slug {
				continue
			}
			if id := bornSession(births, procStart(other)); id != "" {
				claimed[id] = true
			}
		}
		if id := pickSession(births, started, claimed, transcriptMTime(projectDir)); id != "" {
			return id
		}
	}
	return ""
}

// sessionDirBirths devuelve la fecha de nacimiento de cada directorio de
// sesion. stat(1) y no os.Stat: la fecha de NACIMIENTO del directorio no la
// expone la stdlib, y es justo la que no se mueve despues.
func sessionDirBirths(dir string) map[string]time.Time {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	args := []string{"-c", "%W %n"}
	for _, entry := range entries {
		if entry.IsDir() {
			args = append(args, filepath.Join(dir, entry.Name()))
		}
	}
	if len(args) == 2 {
		return nil
	}
	out, err := execx.RunTimeout(5*time.Second, "", "stat", args...)
	if err != nil {
		return nil
	}
	births := map[string]time.Time{}
	for _, line := range strings.Split(out, "\n") {
		epoch, path, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok {
			continue
		}
		seconds, err := strconv.ParseInt(epoch, 10, 64)
		if err != nil || seconds <= 0 {
			continue
		}
		births[filepath.Base(path)] = time.Unix(seconds, 0)
	}
	return births
}

// bornSession es la regla original: el directorio que nacio entre 2 s antes y
// 90 s despues del arranque, el mas cercano.
func bornSession(births map[string]time.Time, started time.Time) string {
	best, bestGap := "", time.Duration(0)
	for id, born := range births {
		gap := born.Sub(started)
		if gap < -2*time.Second || gap > 90*time.Second {
			continue
		}
		if best == "" || gap < bestGap || (gap == bestGap && id < best) {
			best, bestGap = id, gap
		}
	}
	return best
}

// pickSession elige, entre las sesiones nacidas despues del arranque y no
// reclamadas por otro proceso, la de transcript mas reciente. Si ninguna tiene
// transcript, queda la regla original.
func pickSession(births map[string]time.Time, started time.Time, claimed map[string]bool, mtime func(id string) (time.Time, bool)) string {
	best, bestAt := "", time.Time{}
	for id, born := range births {
		if claimed[id] || born.Sub(started) < -2*time.Second {
			continue
		}
		at, ok := mtime(id)
		if !ok {
			continue
		}
		if best == "" || at.After(bestAt) || (at.Equal(bestAt) && id > best) {
			best, bestAt = id, at
		}
	}
	if best != "" {
		return best
	}
	return bornSession(births, started)
}

func transcriptMTime(projectDir string) func(id string) (time.Time, bool) {
	return func(id string) (time.Time, bool) {
		info, err := os.Stat(filepath.Join(projectDir, id+".jsonl"))
		if err != nil {
			return time.Time{}, false
		}
		return info.ModTime(), true
	}
}

// registeredSession lee <config>/sessions/<pid>.json (Claude Code >= 2.1).
func registeredSession(configDir string, pid int) string {
	raw, err := os.ReadFile(filepath.Join(configDir, "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return ""
	}
	var reg struct {
		PID       int    `json:"pid"`
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(raw, &reg) != nil || reg.PID != pid || strings.ContainsAny(reg.SessionID, "/\\.") {
		return ""
	}
	return reg.SessionID
}

// procStart: el mtime de /proc/<pid> es la hora de arranque del proceso.
func procStart(pid int) time.Time {
	if info, err := os.Stat("/proc/" + strconv.Itoa(pid)); err == nil {
		return info.ModTime()
	}
	return time.Time{}
}

// transcriptForPID devuelve el JSONL que escribe ese claude. Con el id de
// sesion es exacto; si no se pudo averiguar (otra version del CLI, otro
// TMPDIR) se cae al mas reciente de la carpeta del proyecto que se haya tocado
// desde que arranco el proceso.
func transcriptForPID(pid int) string {
	proc := "/proc/" + strconv.Itoa(pid)
	cwd, err := os.Readlink(proc + "/cwd")
	if err != nil {
		return ""
	}
	configDir := ""
	if raw, err := os.ReadFile(proc + "/environ"); err == nil {
		for _, kv := range strings.Split(string(raw), "\x00") {
			if value, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
				configDir = value
			}
		}
	}
	if configDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		configDir = filepath.Join(home, ".claude")
	}
	started := procStart(pid)

	slug := projectSlug(cwd)
	dir := filepath.Join(configDir, "projects", slug)
	// Lo exacto: el CLI registra su sesion ACTUAL en sessions/<pid>.json y
	// la actualiza con /resume, /clear y compañia (la deduccion por fechas de
	// abajo se equivoca justo ahi: se queda con la sesion con la que arranco).
	if id := registeredSession(configDir, pid); id != "" {
		path := filepath.Join(dir, id+".jsonl")
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	if id := sessionIDForProc(pid, slug, dir, started); id != "" {
		path := filepath.Join(dir, id+".jsonl")
		if _, err := os.Stat(path); err == nil {
			return path
		}
		// La sesion existe pero todavia no escribio: sin tareas. Adivinar aqui
		// es peor que no mostrar nada, porque el candidato mas reciente suele
		// ser la conversacion de OTRO claude del mismo proyecto.
		return ""
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	best, bestAt := "", time.Time{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().Before(started) {
			continue
		}
		if info.ModTime().After(bestAt) {
			best, bestAt = filepath.Join(dir, entry.Name()), info.ModTime()
		}
	}
	return best
}

func transcriptFor(sess string) string {
	pid := agentPIDForSession(sess)
	if pid == 0 {
		return ""
	}
	return transcriptForPID(pid)
}

// taskLog es el estado del parser de UN transcript. El archivo solo crece, asi
// que cada refresco lee unicamente los bytes nuevos: la primera pasada puede
// ser de megas, las siguientes son de unas lineas.
type taskLog struct {
	mu      sync.Mutex
	offset  int64
	tasks   []Task
	checked time.Time
}

var (
	taskLogsMu sync.Mutex
	taskLogs   = map[string]*taskLog{} // por ruta de transcript
	taskPaths  = map[string]pathLookup{}
)

type pathLookup struct {
	path string
	at   time.Time
}

// transcriptCached: resolver la ruta cuesta leer /proc, listar directorios y
// un stat(1), y esto corre por cada pestaña de cada worker en cada refresco.
func transcriptCached(key string, resolve func() string) string {
	taskLogsMu.Lock()
	defer taskLogsMu.Unlock()
	if entry, ok := taskPaths[key]; ok && time.Since(entry.at) < 5*time.Second {
		return entry.path
	}
	path := resolve()
	taskPaths[key] = pathLookup{path: path, at: time.Now()}
	return path
}

// SessionTasks devuelve la lista de tareas de la sesion tmux, en el orden en
// que se crearon. Vacia si el agente no usa tareas o si no se encontro su
// transcript.
func SessionTasks(sess string) []Task {
	return tasksFrom(transcriptCached("sess:"+sess, func() string { return transcriptFor(sess) }))
}

// ProcTasks hace lo mismo para un claude suelto (fuera de tmux), que se conoce
// solo por su pid.
func ProcTasks(pid int) []Task {
	key := "pid:" + strconv.Itoa(pid)
	return tasksFrom(transcriptCached(key, func() string { return transcriptForPID(pid) }))
}

func tasksFrom(path string) []Task {
	if path == "" {
		return nil
	}
	taskLogsMu.Lock()
	log := taskLogs[path]
	if log == nil {
		log = &taskLog{}
		taskLogs[path] = log
	}
	taskLogsMu.Unlock()

	log.mu.Lock()
	defer log.mu.Unlock()
	if time.Since(log.checked) >= time.Second {
		log.checked = time.Now()
		log.refresh(path)
	}
	if len(log.tasks) == 0 {
		return nil
	}
	return append([]Task(nil), log.tasks...)
}

func (log *taskLog) refresh(path string) {
	info, err := os.Stat(path)
	if err != nil {
		return
	}
	if info.Size() < log.offset { // el archivo se rehizo: a leerlo entero
		log.offset, log.tasks = 0, nil
	}
	if info.Size() == log.offset {
		return
	}
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()
	if _, err := file.Seek(log.offset, io.SeekStart); err != nil {
		return
	}
	data := make([]byte, info.Size()-log.offset)
	read, err := io.ReadFull(file, data)
	if err != nil && read == 0 {
		return
	}
	data = data[:read]
	// La ultima linea puede estar a medio escribir: se corta en el ultimo
	// salto y el resto se lee en el proximo refresco.
	cut := bytes.LastIndexByte(data, '\n')
	if cut < 0 {
		return
	}
	log.offset += int64(cut + 1)
	for _, line := range bytes.Split(data[:cut], []byte("\n")) {
		log.apply(line)
	}
}

// createdResult es lo que devuelve TaskCreate: de ahi sale el id real con el
// que despues llegan los TaskUpdate.
var createdResult = regexp.MustCompile(`Task #(\d+) created successfully: (.*)`)

type contentItem struct {
	Type  string `json:"type"`
	Name  string `json:"name"`
	Input struct {
		Subject string `json:"subject"`
		TaskID  string `json:"taskId"`
		Status  string `json:"status"`
	} `json:"input"`
	Content json.RawMessage `json:"content"`
}

func (log *taskLog) apply(line []byte) {
	// Filtro barato: el 99% de las lineas del transcript no habla de tareas y
	// no vale la pena pasarlas por el parser de JSON.
	if !bytes.Contains(line, []byte("Task")) {
		return
	}
	var entry struct {
		IsSidechain bool `json:"isSidechain"`
		Message     struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	// Las tareas de un subagente son suyas, no del worker.
	if json.Unmarshal(line, &entry) != nil || entry.IsSidechain {
		return
	}
	var items []contentItem
	if json.Unmarshal(entry.Message.Content, &items) != nil {
		return
	}
	for _, item := range items {
		switch {
		case item.Type == "tool_use" && item.Name == "TaskCreate":
			log.tasks = append(log.tasks, Task{Subject: item.Input.Subject, Status: "pending"})
		case item.Type == "tool_use" && item.Name == "TaskUpdate":
			log.setStatus(item.Input.TaskID, item.Input.Status)
		case item.Type == "tool_result":
			log.adopt(item.Content)
		}
	}
}

// adopt le pone a la tarea recien creada el id que devolvio la herramienta.
func (log *taskLog) adopt(raw json.RawMessage) {
	if len(raw) == 0 {
		return
	}
	text := ""
	if err := json.Unmarshal(raw, &text); err != nil {
		var blocks []struct {
			Text string `json:"text"`
		}
		if json.Unmarshal(raw, &blocks) != nil {
			return
		}
		var joined strings.Builder
		for _, block := range blocks {
			joined.WriteString(block.Text)
			joined.WriteByte('\n')
		}
		text = joined.String()
	}
	if !strings.Contains(text, "created successfully") {
		return
	}
	for _, match := range createdResult.FindAllStringSubmatch(text, -1) {
		log.assign(match[1], strings.TrimSpace(match[2]))
	}
}

func (log *taskLog) assign(id, subject string) {
	for i := range log.tasks {
		if log.tasks[i].ID == "" && log.tasks[i].Subject == subject {
			log.tasks[i].ID = id
			return
		}
	}
	for i := range log.tasks {
		if log.tasks[i].ID == "" {
			log.tasks[i].ID, log.tasks[i].Subject = id, subject
			return
		}
	}
	// El TaskCreate quedo fuera de lo leido: la tarea nace del resultado.
	log.tasks = append(log.tasks, Task{ID: id, Subject: subject, Status: "pending"})
}

func (log *taskLog) setStatus(id, status string) {
	if id == "" || status == "" {
		return
	}
	for i := range log.tasks {
		if log.tasks[i].ID == id {
			log.tasks[i].Status = status
			return
		}
	}
	// Sin id conocido: Claude los numera correlativos desde 1.
	if n, err := strconv.Atoi(id); err == nil && n >= 1 && n <= len(log.tasks) {
		log.tasks[n-1].Status = status
	}
}
