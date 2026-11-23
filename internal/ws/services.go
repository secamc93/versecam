package ws

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"versecam/internal/config"
	"versecam/internal/execx"
	"versecam/internal/tmuxx"
)

type ServiceDef struct {
	Name string `json:"name"`
	Dir  string `json:"dir"`
	Cmd  string `json:"cmd"`
	Desc string `json:"desc"`
	// Remote: una fuente de logs de otra maquina (produccion, staging). No es
	// codigo tuyo corriendo aqui: es un ssh que sigue un log alla. Vive en su
	// propia sesion de tmux como cualquier otro servicio, y por eso hereda
	// gratis el visor, el mosaico y el arranque/parada.
	Remote bool   `json:"remote,omitempty"`
	Host   string `json:"host,omitempty"`
}

// LoadRemoteDefs lee las fuentes remotas del workspace (remote_conf), con el
// mismo formato de siempre pero el segundo campo es el destino ssh:
//
//	nombre:::usuario@host:::comando remoto:::descripcion
//
// Ese campo se pasa TAL CUAL a ssh, asi que admite opciones: una llave
// concreta ("-i /ruta/prod.pem ubuntu@1.2.3.4"), un puerto ("-p 2222 ...") o
// un alias de ~/.ssh/config ("prod"), que es lo mas limpio.
//
// El comando se ejecuta ALLA; lo normal es un follow de logs
// ("docker logs -f --tail 200 api", "journalctl -fu api").
func LoadRemoteDefs() []ServiceDef {
	var out []ServiceDef
	for _, def := range parseDefs(config.RemoteConf) {
		if def.Name == "" || def.Dir == "" || def.Cmd == "" {
			continue
		}
		// Destino "-" (o "local"): el comando NO se envuelve en ssh y corre
		// aqui. Es la puerta para llegar a produccion por otro transporte
		// (aws ssm, kubectl logs, un script propio) sin cambiar el panel.
		if def.Dir == "-" || def.Dir == "local" {
			out = append(out, ServiceDef{
				Name: def.Name, Host: "local", Cmd: def.Cmd,
				Desc: def.Desc, Remote: true, Dir: ".",
			})
			continue
		}
		out = append(out, ServiceDef{
			Name: def.Name,
			Host: sshTarget(def.Dir),
			// -tt fuerza tty (sin el, muchos follow de logs no emiten nada) y
			// el comando remoto va entre comillas: lo interpreta la shell del
			// OTRO lado, no la de aqui.
			Cmd:    "ssh -tt " + def.Dir + " " + shellQuote(def.Cmd),
			Desc:   def.Desc,
			Remote: true,
			Dir:    ".",
		})
	}
	return out
}

// LoadServiceDefs devuelve los servicios del workspace: los locales del
// services_conf y las fuentes remotas del remote_conf. Van juntos a proposito,
// para que todo lo que ya opera sobre servicios (arrancar, parar, logs,
// validar un id que llega por URL) funcione igual con los remotos.
func LoadServiceDefs() []ServiceDef {
	return append(parseDefs(config.ServicesConf), LoadRemoteDefs()...)
}

// localServiceDef busca SOLO entre los servicios locales: los remotos se
// resuelven por su id "ssh:", nunca por nombre suelto.
func localServiceDef(name string) (ServiceDef, bool) {
	for _, def := range parseDefs(config.ServicesConf) {
		if def.Name == name {
			return def, true
		}
	}
	return ServiceDef{}, false
}

// sshTarget saca el destino de un campo que puede traer opciones, para
// mostrarlo corto en el panel: de "-i /ruta/prod.pem ubuntu@1.2.3.4" queda
// "ubuntu@1.2.3.4".
func sshTarget(raw string) string {
	fields := strings.Fields(raw)
	for i := len(fields) - 1; i >= 0; i-- {
		if !strings.HasPrefix(fields[i], "-") && (i == 0 || !strings.HasPrefix(fields[i-1], "-") || strings.Contains(fields[i], "@")) {
			return fields[i]
		}
	}
	return raw
}

