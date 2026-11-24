package android

// Protobuf minimo, a mano, para los pocos mensajes del EmulatorController
// que usa versecam (ImageFormat, Image, MouseEvent, TouchEvent,
// KeyboardEvent, EmulatorStatus). Evita generar stubs y traer
// google.golang.org/grpc + protobuf al modulo: con varints, campos de
// longitud y fixed64 alcanza.

import (
	"encoding/binary"
	"errors"
)

const (
	wireVarint = 0
	wire64     = 1
	wireBytes  = 2
	wire32     = 5
)

func appendVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func appendTag(b []byte, field, wire int) []byte {
	return appendVarint(b, uint64(field)<<3|uint64(wire))
}

// pbInt agrega un campo entero (int32/uint32/enum/bool). Los ceros no se
// escriben: es el valor por defecto en proto3. Los negativos van como int64.
func pbInt(b []byte, field int, v int64) []byte {
	if v == 0 {
		return b
	}
	b = appendTag(b, field, wireVarint)
	return appendVarint(b, uint64(v))
}

func pbBytes(b []byte, field int, v []byte) []byte {
	b = appendTag(b, field, wireBytes)
	b = appendVarint(b, uint64(len(v)))
	return append(b, v...)
}

func pbString(b []byte, field int, v string) []byte {
	if v == "" {
		return b
	}
	return pbBytes(b, field, []byte(v))
}

// pbField es un campo leido: num, tipo y valor (varint o bytes).
type pbField struct {
	num   int
	wire  int
	u     uint64
	bytes []byte
}

var errPB = errors.New("protobuf mal formado")

func readVarint(b []byte) (uint64, int, error) {
	v, n := binary.Uvarint(b)
	if n <= 0 {
		return 0, 0, errPB
	}
	return v, n, nil
}

// pbFields recorre un mensaje y llama fn por cada campo.
func pbFields(b []byte, fn func(f pbField)) error {
	for len(b) > 0 {
		tag, n, err := readVarint(b)
		if err != nil {
			return err
		}
		b = b[n:]
		f := pbField{num: int(tag >> 3), wire: int(tag & 7)}
		switch f.wire {
		case wireVarint:
			v, n, err := readVarint(b)
			if err != nil {
				return err
			}
			f.u, b = v, b[n:]
		case wire64:
			if len(b) < 8 {
				return errPB
			}
			f.u, b = binary.LittleEndian.Uint64(b), b[8:]
		case wire32:
			if len(b) < 4 {
				return errPB
			}
			f.u, b = uint64(binary.LittleEndian.Uint32(b)), b[4:]
		case wireBytes:
			l, n, err := readVarint(b)
			if err != nil {
				return err
			}
			b = b[n:]
			if uint64(len(b)) < l {
				return errPB
			}
			f.bytes, b = b[:l], b[l:]
		default:
			return errPB
		}
		fn(f)
	}
	return nil
}
