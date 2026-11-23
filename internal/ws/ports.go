package ws

// Deteccion de puertos reales de cada servicio: se cruza el arbol de procesos
// del pane de tmux con los sockets TCP en LISTEN. Es la evidencia de que el
// servicio escucha, no la convencion de offsets del worktree.

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"versecam/internal/execx"
	"versecam/internal/tmuxx"
)

var (
	ssListenLine = regexp.MustCompile(`:(\d+)\s+\S+\s+users:\((.+)\)`)
	ssPIDField   = regexp.MustCompile(`pid=(\d+)`)
)

// listeningPortsByPID mapea pid -> puertos TCP en LISTEN con una sola pasada
// de ss. Sin sudo solo se ven los procesos propios, que es lo que se necesita.
func listeningPortsByPID() map[int][]int {
	out, err := execx.RunTimeout(5*time.Second, "", "ss", "-tlnp")
	if err != nil {
		return nil
	}
	result := map[int][]int{}
	for _, line := range strings.Split(out, "\n") {
		match := ssListenLine.FindStringSubmatch(line)
		if match == nil {
			continue
		}
		port, err := strconv.Atoi(match[1])
		if err != nil {
			continue
		}
		for _, pidMatch := range ssPIDField.FindAllStringSubmatch(match[2], -1) {
			pid, _ := strconv.Atoi(pidMatch[1])
			result[pid] = append(result[pid], port)
		}
	}
	return result
}

// procSnapshot es una foto de todos los procesos: arbol padre-hijo, RSS y
// nombre. Una sola pasada de ps sirve para puertos, memoria y para saber si en
// una sesion vive algo mas que la shell.
type procSnapshot struct {
	children map[int][]int
	rssKB    map[int]int64
	comm     map[int]string
}

// El snapshot se cachea: List() lo pide por cada worker en cada refresco y es
// la misma foto para todos. Nadie lo modifica despues de construirlo.
var (
	snapMu   sync.Mutex
	snapLast *procSnapshot
	snapAt   time.Time
)

func snapshotProcs() *procSnapshot {
	snapMu.Lock()
	defer snapMu.Unlock()
	if snapLast != nil && time.Since(snapAt) < 2*time.Second {
		return snapLast
	}
	snap := &procSnapshot{children: map[int][]int{}, rssKB: map[int]int64{}, comm: map[int]string{}}
	out, err := execx.RunTimeout(5*time.Second, "", "ps", "-eo", "pid=,ppid=,rss=,comm=")
	if err != nil {
		return snap
	}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		parent, err2 := strconv.Atoi(fields[1])
		rss, err3 := strconv.ParseInt(fields[2], 10, 64)
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		snap.children[parent] = append(snap.children[parent], pid)
		snap.rssKB[pid] = rss
		snap.comm[pid] = strings.Join(fields[3:], " ")
	}
	snapLast, snapAt = snap, time.Now()
	return snap
}

var shellNames = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true,
}

// paneBusy: en el pane corre algo mas que la shell. Cuando el comando del
// servicio muere (el puerto ya estaba ocupado, un error de arranque) la sesion
// queda viva y VACIA, y eso no es un servicio corriendo por mas que la sesion
// exista.
func (snap *procSnapshot) paneBusy(panePID string) bool {
	root, err := strconv.Atoi(strings.TrimSpace(panePID))
	if err != nil {
		return false
	}
	for _, pid := range snap.tree(root) {
		if !shellNames[snap.comm[pid]] {
			return true
		}
	}
	return false
}

// tree devuelve el pid raiz y todos sus descendientes (shell -> wgo -> go run
// -> binario).
func (snap *procSnapshot) tree(rootPID int) []int {
	seen := map[int]bool{}
	queue := []int{rootPID}
	var out []int
	for len(queue) > 0 {
		pid := queue[0]
		queue = queue[1:]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		out = append(out, pid)
		queue = append(queue, snap.children[pid]...)
	}
	return out
}