// parseDefs lee un archivo de definiciones "a:::b:::c:::d".
func parseDefs(path string) []ServiceDef {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	var defs []ServiceDef
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":::")
		if len(parts) < 4 {
			continue
		}
		defs = append(defs, ServiceDef{
			Name: parts[0], Dir: parts[1], Cmd: parts[2], Desc: parts[3],
		})
	}
	return defs
}

type ServiceState struct {
	Name    string `json:"name"`
	Desc    string `json:"desc"`
	Running bool   `json:"running"`
	Session string `json:"session"`
	PID     string `json:"pid"`
	Ports   []int  `json:"ports,omitempty"`
	MemKB   int64  `json:"mem_kb,omitempty"`
	// External: lo levanto algo que no es el panel (un script del proyecto, tu
	// en otra terminal). Se detecta por el puerto que sirve desde su carpeta.
	External bool `json:"external,omitempty"`
	// Host: el destino ssh de una fuente de logs remota.
	Host string `json:"host,omitempty"`
	// LogTarget: el pane de tmux donde corre de verdad ("sesion:ventana.pane").
	// Solo se llena para los externos; el resto sale de su propia sesion.
	LogTarget string `json:"-"`
	// Los de infraestructura (contenedores detectados solos) viajan por la
	// misma lista: el panel los distingue por Kind y los maneja por ID.
	ID    string `json:"id,omitempty"`    // vacio = el propio Name (proceso del services_conf)
	Kind  string `json:"kind,omitempty"`  // postgres, redis, rabbit, nats, docker...
	State string `json:"state,omitempty"` // estado crudo del contenedor
	Image string `json:"image,omitempty"`
	// Para la vista de diagrama: en que capa va y de que depende.
	Tier  string   `json:"tier,omitempty"`  // app, servicio, infra
	Links []string `json:"links,omitempty"` // ids de los que consume
	// dependsOn viaja solo dentro del paquete: son nombres de servicios del
	// compose, que linkServices traduce a ids.
	dependsOn []string
}

// RemoteIDPrefix marca los ids de las fuentes remotas en la API, como
// "docker:" marca los contenedores.
const RemoteIDPrefix = "ssh:"

// remoteSession: las sesiones de produccion van con su propio espacio de
// nombres para no chocar con el servicio local del mismo nombre.
func remoteSession(name string) string {
	return config.VelPrefix + "-prod-" + name
}

// IsRemoteID distingue las fuentes remotas de los servicios locales.
func IsRemoteID(id string) bool { return strings.HasPrefix(id, RemoteIDPrefix) }

// RemoteDefFor busca la definicion remota detras de un id "ssh:<nombre>".
func RemoteDefFor(id string) (ServiceDef, bool) {
	name := strings.TrimPrefix(id, RemoteIDPrefix)
	for _, def := range LoadRemoteDefs() {
		if def.Name == name {
			return def, true
		}
	}
	return ServiceDef{}, false
}

// RemoteAction arranca, corta o reinicia UNA fuente remota.
func RemoteAction(root, id, action string) (string, error) {
	def, ok := RemoteDefFor(id)
	if !ok {
		return "", ErrNotFound
	}
	sess := remoteSession(def.Name)
	switch action {
	case "start":
		if tmuxx.HasSession(sess) {
			return "", fmt.Errorf("%s ya esta conectado", def.Name)
		}
		return "", nativeStart(sess, root, def.Cmd, nil)
	case "stop":
		if !tmuxx.HasSession(sess) {
			return "", fmt.Errorf("%s no esta conectado", def.Name)
		}
		return "", tmuxx.Kill(sess)
	case "restart":
		if tmuxx.HasSession(sess) {
			_ = tmuxx.Kill(sess)
		}
		return "", nativeStart(sess, root, def.Cmd, nil)
	}
	return "", ErrNotFound
}

// RemoteLogs lee el pane de una fuente remota.
func RemoteLogs(id string, lines int) string {
	def, ok := RemoteDefFor(id)
	if !ok {
		return ""
	}
	return tmuxx.CaptureColor(remoteSession(def.Name), lines)
}

func velSession(worker, service string) string {
	if worker == "" {
		return config.VelPrefix + "-" + service
	}
	return config.VelPrefix + "-" + service + "-" + worker
}

