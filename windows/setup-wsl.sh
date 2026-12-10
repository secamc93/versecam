#!/usr/bin/env bash
# setup-wsl.sh: instala versecam dentro de WSL2 (Ubuntu/Debian). Lo llama
# windows/install.ps1, pero tambien sirve a mano desde la terminal de Ubuntu:
#
#   bash windows/setup-wsl.sh                 # clona/actualiza desde GitHub
#   bash windows/setup-wsl.sh --src /mnt/c/... # usa una copia local del repo
#   bash windows/setup-wsl.sh --role pm        # perfil de pruebas (ver abajo)
#
# --role pm deja "role": "pm" en ~/.config/versecam/config.json: quien revisa
# y prueba (PM/QA) sin modificar codigo ni levantar entornos locales. Ver
# internal/config/role.go.
#
# Deja: dependencias de apt, Go >= el de go.mod, el repo en ~/versecam y los
# binarios versecam y versecam-desktop en ~/.local/bin (make install y
# make desktop-install). La ventana de escritorio se ve en Windows por WSLg.
set -euo pipefail

# Todo va en main: con "curl ... | bash" bash lee el script de stdin a medida
# que lo ejecuta, y un comando que lea stdin se comeria el resto. Una funcion
# se lee completa antes de correr.
main() {

REPO="https://github.com/secamc93/versecam.git"
# VERSION: la version etiquetada que instala este script (ver SECURITY.md).
# Se instala siempre una version fija, no lo ultimo de main: quien instala
# recibe exactamente lo que se reviso. make release la sube.
VERSION="v1.0.0"
REF="$VERSION"
SRC=""
DEST="$HOME/versecam"
DESKTOP=1
ROLE=""

while [ $# -gt 0 ]; do
	case "$1" in
	--src) SRC="$2"; shift 2 ;;
	--repo) REPO="$2"; shift 2 ;;
	--version | --ref | --branch) REF="$2"; shift 2 ;; # una etiqueta o una rama
	--dest) DEST="$2"; shift 2 ;;
	--no-desktop) DESKTOP=0; shift ;;
	--role) ROLE="$2"; shift 2 ;;
	-h | --help) echo "uso: setup-wsl.sh [--role pm] [--version $VERSION] [--src DIR] [--no-desktop]"; exit 0 ;;
	*) echo "argumento desconocido: $1" >&2; exit 2 ;;
	esac
done

say() { printf '\n\033[1;36m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m!! %s\033[0m\n' "$*" >&2; }

if [ -z "${WSL_DISTRO_NAME:-}" ]; then
	warn "no parece WSL (falta WSL_DISTRO_NAME); sigo igual"
fi
if ! command -v apt-get >/dev/null; then
	echo "este script es para Ubuntu/Debian (apt-get)" >&2
	exit 1
fi

# --- dependencias del sistema ----------------------------------------------
say "Dependencias de apt (pide tu clave de Ubuntu)"
sudo apt-get update -y
pkgs=(tmux git make curl ca-certificates tar unzip python3 build-essential pkg-config
	wl-clipboard xclip libnotify-bin pulseaudio-utils fonts-noto-color-emoji)
if [ "$DESKTOP" = 1 ]; then
	pkgs+=(libgtk-3-dev)
	# Ubuntu 24.04 ya no trae webkit2gtk 4.0; el Makefile detecta la 4.1 y
	# compila con el tag webkit2_41 de Wails.
	if apt-cache show libwebkit2gtk-4.0-dev >/dev/null 2>&1; then
		pkgs+=(libwebkit2gtk-4.0-dev)
	else
		pkgs+=(libwebkit2gtk-4.1-dev)
	fi
fi
sudo DEBIAN_FRONTEND=noninteractive apt-get install -y "${pkgs[@]}"