func (snap *procSnapshot) treeRSSKB(panePID string) int64 {
	root, err := strconv.Atoi(strings.TrimSpace(panePID))
	if err != nil {
		return 0
	}
	var total int64
	for _, pid := range snap.tree(root) {
		total += snap.rssKB[pid]
	}
	return total
}

func (snap *procSnapshot) treePorts(panePID string, listening map[int][]int) []int {
	root, err := strconv.Atoi(strings.TrimSpace(panePID))
	if err != nil {
		return nil
	}
	var ports []int
	for _, pid := range snap.tree(root) {
		ports = append(ports, listening[pid]...)
	}
	sort.Ints(ports)
	deduped := ports[:0]
	for i, port := range ports {
		if i == 0 || port != ports[i-1] {
			deduped = append(deduped, port)
		}
	}
	return deduped
}

// ---- Evidencia: quien esta sirviendo, sin importar quien lo arranco --------
//
// Un servicio no esta "corriendo" porque exista su sesion de tmux, sino porque
// hay un proceso sirviendo desde SU carpeta. Con eso da igual si lo levanto el
// panel, un script del proyecto o el usuario a mano en otra terminal, y no
// hace falta declarar ningun puerto: el puerto sale como resultado.

type listeningProc struct {
	PID   int
	CWD   string
	Ports []int
}

var (
	listenMu   sync.Mutex
	listenLast []listeningProc
	listenAt   time.Time
)

// listeningProcs son los procesos con un socket TCP en LISTEN, con su
// directorio de trabajo. Se cachea igual que el snapshot: la lista es la misma
// para todos los workers de un refresco.
func listeningProcs() []listeningProc {
	listenMu.Lock()
	defer listenMu.Unlock()
	if listenLast != nil && time.Since(listenAt) < 2*time.Second {
		return listenLast
	}
	out := []listeningProc{}
	for pid, ports := range listeningPortsByPID() {
		cwd, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/cwd")
		if err != nil {
			continue // el proceso murio o no es nuestro
		}
		sort.Ints(ports)
		out = append(out, listeningProc{PID: pid, CWD: cwd, Ports: dedupeInts(ports)})
	}
	listenLast, listenAt = out, time.Now()
	return out
}

type svcEvidence struct {
	PID   int
	Ports []int
}

// serviceEvidence empareja cada proceso que escucha con su servicio. owners
// trae los procesos que viven dentro de la sesion del panel de cada servicio
// (pid -> servicio): esa es la prueba mas fuerte y gana siempre.
func serviceEvidence(root string, defs []ServiceDef, owners map[int]string) map[string]svcEvidence {
	return matchEvidence(root, defs, owners, listeningProcs(), procExeName)
}