// servicesForWorker solo reporta los servicios cuyo directorio existe dentro
// del worker: un worktree agrega repos bajo demanda, no los tiene todos.
func ServicesForWorker(root string, worker string, defs []ServiceDef, live map[string]bool) []ServiceState {
	var out []ServiceState
	dirs := map[string]string{} // servicio -> su carpeta, para leer su configuracion
	snap := snapshotProcs()
	// Procesos que viven dentro de la sesion del panel de cada servicio: su
	// puerto es de ese servicio aunque otros compartan la misma carpeta.
	owners := map[int]string{}
	for _, def := range defs {
		if def.Remote || !live[velSession(worker, def.Name)] {
			continue
		}
		if pane, err := strconv.Atoi(strings.TrimSpace(tmuxx.PanePID(velSession(worker, def.Name)))); err == nil {
			for _, pid := range snap.tree(pane) {
				owners[pid] = def.Name
			}
		}
	}
	evidence := serviceEvidence(root, defs, owners)
	for _, def := range defs {
		// Las fuentes remotas no son del worktree: produccion es una sola, no
		// una por rama. Se listan en el principal y punto.
		if def.Remote && worker != "" {
			continue
		}
		// Se comprueba la carpeta COMPLETA del servicio, no solo su repo: un
		// worktree agrega repos bajo demanda, y un servicio que ya no existe en
		// el arbol (se movio, se borro) no tiene por que seguir en la lista.
		if !def.Remote {
			if _, err := os.Stat(filepath.Join(root, def.Dir)); err != nil {
				continue
			}
		}
		sess := velSession(worker, def.Name)
		st := ServiceState{Name: def.Name, Desc: def.Desc, Session: sess, Tier: tierFor(def)}
		if def.Remote {
			// Id y sesion PROPIOS: un remoto puede llamarse igual que un
			// servicio local ("backend" alla y aca), y sin separarlos el panel
			// mostraria los logs locales creyendo que son de produccion.
			st.Tier, st.Kind, st.Host = "remoto", "ssh", def.Host
			st.ID = RemoteIDPrefix + def.Name
			st.Session = remoteSession(def.Name)
			sess = st.Session
		}
		// La sesion del panel cuenta solo si adentro corre algo mas que la
		// shell: si el comando murio al arrancar, queda una sesion viva y
		// vacia que no es un servicio.
		if live[sess] {
			pid := tmuxx.PanePID(sess)
			if snap.paneBusy(pid) {
				st.Running = true
				st.PID = pid
			} else {
				st.State = "sesion vacia"
			}
		}
		// Evidencia: alguien sirve un puerto desde la carpeta del servicio.
		// Da igual quien lo arranco (el panel, un script del proyecto, tu en
		// otra terminal): si esta sirviendo, esta corriendo.
		if found, ok := evidence[def.Name]; ok {
			st.Running = true
			st.State = ""
			st.Ports = found.Ports
			if st.PID == "" {
				st.PID = strconv.Itoa(found.PID)
				st.External = true
				st.LogTarget = paneTargetForPID(found.PID)
			}
		}
		dirs[def.Name] = filepath.Join(root, def.Dir)
		out = append(out, st)
	}
	out = append(out, infraStates(root)...)
	return linkServices(out, dirs)
}

// tierFor decide en que capa del diagrama va un proceso. El comando es la
// pista mas fiable (los bundlers de front son inconfundibles); la ruta
// desempata.
func tierFor(def ServiceDef) string {
	if def.Remote {
		return "remoto"
	}
	haystack := strings.ToLower(def.Cmd + " " + def.Dir + " " + def.Desc)
	for _, marker := range []string{"next", "vite", "astro", "nuxt", "ng serve", "react", "front", "web"} {
		if strings.Contains(haystack, marker) {
			return "app"
		}
	}
	return "servicio"
}