# --- navegador --------------------------------------------------------------
# El navegador de cada worktree (seccion BR y herramientas de navegador de la
# IA) es un Chrome headless. El chromium de Ubuntu es un snap, que en WSL no
# arranca: se instala el .deb de Google.
if ! command -v google-chrome >/dev/null && ! command -v google-chrome-stable >/dev/null; then
	if [ "$(dpkg --print-architecture)" = amd64 ]; then
		say "Google Chrome (navegador de los worktrees)"
		curl -fsSL https://dl.google.com/linux/direct/google-chrome-stable_current_amd64.deb -o /tmp/chrome.deb
		sudo DEBIAN_FRONTEND=noninteractive apt-get install -y /tmp/chrome.deb
		rm -f /tmp/chrome.deb
	else
		warn "Chrome no tiene .deb para $(dpkg --print-architecture): instala chromium a mano para la seccion BR"
	fi
fi

# --- adb ----------------------------------------------------------------------
# platform-tools de Google en ~/Android/Sdk (donde lo busca versecam): el adb
# de apt es viejo y no trae "adb pair" (telefono por Wi-Fi).
SDK="${ANDROID_HOME:-$HOME/Android/Sdk}"
if [ ! -x "$SDK/platform-tools/adb" ]; then
	say "Android platform-tools (adb) en $SDK"
	mkdir -p "$SDK"
	curl -fsSL https://dl.google.com/android/repository/platform-tools-latest-linux.zip -o /tmp/pt.zip
	unzip -qo /tmp/pt.zip -d "$SDK"
	rm -f /tmp/pt.zip
fi

# --- codigo fuente ----------------------------------------------------------
# Un repo en /mnt/c pertenece a otro uid: sin safe.directory git se niega.
g() { git -c safe.directory='*' "$@"; }

say "Codigo en $DEST ($REF)"
if [ -n "$SRC" ] && [ -d "$SRC/.git" ]; then
	# Checkout local (el repo descargado en Windows): se instala el commit
	# que tiene ese checkout. Clonar (y no copiar) trae los archivos con LF
	# aunque Windows los tenga con CRLF.
	sha=$(g -C "$SRC" rev-parse HEAD)
	if [ ! -d "$DEST/.git" ]; then
		g clone -q "$SRC" "$DEST"
		g -C "$DEST" remote set-url origin "$REPO"
	fi
	g -C "$DEST" fetch -q --tags "$SRC" '+refs/heads/*:refs/remotes/local/*'
	g -C "$DEST" checkout -q "$sha"
elif [ -n "$SRC" ]; then
	# Copia suelta (zip descargado): copiar y quitar los CR de Windows.
	mkdir -p "$DEST"
	cp -a "$SRC/." "$DEST/"
	find "$DEST" -type f \( -name '*.go' -o -name '*.sh' -o -name 'Makefile' \
		-o -name '*.mod' -o -name '*.sum' -o -name '*.js' -o -name '*.html' \
		-o -name '*.css' -o -name '*.json' -o -name '*.md' \) \
		-exec sed -i 's/\r$//' {} +
else
	[ -d "$DEST/.git" ] || g clone -q "$REPO" "$DEST"
	g -C "$DEST" fetch -q --tags --force origin
	if g -C "$DEST" show-ref -q --verify "refs/tags/$REF"; then
		# Etiqueta: queda en ese commit exacto (detached), sin seguir a main.
		g -C "$DEST" checkout -q "refs/tags/$REF"
	elif g -C "$DEST" show-ref -q --verify "refs/remotes/origin/$REF"; then
		g -C "$DEST" checkout -q -B "$REF" "origin/$REF"
	else
		echo "no existe la version ni la rama $REF en $REPO" >&2
		exit 1
	fi
fi
echo "commit instalado: $(g -C "$DEST" rev-parse --short HEAD) ($(g -C "$DEST" describe --tags --always 2>/dev/null))"

