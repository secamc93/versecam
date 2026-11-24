package android

import (
	"errors"
	"fmt"
	"net"
)

// Puertos de consola de los emuladores: pares (consola, adb) desde 5554
// hasta 5680, como los reparte el propio emulador. El serial de adb sale de
// ahi: emulator-<consola>.
const (
	consoleFirst = 5554
	consoleLast  = 5680
	grpcFirst    = 8554 // gRPC en 8554 + (consola - 5554) si esta libre
	grpcScanLo   = 8700 // si no, el primero libre de este rango
	grpcScanHi   = 8999
)

// pickConsolePort: el primer par libre (puerto par y el siguiente).
func pickConsolePort(busy func(int) bool) (int, error) {
	for p := consoleFirst; p <= consoleLast; p += 2 {
		if !busy(p) && !busy(p+1) {
			return p, nil
		}
	}
	return 0, errors.New("no hay puertos libres para el emulador (5554-5681)")
}

// pickGRPCPort: el que corresponde a la consola o, si esta tomado, el primero
// libre del rango alto.
func pickGRPCPort(console int, busy func(int) bool) (int, error) {
	if p := grpcFirst + (console - consoleFirst); !busy(p) {
		return p, nil
	}
	for p := grpcScanLo; p <= grpcScanHi; p++ {
		if !busy(p) {
			return p, nil
		}
	}
	return 0, fmt.Errorf("no hay puerto libre para el gRPC del emulador (%d-%d)", grpcScanLo, grpcScanHi)
}

// portBusy: alguien escucha en el puerto (en cualquier interfaz, v4 o v6).
func portBusy(p int) bool {
	l, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
	if err != nil {
		return true
	}
	_ = l.Close()
	return false
}