// linkServices conecta cada proceso con la infraestructura que consume. Nadie
// declara esas dependencias: se deducen de los puertos que menciona la
// configuracion del servicio y del depends_on de los compose.
func linkServices(services []ServiceState, dirs map[string]string) []ServiceState {
	byPort := map[int]string{}
	byName := map[string]string{}
	tiers := map[string]string{}
	for _, service := range services {
		id := serviceID(service)
		tiers[id] = service.Tier
		for _, port := range service.Ports {
			byPort[port] = id
		}
		// Los procesos todavia no tienen puerto medido aqui (eso sale del
		// arbol de procesos, mas tarde): se usa el que anuncia su descripcion,
		// que es como un front encuentra a su backend.
		if service.Kind == "" {
			for _, match := range descPortRe.FindAllStringSubmatch(service.Desc, -1) {
				if port, err := strconv.Atoi(match[1]); err == nil {
					byPort[port] = id
				}
			}
		}
		byName[service.Name] = id
	}
	for i, service := range services {
		id := serviceID(service)
		if service.Kind == "" {
			seen := map[string]bool{}
			for port := range envPorts(dirs[service.Name]) {
				target, ok := byPort[port]
				if !ok || target == id || seen[target] {
					continue
				}
				// Las referencias van en los dos sentidos (el backend tambien
				// conoce la URL del front), pero el diagrama solo dibuja hacia
				// abajo: de lo contrario deja de leerse como jerarquia.
				if tierRank(tiers[target]) < tierRank(service.Tier) {
					continue
				}
				seen[target] = true
				services[i].Links = append(services[i].Links, target)
			}
			sort.Strings(services[i].Links)
			continue
		}
		for _, dependency := range service.dependsOn {
			if target, ok := byName[dependency]; ok && target != id {
				services[i].Links = append(services[i].Links, target)
			}
		}
	}
	return services
}

// descPortRe: el puerto que el servicio anuncia en su descripcion, "(:3060)".
var descPortRe = regexp.MustCompile(`:(\d{3,5})\b`)

// tierRank ordena las capas de arriba hacia abajo en el diagrama.
func tierRank(tier string) int {
	switch tier {
	case "app":
		return 0
	case "infra":
		return 2
	default:
		return 1
	}
}

// serviceID: los de infraestructura se identifican por su id; los procesos,
// por su nombre.
func serviceID(service ServiceState) string {
	if service.ID != "" {
		return service.ID
	}
	return service.Name
}

// infraStates traduce la infraestructura detectada (postgres, redis, rabbit,
// nats...) al mismo tipo que consume el panel.
func infraStates(root string) []ServiceState {
	var out []ServiceState
	for _, service := range InfraForWorker(root) {
		desc := service.Image
		if service.Status != "" {
			desc += " · " + service.Status
		}
		out = append(out, ServiceState{
			Name:      service.Name,
			Desc:      desc,
			Running:   service.State == "running",
			Ports:     service.Ports,
			ID:        service.ID,
			Kind:      service.Kind,
			State:     service.State,
			Image:     service.Image,
			Tier:      "infra",
			dependsOn: service.DependsOn,
		})
	}
	return out
}

// RemoteConnect abre las sesiones de TODAS las fuentes remotas y
// RemoteDisconnect las cierra. Produccion se mira un rato y se suelta: el
// panel no deja sesiones ssh abiertas cuando sales de esa vista.
func RemoteConnect(root string) {
	for _, def := range LoadRemoteDefs() {
		sess := remoteSession(def.Name)
		if tmuxx.HasSession(sess) {
			continue
		}
		_ = nativeStart(sess, root, def.Cmd, nil)
	}
}

func RemoteDisconnect() int {
	closed := 0
	for _, def := range LoadRemoteDefs() {
		sess := remoteSession(def.Name)
		if tmuxx.HasSession(sess) {
			_ = tmuxx.Kill(sess)
			closed++
		}
	}
	return closed
}

// KnownService valida un nombre de servicio contra el manifiesto: los ids que
// llegan por URL nunca se usan sin validar.
func KnownService(name string) bool {
	for _, def := range LoadServiceDefs() {
		if def.Name == name {
			return true
		}
	}
	return false
}

func LiveSessions() map[string]bool {
	out := map[string]bool{}
	for _, s := range tmuxx.Sessions() {
		out[s] = true
	}
	return out
}