# --- Go ---------------------------------------------------------------------
need_go=$(sed -n 's/^go \([0-9.]*\).*/\1/p' "$DEST/go.mod" | head -1)
export PATH="/usr/local/go/bin:$HOME/go/bin:$PATH"
have_go=$(go env GOVERSION 2>/dev/null | sed 's/^go//' || true)
if [ -z "$have_go" ] || [ "$(printf '%s\n%s\n' "$need_go" "$have_go" | sort -V | head -1)" != "$need_go" ]; then
	case "$(uname -m)" in
	x86_64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) echo "arquitectura no soportada: $(uname -m)" >&2; exit 1 ;;
	esac
	ver=$(curl -fsSL 'https://go.dev/dl/?mode=json' | grep -o '"version": *"go[0-9.]*"' | head -1 | grep -o 'go[0-9.]*')
	say "Instalando $ver en /usr/local/go (hay: ${have_go:-ninguno}, pide >= $need_go)"
	curl -fsSL "https://go.dev/dl/$ver.linux-$arch.tar.gz" -o /tmp/go.tgz
	sudo rm -rf /usr/local/go
	sudo tar -C /usr/local -xzf /tmp/go.tgz
	rm -f /tmp/go.tgz
fi
if ! grep -q '/usr/local/go/bin' "$HOME/.profile" 2>/dev/null; then
	printf '\n# Go (versecam)\nexport PATH="/usr/local/go/bin:$HOME/go/bin:$PATH"\n' >>"$HOME/.profile"
fi
go version

# --- compilar e instalar ----------------------------------------------------
say "Compilando versecam"
mkdir -p "$HOME/.local/bin"
make -C "$DEST" install
if [ "$DESKTOP" = 1 ]; then
	say "Compilando la app de escritorio (tarda la primera vez)"
	make -C "$DEST" desktop-install
fi
if ! grep -q '.local/bin' "$HOME/.profile" 2>/dev/null; then
	printf '\nexport PATH="$HOME/.local/bin:$PATH"\n' >>"$HOME/.profile"
fi

# --- rol ----------------------------------------------------------------------
if [ -n "$ROLE" ]; then
	cfg="$HOME/.config/versecam/config.json"
	mkdir -p "$(dirname "$cfg")"
	say "Rol $ROLE en $cfg"
	python3 - "$cfg" "$ROLE" <<'PY'
import json, os, sys
path, role = sys.argv[1], sys.argv[2]
cfg = {}
if os.path.exists(path):
    with open(path) as f:
        cfg = json.load(f)
cfg.setdefault("workspaces", [])
if role in ("", "dev"):
    cfg.pop("role", None)
else:
    cfg["role"] = role
with open(path, "w") as f:
    json.dump(cfg, f, indent=2, ensure_ascii=False)
    f.write("\n")
PY
fi

# --- resumen ----------------------------------------------------------------
say "Listo"
echo "  panel:      ~/.local/bin/versecam   (TUI; 'versecam -web' para el panel web)"
[ "$DESKTOP" = 1 ] && echo "  escritorio: ~/.local/bin/versecam-desktop (ventana via WSLg)"
# Sin claude no hay IA que maneje versecam: se instala con el instalador
# oficial (queda en ~/.local/bin). El login se hace al abrirlo la primera vez.
if ! command -v claude >/dev/null 2>&1 && [ ! -x "$HOME/.local/bin/claude" ]; then
	say "Claude Code (la IA que maneja versecam)"
	curl -fsSL https://claude.ai/install.sh | bash || warn "no se pudo instalar Claude Code; hazlo a mano: curl -fsSL https://claude.ai/install.sh | bash"
fi
export PATH="$HOME/.local/bin:$PATH"
missing=()
tools=(claude codex gh docker)
[ "$ROLE" = pm ] && tools=(claude) # el pm no usa gh ni levanta servicios
for a in "${tools[@]}"; do
	command -v "$a" >/dev/null 2>&1 || missing+=("$a")
done
if [ ${#missing[@]} -gt 0 ]; then
	warn "no estan dentro de WSL: ${missing[*]}"
	echo "   Los agentes corren DENTRO de Ubuntu, no en Windows: instalalos aqui."
	echo "   Ej. claude: curl -fsSL https://claude.ai/install.sh | bash"
fi
}

main "$@"
