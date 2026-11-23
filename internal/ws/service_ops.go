package ws

import (
	"errors"
)

// ServiceDo: start/stop/restart de un servicio del worktree (proceso del
// services_conf, contenedor de infraestructura o remoto). Misma logica que
// el panel.
func ServiceDo(root, svc, action string) (string, error) {
	switch action {
	case "start", "restart", "stop":
	default:
		return "", errors.New("accion no permitida (start, stop, restart)")
	}
	if IsRemoteID(svc) {
		return RemoteAction(root, svc, action)
	}
	if IsInfraID(svc) {
		return InfraAction(root, svc, action)
	}
	if !KnownService(svc) {
		return "", errors.New("servicio desconocido: " + svc)
	}
	return VelCommand(root, action, svc)
}

// ServiceLogsAny: logs de cualquier servicio del worktree.
func ServiceLogsAny(worker, root, svc string, lines int) (string, error) {
	switch {
	case IsInfraID(svc):
		return InfraLogs(root, svc, lines), nil
	case IsRemoteID(svc):
		return RemoteLogs(svc, lines), nil
	case KnownService(svc):
		return ServiceLogs(worker, svc, lines), nil
	}
	return "", errors.New("servicio desconocido: " + svc)
}