// velCommand ejecuta vel dentro del worker para que herede el contexto
// (puertos, BD y sufijo de sesion) que vel infiere del cwd. Sin vel_bin,
// versecam gestiona el servicio directo sobre tmux (mismo patron: la sesion
// sobrevive, hay scrollback y se puede hacer attach).
func VelCommand(root string, args ...string) (string, error) {
	if config.VelBin == "" {
		if len(args) != 2 {
			return "", fmt.Errorf("accion invalida")
		}
		return nativeService(root, args[0], args[1])
	}
	return execx.RunTimeout(60*time.Second, root, config.VelBin, args...)
}

func nativeService(root, action, name string) (string, error) {
	found, ok := localServiceDef(name)
	if !ok {
		return "", fmt.Errorf("servicio desconocido: %s", name)
	}
	def := &found
	sess := velSession(workerIDForRoot(root), name)
	dir := filepath.Join(root, def.Dir)

	switch action {
	case "start":
		if tmuxx.HasSession(sess) {
			return "", fmt.Errorf("%s ya esta corriendo", name)
		}
		return "", nativeStart(sess, dir, def.Cmd, WorkerEnv(workerIDForRoot(root)))
	case "stop":
		if !tmuxx.HasSession(sess) {
			// Puede estar corriendo igual, levantado por fuera: el panel no
			// mata procesos que no arranco.
			return "", fmt.Errorf("%s no lo levanto el panel: detenlo donde lo iniciaste", name)
		}
		return "", tmuxx.Kill(sess)
	case "restart":
		if tmuxx.HasSession(sess) {
			_ = tmuxx.Kill(sess)
		}
		return "", nativeStart(sess, dir, def.Cmd, WorkerEnv(workerIDForRoot(root)))
	}
	return "", fmt.Errorf("accion no permitida: %s", action)
}

// nativeStart abre la sesion del servicio con el contexto del worker en su
// entorno (VEL_WORKER, VEL_PORT_BASE...): el comando del services_conf lo usa
// para levantar la copia del worker en sus propios puertos.
func nativeStart(sess, dir, cmd string, env []string) error {
	args := []string{"new-session", "-d", "-s", sess, "-c", dir, "-x", "220", "-y", "50"}
	for _, kv := range env {
		args = append(args, "-e", kv)
	}
	if _, err := tmuxx.Run(args...); err != nil {
		return err
	}
	tmuxx.SessionsInvalidate()
	_, _ = tmuxx.Run("set-option", "-t", sess, "history-limit", "50000")
	if _, err := tmuxx.Run("send-keys", "-t", sess, "-l", cmd); err != nil {
		return err
	}
	_, err := tmuxx.Run("send-keys", "-t", sess, "Enter")
	return err
}

func workerIDForRoot(root string) string {
	entries, err := AllEntries()
	if err != nil {
		return ""
	}
	for id, entry := range entries {
		if entry.Root == root {
			if id == PrincipalID {
				return ""
			}
			return id
		}
	}
	return ""
}

func ServiceLogs(worker, service string, lines int) string {
	// Un servicio levantado por fuera tiene sus logs en OTRA ventana de tmux:
	// mostrar la sesion del panel enseñaria una shell vacia (o el error con el
	// que murio el intento de arranque), que no es lo que el usuario busca.
	if target := externalLogTarget(worker, service); target != "" {
		return tmuxx.CaptureTarget(target, lines)
	}
	// Las sesiones de servicios del principal no llevan sufijo de worker
	// (vel-api, no vel-api-principal). Con colores: los logs son para ojos
	// humanos.
	if worker == PrincipalID {
		worker = ""
	}
	return tmuxx.CaptureColor(velSession(worker, service), lines)
}

// externalLogTarget devuelve el pane donde corre de verdad un servicio que no
// arranco el panel, o vacio si lo arranco el panel (o si no vive en tmux).
func externalLogTarget(worker, service string) string {
	root, err := RepoRootFor(worker)
	if err != nil {
		return ""
	}
	key := worker
	if key == PrincipalID {
		key = ""
	}
	for _, st := range ServicesForWorker(root, key, LoadServiceDefs(), LiveSessions()) {
		if st.Name == service {
			return st.LogTarget
		}
	}
	return ""
}
