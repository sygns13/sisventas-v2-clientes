package dominio

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Dinero: soles en céntimos (numeric(18,2), ADR-013, R377): exacto, sin double.
type Dinero int64

// EscalaDinero: decimales de Dinero.
const EscalaDinero = 2

// String: forma del contrato: "0" o con dos decimales ("1500.00").
func (d Dinero) String() string {
	if d == 0 {
		return "0"
	}
	signo := ""
	if d < 0 {
		signo, d = "-", -d
	}
	return fmt.Sprintf("%s%d.%02d", signo, d/100, d%100)
}

// ErrDinero: el texto no es un monto del contrato. No lleva el valor.
var ErrDinero = errors.New("monto inválido: soles ≥ 0, con hasta 2 decimales")

// reDinero: Monto del contrato. 16 enteros + 2 decimales caben en int64.
var reDinero = regexp.MustCompile(`^(0|[1-9][0-9]{0,15})(?:\.([0-9]{1,2}))?$`)

// ParseDinero lee un monto del contrato ("1500", "1500.5", "1500.00").
func ParseDinero(s string) (Dinero, error) {
	m := reDinero.FindStringSubmatch(s)
	if m == nil {
		return 0, ErrDinero
	}
	n, err := strconv.ParseInt(m[1]+m[2]+strings.Repeat("0", EscalaDinero-len(m[2])), 10, 64)
	if err != nil {
		return 0, ErrDinero
	}
	return Dinero(n), nil
}

// MotivoBloqueo del crédito; vacío = no está bloqueado.
type MotivoBloqueo string

// Motivos, en orden de prioridad (design §3.3).
const (
	BloqueoNoHabido MotivoBloqueo = "NO_HABIDO"
	BloqueoManual   MotivoBloqueo = "BLOQUEO_MANUAL"
	BloqueoSinLinea MotivoBloqueo = "SIN_LINEA"
)

// Credito: lo que se guarda. El bloqueo y el disponible se derivan (CLI-R3).
type Credito struct {
	Linea         Dinero
	BloqueoManual bool
	Usado         Dinero // proyección de SaldoClienteActualizado (Caja)
	UsadoVersion  int64  // versión de ese saldo en Caja; 0 = aún no llegó ninguno
}

// AsignarCredito cambia la línea y el bloqueo manual (H-CLI-02), también en un
// cliente inactivo o con la línea por debajo de lo usado (R387). Sin cambio no
// sube la versión (R386).
func (c Cliente) AsignarCredito(linea Dinero, bloqueado bool) (nuevo Cliente, cambio bool, err error) {
	switch {
	case c.EsVarios:
		return c, false, ErrInmutable
	case c.Credito.Linea == linea && c.Credito.BloqueoManual == bloqueado:
		return c, false, nil
	}
	c.Credito.Linea, c.Credito.BloqueoManual = linea, bloqueado
	c.Version++
	return c, true, nil
}

// ConSaldo proyecta el saldo por cobrar que publica Caja. nuevo = false si la
// versión del saldo no es mayor que la guardada: un evento repetido o
// desordenado no hace retroceder lo usado. Un saldo nuevo con el mismo importe
// guarda su versión sin subir la del cliente (R385).
func (c Cliente) ConSaldo(saldo Dinero, version int64) (_ Cliente, nuevo bool) {
	if version <= c.Credito.UsadoVersion {
		return c, false
	}
	if c.Credito.Usado != saldo {
		c.Credito.Usado = saldo
		c.Version++
	}
	c.Credito.UsadoVersion = version
	return c, true
}

// MotivoBloqueo del crédito del cliente (CLI-R3).
func (c Cliente) MotivoBloqueo() MotivoBloqueo {
	switch {
	case c.Condicion.Condicion == NoHabido:
		return BloqueoNoHabido
	case c.Credito.BloqueoManual:
		return BloqueoManual
	case c.Credito.Linea == 0:
		return BloqueoSinLinea
	}
	return ""
}

// Disponible = máx(0, línea − usado), y 0 si está bloqueado (CLI-R3).
func (c Cliente) Disponible() Dinero {
	if c.MotivoBloqueo() != "" {
		return 0
	}
	return max(0, c.Credito.Linea-c.Credito.Usado)
}
