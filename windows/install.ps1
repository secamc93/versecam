# install.ps1: instala versecam en Windows via WSL2.
#
# versecam es tmux por dentro y tmux no existe en Windows, asi que corre en
# Ubuntu (WSL2) y la ventana se muestra nativa en el escritorio con WSLg.
# Este script:
#   1. instala WSL2 y Ubuntu si faltan (eso pide admin y reiniciar);
#   2. corre windows/setup-wsl.sh dentro de Ubuntu (apt, Go, compilar);
#   3. crea accesos directos "Versecam" en el menu Inicio y el escritorio.
#
# Uso, sin descargar nada (PowerShell):
#   & ([scriptblock]::Create((irm https://raw.githubusercontent.com/secamc93/versecam/v1.0.0/windows/install.ps1))) -Role pm
# o desde un checkout del repo:
#   powershell -ExecutionPolicy Bypass -File windows\install.ps1
# Opciones:
#   -Distro Ubuntu-24.04   distro de WSL a usar (default: Ubuntu)
#   -Web                   acceso directo al panel web en el navegador en vez
#                          de la app de escritorio (no compila la app Wails)
#   -Role pm               perfil de pruebas (PM/QA): revisa y prueba con su
#                          IA, sin modificar codigo ni levantar entornos
#                          locales (ver internal/config/role.go)
#   -Version v1.0.0        version (etiqueta) a instalar; por defecto la de
#                          este script. Una rama (main) instala lo ultimo,
#                          sin revisar: solo para quien desarrolla.
#   -NoShortcuts           no crear accesos directos

[CmdletBinding()]
param(
    [string]$Distro = "Ubuntu",
    # Version fija que instala este script (ver SECURITY.md); make release la sube.
    [Alias("Branch")]
    [string]$Version = "v1.0.0",
    [string]$Repo = "https://github.com/secamc93/versecam.git",
    [ValidateSet("", "dev", "pm")]
    [string]$Role = "",
    [switch]$Web,
    [switch]$NoShortcuts
)

$ErrorActionPreference = "Stop"
$RawBase = "https://raw.githubusercontent.com/secamc93/versecam/$Version"

function Say($msg) { Write-Host "`n==> $msg" -ForegroundColor Cyan }
function Fail($msg) { Write-Host "`n!! $msg" -ForegroundColor Red; exit 1 }

# wsl.exe escribe UTF-16: sin esto la salida llega con NULs entre letras.
function Invoke-WslText([string[]]$WslArgs) {
    $prev = [Console]::OutputEncoding
    try {
        [Console]::OutputEncoding = [System.Text.Encoding]::Unicode
        $out = & wsl.exe @WslArgs 2>$null
        return (($out | Out-String) -replace "`0", "")
    } finally {
        [Console]::OutputEncoding = $prev
    }
}

function Test-Admin {
    $id = [Security.Principal.WindowsIdentity]::GetCurrent()
    (New-Object Security.Principal.WindowsPrincipal $id).IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)
}

# --- 1. WSL2 y la distro -----------------------------------------------------
Say "versecam $Version"
Say "Revisando WSL"
if (-not (Get-Command wsl.exe -ErrorAction SilentlyContinue)) {
    Fail "Este Windows no tiene WSL. Necesitas Windows 10 2004+ o Windows 11."
}

& wsl.exe --status *> $null
$wslReady = ($LASTEXITCODE -eq 0)
$distros = @()
if ($wslReady) {
    $distros = (Invoke-WslText @("--list", "--quiet")) -split "`r?`n" |
        ForEach-Object { $_.Trim() } | Where-Object { $_ }
}

if (-not $wslReady -or -not ($distros -contains $Distro)) {
    if (-not $wslReady -and -not (Test-Admin)) {
        Fail "Falta instalar WSL. Abre PowerShell como Administrador y vuelve a correr este script."
    }
    Say "Instalando WSL2 con $Distro"
    & wsl.exe --install -d $Distro
    Write-Host ""
    Write-Host "Siguiente paso:" -ForegroundColor Yellow
    Write-Host "  1. Si Windows lo pide, reinicia."
    Write-Host "  2. Abre '$Distro' desde el menu Inicio y crea tu usuario y clave de Linux."
    Write-Host "  3. Vuelve a correr este script (ya sin Administrador)."
    exit 0
}

# WSL1 no tiene WSLg ni el kernel que tmux y docker esperan.
$verbose = Invoke-WslText @("--list", "--verbose")
$line = ($verbose -split "`r?`n") | Where-Object { $_ -match "^\s*\*?\s*$([regex]::Escape($Distro))\s" } | Select-Object -First 1
if ($line -and $line.Trim().EndsWith("1")) {
    Say "Pasando $Distro a WSL2"
    & wsl.exe --set-version $Distro 2
    if ($LASTEXITCODE -ne 0) { Fail "No se pudo pasar $Distro a WSL2." }
}

