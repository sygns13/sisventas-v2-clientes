package dominio

import "fmt"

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
	Usado         Dinero // proyección de SaldoClienteActualizado (T5)
	BloqueoManual bool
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
