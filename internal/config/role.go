package config

// Roles de versecam. El rol es de la maquina (config.json, "role"), no del
// workspace: dice quien usa este panel.
//
//   - dev (o vacio): todo. Es el comportamiento de siempre.
//   - pm: quien revisa y prueba funcionalidades (PM, QA): no modifica
//     codigo ni levanta entornos locales. Git solo local, sin cuenta en el
//     GitHub del equipo. Usa worktrees, varias conversaciones de IA y los
//     navegadores de versecam (y Android: emulador o su telefono por Wi-Fi)
//     contra los entornos desplegados, todo manejado por SU IA. Jira si.
//     El panel oculta GitHub, cambios y servicios; el agente recibe
//     instrucciones de rol y no puede editar archivos, hacer push ni usar
//     gh; el MCP no ofrece las herramientas de servicios ni de diff.
//
// No es un limite de seguridad (es su propia maquina y su propia IA): es que
// el panel y la IA no le ofrezcan lo que no va a usar.
//
// VERSECAM_ROLE pisa el config (probar el rol pm sin tocar config.json).

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	RoleDev = "dev"
	RolePM  = "pm"
)

var (
	roleMu  sync.Mutex
	roleSet bool
	role    = RoleDev
)

func normRole(r string) string {
	switch strings.ToLower(strings.TrimSpace(r)) {
	case RolePM, "qa", "tester":
		return RolePM
	default:
		return RoleDev
	}
}

func setRole(r string) {
	roleMu.Lock()
	defer roleMu.Unlock()
	role, roleSet = normRole(r), true
}

// Role: el rol efectivo (dev o pm).
func Role() string {
	if env := os.Getenv("VERSECAM_ROLE"); env != "" {
		return normRole(env)
	}
	roleMu.Lock()
	done := roleSet
	roleMu.Unlock()
	if !done {
		// Procesos que no pasaron por ResolveWorkspace (el MCP lo hace, pero
		// no conviene depender del orden): leer el config una vez.
		if loadGlobalConfig() == nil {
			setRole("")
		}
	}
	roleMu.Lock()
	defer roleMu.Unlock()
	return role
}

// IsPM: el panel lo usa alguien que prueba, no que desarrolla.
func IsPM() bool { return Role() == RolePM }

// RoleChosen: el rol ya se eligio (esta en config.json o en VERSECAM_ROLE).
// Si no, la app pregunta al abrir para que se va a usar.
func RoleChosen() bool {
	if os.Getenv("VERSECAM_ROLE") != "" {
		return true
	}
	raw, err := os.ReadFile(configPath())
	if err != nil {
		return false
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return false
	}
	_, ok := fields["role"]
	return ok
}

// SaveRole guarda el rol en config.json sin tocar el resto del archivo (los
// campos que esta version no conoce tambien se conservan).
func SaveRole(r string) error {
	r = normRole(r)
	path := configPath()
	if path == "" {
		return errors.New("sin carpeta personal para config.json")
	}
	fields := map[string]json.RawMessage{}
	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		if err := json.Unmarshal(raw, &fields); err != nil {
			return fmt.Errorf("config.json ilegible, no lo toco: %w", err)
		}
	case errors.Is(err, os.ErrNotExist):
		fields["workspaces"] = json.RawMessage("[]")
	default:
		return err
	}
	fields["role"], _ = json.Marshal(r)
	out, err := json.MarshalIndent(fields, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(out, '\n'), 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	setRole(r)
	return nil
}