# --- 2. instalar dentro de Ubuntu --------------------------------------------
# Corrido desde internet (irm | scriptblock) no hay carpeta propia: el
# codigo sale de GitHub y el icono tambien.
$repoRoot = if ($PSScriptRoot) { Split-Path -Parent $PSScriptRoot } else { "" }
$setupArgs = "--version '$Version' --repo '$Repo'"
if ($Web) { $setupArgs += " --no-desktop" }
if ($Role) { $setupArgs += " --role '$Role'" }

if ($repoRoot -and (Test-Path (Join-Path $repoRoot "go.mod"))) {
    # Script corriendo desde un checkout del repo: instalar ESA copia.
    $winPath = $repoRoot -replace '\\', '/'
    $wslSrc = (Invoke-WslText @("-d", $Distro, "--", "wslpath", "-a", $winPath)).Trim()
    if (-not $wslSrc) { Fail "No se pudo traducir $repoRoot a una ruta de WSL." }
    $setupArgs += " --src '$wslSrc'"
    # El sed quita los CR por si git en Windows convirtio el script a CRLF.
    $cmd = "sed 's/\r`$//' '$wslSrc/windows/setup-wsl.sh' | bash -s -- $setupArgs"
} else {
    # Script descargado suelto: el instalador de Ubuntu sale de GitHub.
    $cmd = "curl -fsSL '$RawBase/windows/setup-wsl.sh' | bash -s -- $setupArgs"
}

Say "Instalando versecam dentro de $Distro (te pedira tu clave de Linux)"
& wsl.exe -d $Distro --cd "~" -- bash -lc $cmd
if ($LASTEXITCODE -ne 0) { Fail "La instalacion dentro de WSL fallo (ver arriba)." }

if ($NoShortcuts) { Say "Listo (sin accesos directos)"; exit 0 }

# --- 3. accesos directos ----------------------------------------------------
Say "Creando accesos directos"
$appDir = Join-Path $env:LOCALAPPDATA "versecam"
New-Item -ItemType Directory -Force -Path $appDir | Out-Null
$icon = Join-Path $appDir "versecam.ico"
$localIcon = if ($repoRoot) { Join-Path $repoRoot "assets\versecam.ico" } else { "" }
if ($localIcon -and (Test-Path $localIcon)) {
    Copy-Item $localIcon $icon -Force
} else {
    try { Invoke-WebRequest "$RawBase/assets/versecam.ico" -OutFile $icon -UseBasicParsing } catch { $icon = $null }
}

$log = '~/.config/versecam/desktop.log'
if ($Web) {
    # El servidor web vive mientras su wsl.exe (oculto) siga abierto.
    $launcher = Join-Path $appDir "versecam-web.ps1"
    @"
Start-Process wsl.exe -WindowStyle Hidden -ArgumentList '-d','$Distro','--cd','~','--','bash','-lc','versecam -web'
Start-Sleep -Seconds 2
Start-Process 'http://127.0.0.1:9100'
"@ | Set-Content -Path $launcher -Encoding UTF8
    $target = "powershell.exe"
    $arguments = "-NoProfile -WindowStyle Hidden -ExecutionPolicy Bypass -File `"$launcher`""
    $style = 7
} else {
    # FOREGROUND: que la app no se re-lance con setsid; si el proceso que
    # lanzo WSL termina, WSL puede llevarse a los hijos desprendidos.
    $inner = "mkdir -p ~/.config/versecam; VERSECAM_FOREGROUND=1 exec ~/.local/bin/versecam-desktop > $log 2>&1"
    $wslg = @("$env:ProgramFiles\WSL\wslg.exe", "$env:SystemRoot\System32\wslg.exe") |
        Where-Object { Test-Path $_ } | Select-Object -First 1
    if ($wslg) {
        $target = $wslg; $style = 1   # wslg.exe no abre consola
    } else {
        $target = (Get-Command wsl.exe).Source; $style = 7   # consola minimizada
    }
    $arguments = "-d $Distro --cd ~ -- bash -lc `"$inner`""
}

$shell = New-Object -ComObject WScript.Shell
foreach ($dir in @([Environment]::GetFolderPath("Programs"), [Environment]::GetFolderPath("Desktop"))) {
    $lnk = $shell.CreateShortcut((Join-Path $dir "Versecam.lnk"))
    $lnk.TargetPath = $target
    $lnk.Arguments = $arguments
    $lnk.WindowStyle = $style
    $lnk.Description = "Panel de agentes versecam (WSL2)"
    if ($icon) { $lnk.IconLocation = $icon }
    $lnk.Save()
}

Say "Listo"
Write-Host "  Abre 'Versecam' desde el menu Inicio o el escritorio."
Write-Host "  Los agentes (claude, codex...) y tus repos viven DENTRO de ${Distro}:"
Write-Host "  clona los proyectos en ~ de Ubuntu, no en C:\ (en /mnt/c todo va lento)."
if (-not $Web) { Write-Host "  Log de la app: \\wsl$\$Distro\home\<usuario>\.config\versecam\desktop.log" }
