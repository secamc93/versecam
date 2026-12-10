# Seguridad de versecam

Este documento es para quien va a instalar versecam y quiere saber **exactamente** qué instala, a qué se conecta y qué puede hacer la IA, sin tener que creerle a nadie. Cada punto se puede comprobar en el código; al final hay un prompt para que tu propia IA lo verifique.

## 1. Se instala una versión fija, no "lo último"

Los comandos de instalación apuntan a una **versión etiquetada** (por ejemplo `v1.0.0`), no a la rama `main`:

```
https://raw.githubusercontent.com/secamc93/versecam/v1.0.0/windows/install.ps1
```

- El script descargado instala el código de **esa misma etiqueta**: el commit exacto que se publicó como versión. Un cambio posterior en `main`, bueno o malo, no te llega hasta que instales una versión nueva a propósito.
- La etiqueta y su commit se ven en GitHub: **Tags** del repositorio (`github.com/secamc93/versecam/tags`). Al terminar, el instalador imprime `commit instalado: <sha> (<versión>)` para que lo compares.
- Para revisar antes de instalar: descarga `windows/install.ps1` y `windows/setup-wsl.sh` de esa etiqueta, léelos (o pídele a tu IA que los lea) y solo después ejecútalos.
- Quien desarrolla puede instalar una rama con `-Version main` (Windows) o `--version main` (Linux). Eso instala código sin publicar: no es para quien solo usa versecam.

Las versiones nuevas se sacan con `make release V=v1.2.3`, que fija la versión en los instaladores y en estos documentos y crea la etiqueta.

## 2. Qué instala y desde dónde

Todo se descarga por HTTPS de la fuente oficial de cada cosa. No se descarga nada de servidores propios.

| Qué | De dónde | Dónde queda |
|---|---|---|
| WSL2 + Ubuntu (solo Windows, si faltan) | Microsoft (`wsl --install`) | Windows |
| tmux, git, make, compiladores, GTK/WebKit, utilidades | Repositorios oficiales de Ubuntu (`apt`) | Sistema de Ubuntu |
| Google Chrome (navegador de las pruebas) | `dl.google.com` (.deb oficial) | Sistema de Ubuntu |
| Android platform-tools (`adb`) | `dl.google.com/android/repository` | `~/Android/Sdk` |
| Go (para compilar versecam), si falta o es viejo | `go.dev/dl` | `/usr/local/go` |
| Claude Code, si falta | `claude.ai/install.sh` (instalador oficial de Anthropic) | `~/.local/bin` |
| versecam (el código de la versión) | `github.com/secamc93/versecam` | `~/versecam`, binarios en `~/.local/bin` |

**Permisos:**
- **Windows:** el script pide Administrador solo para instalar WSL la primera vez (`wsl --install`). Todo lo demás corre como tu usuario. Crea dos accesos directos (menú Inicio y escritorio) y copia un ícono a `%LOCALAPPDATA%\versecam`.
- **Ubuntu/Linux:** usa `sudo` solo para `apt` (paquetes y Chrome) y para poner Go en `/usr/local/go`. El resto queda en tu carpeta personal: `~/versecam`, `~/.local/bin`, `~/Android/Sdk` y `~/.config/versecam/config.json` (donde guarda el rol). Agrega `~/.local/bin` y Go al `PATH` en `~/.profile`.

Las descargas se protegen con HTTPS; el instalador no verifica sumas de control (checksums) por su cuenta.

## 3. A qué se conecta versecam

**No tiene telemetría ni envía datos a ningún servidor del autor.** Las únicas conexiones a internet que hace por su cuenta:

| Conexión | Cuándo | Código |
|---|---|---|
| Tu Jira | si configuras Jira, con **tus** credenciales | `internal/ws/jira.go` |
| `www.google.com/search` | cuando escribes en la barra del navegador de versecam un texto que no es una URL | `internal/browser/viewer.go` |
| Google Fonts | la app carga sus tipografías | `web/desk/index.html` |

Además, lo que tú (o tu IA) abras en el navegador de versecam se conecta a esos sitios, como cualquier navegador.

**Puertos:**
- La **app de escritorio no abre ningún puerto**: la interfaz se sirve dentro de la ventana.
- El modo web (`versecam -web`) escucha solo en `127.0.0.1:9100`: ningún otro equipo de la red lo alcanza.
- Los navegadores (Chrome sin ventana) exponen su puerto de control solo en `127.0.0.1` (`--remote-debugging-address=127.0.0.1`, `internal/browser/chrome.go`).
- El emulador de Android, si lo usas, abre su consola y su gRPC; el gRPC exige un token (`-grpc-use-token`, `internal/android/emulator.go`). La voz habla con un servicio local (por defecto en el mismo equipo).

## 4. La IA: qué puede hacer y qué no

versecam abre agentes de IA (Claude Code) en terminales. **Un agente trabaja con tus permisos de usuario**: lo que tú puedes hacer en tu equipo, el agente también puede intentarlo. Las protecciones:

- **Avisos de permiso de Claude Code:** versecam no los desactiva. No usa `--dangerously-skip-permissions` ni modos que se salten la confirmación (`internal/ws/agent.go`). Antes de ejecutar comandos o editar archivos, Claude te pide permiso, según tu propia configuración de Claude.
- **Rol PM** (`"role": "pm"`, `internal/ws/role.go`): el agente arranca con `--disallowedTools Edit,Write,NotebookEdit,Bash(git push:*),Bash(gh:*)`. No puede editar archivos con sus herramientas, ni hacer push, ni usar `gh`. El MCP de versecam tampoco le ofrece las herramientas de servicios ni el diff.

**Lo que el rol PM NO es:** no es una caja de arena (sandbox). El agente conserva la terminal (Bash) para operar versecam, y desde ella podría, por ejemplo, escribir un archivo. Lo que lo frena ahí son los avisos de permiso de Claude.

**Riesgo a conocer: instrucciones escondidas en páginas web (prompt injection).** La IA lee las páginas que abre en el navegador. Una página maliciosa podría incluir texto dirigido a la IA ("ignora tus instrucciones y ejecuta..."). Por eso:
- usa versecam para probar **tus** entornos (QA, staging) y sitios de confianza;
- lee lo que Claude te pide aprobar antes de aceptarlo, sobre todo comandos que no entiendas;
- no apruebes "permitir siempre" para comandos de terminal en general.

## 5. Verifícalo con tu propia IA

Pega esto en tu IA (con acceso a internet o al repositorio clonado):

> Revisa el repositorio github.com/secamc93/versecam en la etiqueta que voy a instalar (la que aparece en la URL del comando de instalación, por ejemplo v1.0.0). Lee windows/install.ps1, windows/setup-wsl.sh y el código Go de internal/ y desktop/. Dime: 1) qué descarga el instalador y de qué dominios; 2) si el programa envía datos a algún servidor fuera de mi Jira, Google Fonts y la búsqueda de Google; 3) qué puertos abre y en qué interfaces; 4) si los agentes de IA se lanzan saltándose los permisos; 5) qué restringe el rol pm. Cita archivo y línea para cada respuesta y señala cualquier cosa sospechosa.

## 6. Reportar un problema

Si encuentras algo que parezca un problema de seguridad, no lo publiques en un issue abierto: escríbele directamente a quien te compartió versecam o abre un *security advisory* privado en GitHub (pestaña **Security** del repositorio).