// matchEvidence: para lo que no arranco el panel, gana el directorio MAS
// ESPECIFICO (un servicio en la raiz del worktree no se queda con lo que corre
// en la carpeta de otro). Si varios servicios comparten esa carpeta (p.ej.
// varios simuladores en back/testing) desempata el ejecutable: "siigo-sim" es
// de "go run ./cmd/siigo-sim". Si sigue ambiguo no se atribuye: mejor sin
// puerto que con el puerto de otro.
func matchEvidence(root string, defs []ServiceDef, owners map[int]string, procs []listeningProc, exeOf func(int) string) map[string]svcEvidence {
	type cand struct{ name, dir, cmd string }
	cands := make([]cand, 0, len(defs))
	known := map[string]bool{}
	for _, def := range defs {
		if def.Remote {
			continue
		}
		cands = append(cands, cand{def.Name, filepath.Clean(filepath.Join(root, def.Dir)), def.Cmd})
		known[def.Name] = true
	}
	cleanRoot := filepath.Clean(root)
	out := map[string]svcEvidence{}
	add := func(name string, proc listeningProc) {
		found := out[name]
		if found.PID == 0 {
			found.PID = proc.PID
		}
		found.Ports = dedupeInts(append(found.Ports, proc.Ports...))
		out[name] = found
	}
	for _, proc := range procs {
		if name, ok := owners[proc.PID]; ok && known[name] {
			add(name, proc)
			continue
		}
		cwd := filepath.Clean(proc.CWD)
		var tied []cand
		bestLen := -1
		for _, c := range cands {
			if !underPath(cwd, c.dir) {
				continue
			}
			if c.dir == cleanRoot && cwd != c.dir {
				continue // servicio "raiz": solo lo que corre en la raiz misma
			}
			switch {
			case len(c.dir) > bestLen:
				tied, bestLen = []cand{c}, len(c.dir)
			case len(c.dir) == bestLen:
				tied = append(tied, c)
			}
		}
		if len(tied) == 1 {
			add(tied[0].name, proc)
			continue
		}
		if len(tied) == 0 {
			continue
		}
		exe := exeOf(proc.PID)
		pick := ""
		for _, c := range tied {
			if cmdRunsExe(c.cmd, exe) {
				if pick != "" {
					pick = ""
					break
				}
				pick = c.name
			}
		}
		if pick != "" {
			add(pick, proc)
		}
	}
	return out
}

// cmdRunsExe: el comando del servicio nombra al ejecutable (por su ruta o su
// ultimo segmento: "./cmd/siigo-sim" -> "siigo-sim").
func cmdRunsExe(cmd, exe string) bool {
	if exe == "" {
		return false
	}
	for _, field := range strings.Fields(cmd) {
		if filepath.Base(strings.TrimSuffix(field, "/")) == exe {
			return true
		}
	}
	return false
}

// procExeName: nombre del binario del proceso (los de go run viven en un
// directorio temporal pero conservan el nombre del paquete).
func procExeName(pid int) string {
	target, err := os.Readlink("/proc/" + strconv.Itoa(pid) + "/exe")
	if err != nil {
		return ""
	}
	return filepath.Base(strings.TrimSuffix(target, " (deleted)"))
}

func dedupeInts(values []int) []int {
	sort.Ints(values)
	out := values[:0]
	for i, value := range values {
		if i == 0 || value != values[i-1] {
			out = append(out, value)
		}
	}
	return out
}

func EnrichServicePorts(services []ServiceState) {
	listening := listeningPortsByPID()
	snap := snapshotProcs()
	for i := range services {
		if !services[i].Running || services[i].PID == "" {
			continue
		}
		services[i].Ports = snap.treePorts(services[i].PID, listening)
		services[i].MemKB = snap.treeRSSKB(services[i].PID)
	}
}

// paneTargetForPID busca en que pane de tmux vive un proceso y devuelve su
// destino ("sesion:ventana.pane"). Es lo que permite mostrar los logs de un
// servicio que levanto un script del proyecto, en vez de la sesion que el
// panel dejo vacia.
var (
	panesMu   sync.Mutex
	panesLast string
	panesAt   time.Time
)

func paneTargetForPID(pid int) string {
	panesMu.Lock()
	raw := panesLast
	if time.Since(panesAt) >= 2*time.Second {
		out, err := tmuxx.Run("list-panes", "-a", "-F", "#{pane_pid}|#{session_name}:#{window_index}.#{pane_index}")
		if err == nil {
			raw, panesLast, panesAt = out, out, time.Now()
		}
	}
	panesMu.Unlock()
	if raw == "" {
		return ""
	}
	snap := snapshotProcs()
	for _, line := range strings.Split(raw, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), "|", 2)
		if len(parts) != 2 {
			continue
		}
		panePID, err := strconv.Atoi(parts[0])
		if err != nil {
			continue
		}
		for _, child := range snap.tree(panePID) {
			if child == pid {
				return parts[1]
			}
		}
	}
	return ""
}
