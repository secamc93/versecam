# versecam

Panel multi-agente para la terminal: gestiona varios worktrees en paralelo,
cada uno con sus agentes de IA (Claude Code, kimi code o cualquier CLI
compatible), servicios, puertos reales, memoria, git y PRs. Todo sobre tmux:
las sesiones sobreviven al panel y se puede hacer attach desde cualquier
terminal.

Escrito en Go sin dependencias externas (solo la stdlib). Requiere tmux;
opcionales: docker (infraestructura del proyecto y databases por worktree),
notificaciones de escritorio y un sidecar de voz local (TTS).

## Filosofia

versecam viene con el 80% hecho: el modelo de trabajo (worktrees + agentes +
servicios sobre tmux), el panel y todo lo que se puede detectar solo. El 20%
que falta es lo que cambia de una maquina a otra y de un proyecto a otro, y
ESO se completa con tu propia IA, no con formularios ni con un instalador.

Por eso a lo largo de este README hay **prompts listos para pegarle a tu
agente**: uno para configurar tu proyecto ([Servicios](#servicios)) y otro
para portarlo a tu sistema ([macOS](#macos)). Un sistema pensado para IA,
terminado por IA.

Si completas una parte y sirve para todos (por ejemplo la capa de macOS), es
justo el tipo de aporte que este repo espera de vuelta.

## Plataformas

versecam es **Unix**. Todo el diseño descansa en tmux, en procesos y en
comandos del sistema.

- **Linux**: donde esta desarrollado y probado.
- **macOS**: el nucleo funciona igual (tmux, git, docker y el resto son los
  mismos), pero hay cuatro archivos con comandos que solo existen en Linux.
  Ver [macOS](#macos).
- **Windows**: via **WSL2 con WSLg**, con instalador. No hay version
  nativa: la arquitectura ES tmux y Windows no tiene equivalente. Ubuntu
  corre por dentro y la ventana se muestra nativa en el escritorio. Ver
  [Windows](#windows-wsl2).

## Herramientas

versecam no trae nada empaquetado: usa lo que ya tienes instalado y, si algo
falta, esa funcion simplemente no aparece. Nada revienta por una herramienta
ausente.

**Necesarias** (sin esto no arranca o no sirve de nada):

| Herramienta | Para que |
|---|---|
| `go` 1.23+ | compilar (solo al instalar) |
| `tmux` | el motor: cada agente, shell y servicio es una sesion tmux |
| `git` | worktrees, ramas, diffs y el arbol de cambios |
| un CLI de agente | `claude`, `kimi` o cualquiera que corra en una terminal |

**Recomendadas** (cada una habilita una parte del panel):

| Herramienta | Que habilita | Sin ella |
|---|---|---|
| `docker` + compose | infraestructura del proyecto: postgres, redis, rabbit, nats... con estado, logs y start/stop | no aparece el bloque de infraestructura ni el diagrama de dependencias |
| `gh` | PRs con checks en el panel de GitHub | solo ramas y commits locales |
| `ss` (iproute2) | el puerto REAL de cada servicio, cruzando procesos con sockets en LISTEN | las tarjetas no muestran puerto |
| `notify-send` (libnotify) | avisos de escritorio cuando un agente queda esperando | sin notificaciones |
| sidecar TTS local + `paplay`/`aplay`/`ffplay` | lectura por voz de las respuestas del agente | la voz queda apagada |
| `libgtk-3-dev` + `libwebkit2gtk-4.0-dev` | compilar la app de escritorio (solo Linux) | te queda el TUI y el modo web |
| `mysql` en un contenedor | chequeo de databases por worktree (`db_container`) | sin ese chequeo |

```bash
make install           # CLI (TUI + modo web) en ~/.local/bin/versecam
make desktop-install   # app de escritorio + lanzador de aplicaciones
```

## Datos sensibles

En el repo no vive NADA sensible, y esa es una regla del proyecto: lo que
identifica a tu maquina, a tu empresa o a tus cuentas se queda fuera, en
archivos que tu ya tienes.

| Archivo | Que guarda | Donde vive |
|---|---|---|
| `~/.config/versecam/config.json` | tus workspaces, rutas, `github_org`, JQL de Jira y `db_user`/`db_pass` | tu home, nunca el repo |
| el `remote_conf` del workspace | hosts de produccion y la RUTA de tu llave ssh (nunca la llave) | donde lo apuntes, fuera del repo |
| `~/.config/versecam/state.json` | perfil por worker, tickets asociados y proyectos recientes | tu home |
| `<proyecto>/.mcp.json` | credenciales de Jira (`ATLASSIAN_*`) | el repo de TU proyecto, ignorado por git |
| `<proyecto>/.env` | la configuracion de tus servicios | el repo de TU proyecto, ignorado por git |

Como los usa el panel, para que sepas exactamente que toca:

- Del `.mcp.json` **reutiliza** las credenciales que ya configuraste para el
  MCP de Jira de Claude Code, y las manda solo a la API de Atlassian. No las
  copia, no las guarda y no las muestra.
- De los `.env` lee **unicamente numeros de puerto**, para deducir que
  servicio se conecta con cual y dibujar el diagrama. Ningun valor de esos
  archivos se muestra en el panel ni sale de tu maquina.
- El unico dato sensible que tu escribes en la configuracion de versecam es
  `db_pass`, y vive en tu `~/.config`, no aqui.

Si agregas una integracion nueva, sigue la misma regla: credenciales por
variables de entorno o por un archivo del proyecto ya ignorado, jamas en el
codigo ni en el config del repo.

## Windows (WSL2)

Sin descargar nada ni tener git en Windows: abrir PowerShell y pegar

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/secamc93/versecam/v1.0.0/windows/install.ps1))) -Role pm
```

(sin `-Role pm` para un developer). Instala la version fija `v1.0.0`, no lo
ultimo de `main`: ver [SECURITY.md](SECURITY.md) para que instala, a que se
conecta y como verificarlo. O desde un checkout del repo:

```powershell
powershell -ExecutionPolicy Bypass -File windows\install.ps1            # developer
powershell -ExecutionPolicy Bypass -File windows\install.ps1 -Role pm   # PM / QA
```

Si falta WSL, lo instala con Ubuntu (como Administrador; despues reiniciar,
abrir Ubuntu una vez para crear el usuario y volver a correr el script).
Luego corre `windows/setup-wsl.sh` dentro de Ubuntu (tmux, git, Go, Google
Chrome para el navegador de los worktrees, `adb` de Google para el telefono
por Wi-Fi, compila e instala versecam y la app de escritorio) y crea el
acceso directo **Versecam** en el menu Inicio y el escritorio. `-Web` cambia
la app de escritorio por el panel web en el navegador de Windows.

Todo vive DENTRO de Ubuntu: los agentes (`claude`, etc.) se instalan ahi y
los repos se clonan en `~` de Ubuntu, no en `C:\` (en `/mnt/c` git y los
builds van muy lentos). Para actualizar, correr el script otra vez. Desde
una terminal de Ubuntu sirve tambien `bash windows/setup-wsl.sh [--role pm]`.

## Roles

`"role"` en `~/.config/versecam/config.json` dice quien usa este panel. La
primera vez que se abre la app sin ese campo, pregunta "¿para que vas a usar
versecam?" y lo guarda; despues se cambia con la etiqueta DEV/PM del header
o con "← rol" (`r`) en el selector de proyecto. El instalador con
`-Role pm` / `--role pm` lo deja escrito y la pregunta no sale.

| Rol | Para quien | Que cambia |
|---|---|---|
| `dev` (o sin campo) | quien desarrolla | nada: todo el panel |
| `pm` | quien revisa y prueba funcionalidades (PM, QA) sin modificar codigo ni levantar entornos locales | ver abajo |

Con `pm` la persona prueba contra los entornos desplegados usando worktrees,
varias conversaciones de IA y los navegadores de versecam (y Android: el
emulador o su telefono), todo manejado por SU IA:

- **Agente** (claude): recibe instrucciones de rol en el system prompt
  (probar y reportar en lenguaje de producto, no arreglar) y tiene
  bloqueados `Edit`, `Write`, `NotebookEdit`, `git push` y `gh`. Git local
  (ramas, worktrees) si.
- **MCP**: no ofrece `services`, `service_action`, `service_logs` ni
  `git_diff`.
- **Panel**: sin GitHub (`GH`, `Ctrl+G`) ni servicios (`SV`, `Ctrl+S`); la API
  tambien los rechaza. Jira si.

No es un limite de seguridad (es su maquina y su IA): es que el panel y la
IA no le ofrezcan lo que no va a usar. `VERSECAM_ROLE=pm` lo prueba sin
tocar el config.

## macOS

> No probado todavia: nadie lo ha corrido en un Mac. Lo que sigue es el mapa
> exacto de lo que falta, para que tu IA lo cierre en una sesion.

Requisitos: `brew install go tmux git gh docker` y las Command Line Tools de
Xcode (`xcode-select --install`), que la app de escritorio usa cgo.

El binario **compila tal cual** para macOS (verificado con
`GOOS=darwin go build ./...`), y funciona todo lo que pasa por tmux, git y
docker: workers, agentes, worktrees, servicios, infraestructura, diagrama,
explorador, Jira y PRs. Lo que falla en silencio son cuatro detecciones que
usan comandos que macOS no tiene:

| Archivo | Usa | Equivalente en macOS |
|---|---|---|
| `internal/ws/proc.go` | `/proc/<pid>/cwd` y `/stat` | `lsof -a -p <pid> -d cwd` y `ps -o ppid=,etime=` |
| `internal/ws/ports.go` | `ss -tlnp` | `lsof -iTCP -sTCP:LISTEN -P -n` |
| `internal/ws/notify.go` | `notify-send` | `osascript -e 'display notification'` |
| `internal/voice/speak.go` | `paplay` / `aplay` | `afplay` |

Ninguno rompe nada: sin adaptar, te quedas sin los puertos en las tarjetas,
sin detectar agentes que corren fuera de tmux, sin notificaciones y sin
sonido. El resto del panel funciona.

El `Makefile` tambien es de Linux en la parte de instalacion: crea un
`.desktop` y copia iconos a `hicolor`. En macOS la app de escritorio se
empaqueta como `.app` (lo mas corto es `wails build -tags desktop`).

Prompt para tu IA:

> Porta versecam a macOS. Es un proyecto Go sin dependencias externas y ya
> compila para darwin; lo que falta son cuatro archivos que ejecutan comandos
> que solo existen en Linux: `internal/ws/proc.go` (lee `/proc/<pid>/cwd` y
> `/proc/<pid>/stat` para el cwd, el proceso padre y el uptime),
> `internal/ws/ports.go` (`ss -tlnp` para los puertos en LISTEN y sus PIDs),
> `internal/ws/notify.go` (`notify-send`) y `internal/voice/speak.go`
> (`paplay`/`aplay`). Separa cada uno en `<archivo>_linux.go` y
> `<archivo>_darwin.go` con build tags, dejando la version de Linux intacta y
> escribiendo la de macOS con `lsof`, `ps`, `osascript` y `afplay`; manten las
> mismas firmas para no tocar quien las llama. Agrega al Makefile un target
> que empaquete la app de escritorio como `.app`. Verifica con
> `GOOS=darwin go build ./...`, y en el Mac comprueba que las tarjetas
> muestran puertos y que se detectan los agentes fuera de tmux.

## Estructura del codigo

```
main.go              arranque: flags y wiring de TUI o web
internal/execx/      ejecucion de comandos externos con timeout
internal/tmuxx/      wrappers de tmux + saneo del entorno global
internal/config/     workspaces, perfiles, manifiesto y estado persistente
internal/ws/         dominio: workers, servicios, agentes, git, jira, /proc
internal/voice/      cliente del sidecar de voz (TTS) y anuncios
internal/tui/        el panel de terminal (render, arbol, resaltado)
internal/webui/      API HTTP + SSE + proxy de voz del panel web
web/                 assets del panel web (embebidos en el binario)
```

Las reglas que mantienen esto modular, y que conviene respetar si lo
extiendes con tu IA:

- **Todo lo que habla con el sistema pasa por `internal/execx`** (comandos con
  timeout) o por `internal/tmuxx`. Ningun paquete lanza procesos por su
  cuenta, asi ninguna llamada puede colgar el render.
- **`internal/ws` es el dominio y no sabe de interfaz.** El TUI y la app de
  escritorio son dos frontends del MISMO paquete: si agregas una deteccion
  ahi, aparece en los dos.
- **Cero dependencias externas en el modulo raiz**: solo la stdlib. La app de
  escritorio vive en `desktop/` con su propio `go.mod` porque Wails si trae
  dependencias. Mantener esa frontera es lo que hace que el CLI compile en
  cualquier Unix sin instalar nada.
- **Lo que es de un sistema operativo, aparte.** Los comandos que solo existen
  en Linux estan concentrados en cuatro archivos (ver [macOS](#macos)); al
  portar, se separan con build tags y no se toca a quien los llama.
- **Nada se declara si se puede detectar.** La infraestructura sale de docker
  y de los compose; las dependencias del diagrama, de los puertos en la
  configuracion. Preferimos deducir y equivocarnos poco antes que pedirle al
  usuario otro archivo de configuracion.

## Configuracion global

`~/.config/versecam/config.json` declara perfiles de agente y workspaces:

```json
{
  "profiles": [
    { "name": "personal", "env": { "CLAUDE_CONFIG_DIR": "/home/tu-usuario/.claude-personal" } },
    { "name": "trabajo", "env": { "CLAUDE_CONFIG_DIR": "/home/tu-usuario/.claude-trabajo" } },
    { "name": "kimi", "cmd": "kimi" }
  ],
  "workspaces": [
    {
      "name": "mi-empresa",
      "root": "/home/tu-usuario/mi-empresa",
      "principal_dir": "principal",
      "workers_dir": "workers",
      "manifest": ".worktrees.json",
      "services_conf": ".services.conf",
      "github_org": "mi-org",
      "agent_prefix": "agent",
      "agent_profile": "trabajo"
    },
    {
      "name": "mi-proyecto",
      "root": "/home/tu-usuario/proyectos/mi-proyecto",
      "agent_prefix": "agent-mp",
      "agent_profile": "personal",
      "services_conf": "/home/tu-usuario/.config/versecam/services-mi-proyecto.conf"
    }
  ]
}
```

Todo es opcional menos `name` y `root`. Sin `manifest`, los worktrees del
workspace son los `git worktree` del repo; sin `services_conf` no hay
servicios; `agent_prefix` debe ser unico por workspace para que las sesiones
tmux no colisionen. Si el root mismo es un repo git, se lista como proyecto.
`db_container`/`db_user`/`db_pass` habilitan el chequeo de databases por
worktree contra un MySQL en docker.

`versecam` sin flags detecta el workspace por el directorio actual; fuera de
todo workspace configurado, usa el repo git donde estes parado (ad-hoc).

```bash
versecam                  # TUI, workspace segun cwd
versecam -ws mi-proyecto  # workspace explicito
versecam -web             # servidor web en http://127.0.0.1:9100
versecam -notify=false    # sin notificaciones de escritorio
```

## Perfiles de agente

El bloque `profiles` define con que se lanza cada agente: cuentas de Claude
(via `CLAUDE_CONFIG_DIR`) u otros CLIs (`cmd`). Cada workspace declara su
perfil por defecto con `agent_profile`; `:prof <nombre>` fija el perfil del
WORKER seleccionado (persistido en `state.json`: cada worktree puede usar una
cuenta distinta), `:prof` lista y `:prof -` borra el override. El trust de
folders de Claude es por perfil: usar el correcto evita el dialogo "do you
trust this folder".

## Emulador Android (AN)

En la app de escritorio el boton **AN** (o `Ctrl+Shift+Y`) acopla a la derecha
de la terminal (y del navegador, si esta acoplado) el emulador Android del
worktree: un `emulator -no-window -read-only` por worktree, que arranca al abrir
el panel y se apaga al cerrarlo o con «apagar» (y solo, tras 15 min sin uso).
Clic = toque, arrastrar = deslizar, rueda = scroll; con el foco en el panel el
teclado escribe en el dispositivo (`esc` lo suelta).

Requiere el SDK de Android (`~/Android/Sdk` o `ANDROID_HOME`: `emulator` y
`platform-tools/adb`), al menos un AVD y KVM. El AVD sale de `android_avd` en
el workspace (por defecto el primero de `~/.android/avd`, en orden alfabetico):

```json
{ "name": "mi-proyecto", "root": "/ruta", "android_avd": "Pixel_8_API_35" }
```

Los agentes lo manejan con las herramientas `android_*` del MCP de versecam
(`android_screenshot`, `android_ui_dump`, `android_tap`, `android_swipe`,
`android_type`, `android_key`, `android_open_url`, `android_install_apk`):
el mismo emulador que ve el usuario. Si la IA lo usa y estas mirando ese
worktree, el panel se abre solo.

### Telefono fisico (Wi-Fi o USB)

En vez del emulador, un worktree puede usar un telefono real. Lo hace la IA
con el MCP: `android_devices` (que ve adb), `android_pair` (una vez por
telefono: Ajustes > Opciones de desarrollador > Depuracion inalambrica >
Vincular con codigo; Android 11+), `android_connect` (lo conecta y lo ata al
worktree, apagando su emulador) y `android_disconnect` (vuelve al emulador).
Atado, el panel AN y todas las `android_*` usan el telefono.

Va por adb (`screencap` e `input`), no por el gRPC del emulador: un cuadro
cada ~0.5-1 s por Wi-Fi, el texto solo sin tildes ni eñes y sin rotar desde
el panel. Para abrir un servidor del computador se usa su IP en la red, no
`10.0.2.2`. Si el Wi-Fi se cae, el telefono sigue atado y versecam intenta
reconectarlo al usarlo. Prueba real (con un emulador haciendo de telefono):
`go test -tags emulator -run TestPhoneScreenReal ./internal/android/`.

## Servicios

Formato de `services_conf` (una linea por servicio):

```
nombre:::directorio-relativo:::comando:::descripcion
```

Si el workspace define `vel_bin` (un gestor propio), las acciones pasan por
el; si no, versecam gestiona las sesiones tmux directamente.

### Convencion de sesiones tmux

versecam nombra sus sesiones con un patron fijo, y ese patron es el contrato:
si un script del proyecto usa los MISMOS nombres, el panel adopta lo que
levanta como propio (puede pararlo y reiniciarlo); si usa otros, lo detecta
igual pero como `externo` y solo puede mirarlo.

| Que | Nombre de la sesion |
|---|---|
| Agente del worker | `<agent_prefix>-<worker>`, y `-2`, `-3`... para los siguientes |
| Shell del worker | `shell-<workspace>-<worker>` |
| Servicio | `<vel_prefix>-<servicio>` en el principal; `<vel_prefix>-<servicio>-<worker>` en un worktree |

`agent_prefix` y `vel_prefix` salen del workspace en `config.json` (por defecto
`agent` y `vel`), y `<servicio>` es el nombre de la primera columna del
`services_conf`.

**La regla para los scripts: una sesion por servicio, no una sesion con varias
ventanas.** Un `tmux new-session -s stack` con tres ventanas es comodo para
attachearse a mano, pero para el panel es una sola cosa opaca: no puede parar
el frontend sin matar el backend, ni mostrar los logs de cada uno por
separado. Tres sesiones con el nombre correcto le dan control fino y no le
quitan nada al script (`tmux attach -t fp-backend` sigue funcionando igual).

Prompt para tu IA, si tu proyecto ya tiene un script que levanta tmux:

> Adapta este script para que las sesiones de tmux que crea sigan la
> convencion de versecam: UNA sesion por servicio, nombrada
> `<prefijo>-<servicio>`, donde `<prefijo>` es el `vel_prefix` del workspace en
> `~/.config/versecam/config.json` y `<servicio>` es el nombre que ese servicio
> tiene en la primera columna del `services_conf`. Deja el prefijo
> configurable por variable de entorno con el valor actual como default, y
> soporta un sufijo opcional `-<worker>` para cuando se corra dentro de un
> worktree. Actualiza tambien los subcomandos que hoy asumen una sola sesion
> (stop, status, attach) para que operen sobre todas. No cambies los comandos
> ni los puertos de cada servicio.

### Corriendo se comprueba, no se supone

Un servicio no aparece encendido porque exista su sesion de tmux, sino porque
hay **evidencia** de que esta sirviendo:

- Si un proceso escucha un puerto y su directorio de trabajo esta dentro de la
  carpeta del servicio, ESE es el servicio, sin importar quien lo arranco: el
  panel, un script del proyecto o vos en otra terminal. Aparece marcado como
  `externo`, con su puerto real, y sus logs se leen del pane donde corre de
  verdad. Ese emparejamiento es por CARPETA, no por puerto: por eso dos
  worktrees del mismo repo no se confunden aunque cada uno escuche en un
  puerto distinto, y por eso no hay que declarar puertos en ningun lado.
- Si la sesion existe pero adentro solo esta la shell (el comando murio al
  arrancar, por ejemplo porque el puerto ya estaba ocupado), el servicio NO
  cuenta como corriendo: se marca `sesion vacia`, que ademas te dice que el
  arranque fallo.

Un servicio sin puertos (un worker de colas) no deja esa huella, asi que ahi
sigue valiendo su sesion. El panel solo puede detener lo que el mismo levanto:
lo que arranco un script se detiene donde se arranco.

### Infraestructura detectada sola

El panel de servicios (`Ctrl+S`) trae DOS bloques. Arriba los procesos de
desarrollo del `services_conf`; abajo la infraestructura del proyecto
(postgres, mysql, mongo, redis, rabbit, nats, kafka, elastic, minio,
localstack, mailpit...), que NO hay que declarar en ningun lado:

- Los contenedores que docker ya conoce se atribuyen al worker por la etiqueta
  `com.docker.compose.project.working_dir`, o sea la carpeta desde la que se
  levanto el compose. Cada worktree ve lo suyo. El `db_container` del
  workspace tambien cuenta, aunque no venga de un compose.
- Los servicios de infraestructura declarados en los `docker-compose*.yml` del
  repo que todavia no existen como contenedor salen como `sin crear`, y `s`
  los levanta (`docker compose up -d`, o `docker-compose` si esta app no tiene
  el plugin). Se ignoran los manifiestos de despliegue (`*aws*`, `*prod*`,
  `*staging*`, `*deploy*`, `*ci*`): no describen la maquina local.

Sobre cada uno funcionan las mismas teclas: `s` levanta, `x` apaga, `R`
reinicia y el panel derecho muestra `docker logs` en vivo.

### Logs de produccion por ssh

El panel puede seguir logs de OTRAS maquinas (produccion, staging) junto a los
locales. Se declaran en un archivo aparte, apuntado desde el workspace con
`remote_conf`, con el mismo formato de siempre:

```
nombre:::destino ssh:::comando remoto:::descripcion
```

```
api-prod:::-i ~/keys/prod.pem ubuntu@mi-servidor.example.com:::docker logs -f --tail 200 api:::API en produccion
worker-prod:::prod:::journalctl -fu worker:::Worker de colas (alias de ~/.ssh/config)
```

El segundo campo se le pasa **tal cual a ssh**, asi que ahi cabe lo que
necesites: una llave concreta (`-i ~/keys/prod.pem`), un puerto (`-p 2222`), un
bastion (`-J`) o, lo mas limpio, un alias de `~/.ssh/config` y ya. El tercero
se ejecuta ALLA: `docker logs -f`, `journalctl -fu`, `tail -f`, `kubectl logs
-f`, lo que use tu stack.

Por dentro no hay nada especial: una fuente remota **es un servicio mas**, con
su sesion de tmux (`<vel_prefix>-<nombre>`) corriendo el ssh. Por eso hereda
todo gratis — `s` conecta, `x` corta, `enter` la fija en el mosaico al lado de
tus logs locales, sobrevive a cerrar el panel y te podes attachear con tmux. En
la lista salen en su propio bloque, "produccion y remotos (ssh)", y solo en el
principal: produccion es una, no una por worktree.

Lo unico que hace falta es que **el ssh entre sin preguntar** (llave, no
contraseña). Si pide contraseña, la sesion se queda esperando en el prompt; al
ser tmux podes attachearte y escribirla, pero lo sano es la llave. versecam no
guarda ni copia nada: la ruta de tu llave vive en tu conf, fuera del repo.

Prompt para tu IA:

> Configura las fuentes de logs remotos de versecam para este proyecto. Crea un
> archivo con una linea por fuente en el formato
> `nombre:::destino ssh:::comando remoto:::descripcion`, y apuntalo desde mi
> workspace en `~/.config/versecam/config.json` con la clave `remote_conf`.
> Saca los hosts y la forma de leer logs de la infraestructura real del repo
> (terraform, ansible, docker-compose de deploy, workflows de despliegue,
> README de infra): si el servicio corre en docker usa
> `docker logs -f --tail 200 <contenedor>`, si es systemd `journalctl -fu
> <unidad>`, si es kubernetes `kubectl logs -f`. Prefiere alias de
> `~/.ssh/config` sobre rutas de llaves en claro. NO pongas llaves ni
> contraseñas en el archivo: solo la ruta a la llave.

### Mosaico de logs (`enter`)

`enter` fija el servicio seleccionado en un mosaico: cada uno queda en su
propio panel, con su nombre y estado en la cabecera y sus logs en vivo, y se
siguen refrescando todos a la vez. Otro `enter` lo suelta y `0` vacia el
mosaico. Las teclas de scroll (`J/K u f b`) actuan sobre el panel del servicio
seleccionado, que se marca con borde cian; en la lista, los que estan en el
mosaico llevan un `▣`.

El mosaico se guarda por proyecto y worker, asi que te vas a escribirle al
agente, vuelves con `Ctrl+S` y tus terminales siguen agrupadas igual. Tambien
sobrevive a cerrar la app.

### Vista de diagrama (`a`)

Dentro del mismo panel, `a` cambia entre la lista y un diagrama por capas:
aplicaciones arriba, servicios en medio, infraestructura abajo, con las
dependencias dibujadas entre las cajas. La seleccion es la misma (`j/k`,
`s`, `x`, `R` siguen funcionando sobre el nodo resaltado) y el estado se
refresca solo: las lineas animadas son dependencias donde los DOS extremos
estan corriendo.

Las dependencias tampoco se declaran. Salen de cruzar los puertos que menciona
la configuracion de cada servicio (`.env`, `.env.local`, `.env.development`,
`.env.example`) con los puertos que expone la infraestructura y con el puerto
que cada proceso anuncia en su descripcion del `services_conf` — asi un front
encuentra a su backend y el backend a su postgres. Entre contenedores se usa el
`depends_on` del compose. Solo se dibujan las relaciones que van hacia abajo en
la jerarquia: la configuracion se cita en los dos sentidos (el backend tambien
conoce la URL del front) y dibujarlo todo dejaria de leerse como jerarquia.

Lo que la deteccion NO puede adivinar es como se levanta TU codigo (que
comando, en que carpeta, con que puerto): eso es el `services_conf`. Si
compartes el framework, esta es la instruccion para que la IA de quien lo
instale termine la configuracion de su proyecto:

> Configura versecam para este proyecto. 1) Agrega el workspace a
> `~/.config/versecam/config.json` con `name`, `root` y, si aplica,
> `manifest`, `workers_dir`, `principal_dir`, `github_org`, `jira_jql`,
> `agent_prefix` y `vel_prefix` unicos para no chocar con otros proyectos.
> 2) Crea el `services_conf` con una linea por proceso de desarrollo en el
> formato `nombre:::directorio-relativo:::comando:::descripcion`, sacando los
> comandos reales del repo (scripts de package.json, Makefile, docker,
> README). 3) NO declares ahi bases de datos, colas ni caches: versecam
> detecta solo los contenedores del proyecto y los servicios de sus
> docker-compose. 4) Verifica que cada comando corre desde la raiz del repo y
> deja en la descripcion el puerto que expone.

## La vista principal

Split de tres zonas: lista de workers a la izquierda (ordenada por actividad
de IA mas reciente), la terminal del worker seleccionado al centro con
pestañas literales arriba (varios agentes y shells por worker), y el
explorador de archivos a la derecha cuando se abre con `d`.

- Cada agente del worker se lista con su animacion de progreso, su % de
  contexto (leido de la statusline de Claude, con fallback al transcript) y
  la tarea que esta trabajando, actualizandose en vivo.
- La tarjeta muestra la lista de tareas que el agente va tachando (`tareas
  4/7`, la que corre en cyan y las hechas tachadas). No se lee de la
  pantalla: sale del transcript de la sesion, asi que sigue ahi cuando el CLI
  ya la borro de su TUI y no se rompe cada vez que Claude cambia como la
  pinta. En las tarjetas que no estan seleccionadas se ve solo el contador y
  la tarea en curso. Cada claude se ata a SU conversacion por el directorio
  `/tmp/claude-<uid>/<proyecto>/<sesion>` que nace con el proceso, asi que dos
  claude sobre la misma raiz no se mezclan.
- Si el unico claude que usa tareas es uno **suelto** (abierto a mano en una
  terminal, fuera de tmux), la tarjeta muestra igual su lista marcada como
  `suelto` y aparece el chip `1 suelto`. Su pantalla no se puede pintar (no
  hay pane que capturar), pero al menos se ve en que anda.
- La tarjeta del worktree lista SUS terminales, una por viñeta y con la misma
  etiqueta que las pestañas (`IA 1`, `IA 2`, `sh 1`): punto verde el que esta
  trabajando, y resaltada la que estas mirando en ese momento. Se puede hacer
  clic en una para saltar directo a ella.
- Los servicios del worker viven en la barra superior con colores (verde
  corriendo con su puerto, gris apagado).
- Los agentes corriendo en terminales sueltas (fuera de tmux) se detectan por
  su cwd y se listan, aunque no se pueden adjuntar.
- `Tab` pasa el teclado a la pestaña activa (cursor real incluido) y `Ctrl+q`
  vuelve. Nada te saca del panel a pantalla completa.

## Explorador y visor (d)

Arbol del worktree con iconos, mostrando por defecto SOLO los archivos que
trae la rama (contra su merge-base con develop/main), en su estructura de
carpetas comprimida estilo editor; `a` alterna al arbol completo. `enter`
abre el visor integrado: resaltado de sintaxis propio, numeros de linea y
las lineas que trajo la rama con fondo verde solido, inline en el mismo
archivo.

## GitHub y despliegues (`Ctrl+G`)

El panel de GitHub muestra, para los repos del worker: el estado de cada uno
(rama, cambios sin commitear, commits sin pushear), sus PRs con el rollup de
checks, el arbol de versiones estilo git graph y, arriba del todo,
**los despliegues**.

Esa primera seccion responde lo que uno va a buscar a la pestaña de Actions:
la ULTIMA corrida de cada workflow, con como termino, en que rama, de que
commit (sha corto), por que evento se disparo y hace cuanto. Si el repo
publica releases, tambien sale el tag mas reciente.

Sale del `gh` que ya tienes autenticado, sin tokens aparte: se ejecuta dentro
de cada repo para que gh resuelva el remoto por su cuenta, asi que no hace
falta declarar `github_org` para esto y funciona aunque el repo en GitHub se
llame distinto que la carpeta. Como cada consulta sale a la red, se cachea 3
minutos; `r` fuerza el refresco.

## Universos paralelos (worktrees)

En workspaces sin manifiesto, `:wt <nombre>` crea un `git worktree` del
proyecto completo en `<root>-workers/<nombre>` con su propia rama: una copia
paralela capaz de correr todo el stack. Aparece como worker con sus agentes,
pestañas, servicios y explorador propios. Si el agente de una sesion se muda
a un worktree recien creado, la sesion pasa a pertenecerle sola.

## Voz local

`v` enciende la voz: al terminar cada turno, el panel lee en voz alta la
respuesta del agente usando un sidecar TTS local (HTTP `POST /tts` -> WAV,
por defecto en `:9111`, configurable con `VERSECAM_VOICE_URL`) y reproduce
con paplay/aplay/ffplay (en macOS, `afplay`: ver [macOS](#macos)). Nada sale a
internet.

## Atajos

`?` dentro del panel muestra la ayuda completa con scroll. Resumen: `j/k`
mover, `h/l` pestañas, `Tab` escribir al agente, `s` otro agente, `n` otro
shell, `d` explorador, `z` zoom, `x x` detener, `enter` detalle de servicios,
`:` comandos (`:start <prompt>`, `:send <texto>`, `:prof`, `:wt`, `:stopall!`,
`:help`), `q` salir. Dentro de un attach de tmux: `Ctrl+b d` vuelve.

## Notificaciones

Con notify-send, el panel avisa cuando un agente queda esperando
instrucciones o su sesion muere, con cooldown de 1 minuto por worker.
`-notify=false` lo apaga. En macOS el equivalente es `osascript`; ver
[macOS](#macos).

## Jira

El panel consulta la API REST de Atlassian directo (nada de intermediarios)
con las MISMAS credenciales que el MCP de Jira de Claude Code: las lee del
`.mcp.json` del workspace (o la ruta de `mcp_conf` en config.json). Si ya
usas el MCP, no configuras nada extra. Si no:

1. Genera tu token en https://id.atlassian.com/manage-profile/security/api-tokens
2. Declaralo en el `.mcp.json` de la raiz del workspace (NO lo commitees):

```json
{
  "mcpServers": {
    "jira": {
      "env": {
        "ATLASSIAN_SITE_NAME": "tu-sitio",
        "ATLASSIAN_USER_EMAIL": "tu@correo.com",
        "ATLASSIAN_API_TOKEN": "tu-token"
      }
    }
  }
}
```

El JQL por defecto trae tus tickets asignados sin cerrar; se personaliza por
workspace con `jira_jql` en config.json. En la app de escritorio, `Ctrl+T`
abre el tablero por fases; en el panel web, el boton Jira.

## App de escritorio

`make desktop-install` compila la app Wails (`versecam-desktop`), la instala
en `~/.local/bin` y crea el lanzador de aplicaciones. En Linux requiere
`libgtk-3-dev` y `libwebkit2gtk-4.0-dev`; en macOS, las Command Line Tools de
Xcode y empaquetarla como `.app` (ver [macOS](#macos)). Es la replica del TUI
con mejores herramientas de diseño: tarjetas animadas, terminal cruda con
pestañas, explorador flotante (`Ctrl+D`), Jira (`Ctrl+T`) y voz (`Ctrl+V` /
`Ctrl+Shift+V`), todo por teclado.

La ventana no depende de ninguna terminal: al arrancar se re-lanza en su
propia sesion (`setsid`), asi que la shell que la abrio queda libre y cerrarla
no mata la app. Los logs se van a `~/.config/versecam/desktop.log`;
`VERSECAM_FOREGROUND=1` deja el proceso pegado a la terminal para verlos en
vivo.

Al abrirla desde el buscador de aplicaciones no hay directorio actual del que
deducir el proyecto, asi que la primera pantalla es el selector: recientes
(los ultimos 5, guardados en `state.json`), los workspaces del config.json y
un "abrir otra carpeta..." para cualquier repo suelto. `Ctrl+P` lo reabre para
cambiar de proyecto sin cerrar la app. Lanzada desde una terminal (o con
`VERSECAM_WS=nombre`) sigue abriendo el proyecto del cwd, sin preguntar.
