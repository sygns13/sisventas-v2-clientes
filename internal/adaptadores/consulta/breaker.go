package consulta

import (
	"sync"
	"time"
)

// breaker: cerrado → (fallos seguidos ≥ umbral) abierto → (pausa) medio
// abierto: deja pasar una prueba; si sale bien se cierra, si no vuelve a
// abrirse (CLI-NF2, ADR-007). También abre a pedido del proveedor (429).
// Mismo patrón que organizacion/internal/adaptadores/identidad/keycloak.
type breaker struct {
	mu           sync.Mutex
	umbral       int
	pausa        time.Duration
	ahora        func() time.Time
	fallos       int
	abiertoHasta time.Time
	probando     bool
}

// permitir: false si la llamada no debe intentarse. Si devuelve true hay que
// llamar después a resultado, abrir o soltar.
func (b *breaker) permitir() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ahora().Before(b.abiertoHasta) {
		return false
	}
	if b.fallos < b.umbral {
		return true
	}
	if b.probando {
		return false
	}
	b.probando = true // medio abierto: una sola prueba
	return true
}

// resultado registra el desenlace de una llamada permitida.
func (b *breaker) resultado(ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.probando = false
	if ok {
		b.fallos = 0
		return
	}
	if b.fallos++; b.fallos >= b.umbral {
		b.abiertoHasta = b.ahora().Add(b.pausa)
	}
}

// abrir corta las llamadas durante d, sin contar un fallo.
func (b *breaker) abrir(d time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.probando = false
	b.abiertoHasta = b.ahora().Add(d)
}

// soltar: la llamada permitida no llegó a dar un resultado (la canceló quien
// la pidió).
func (b *breaker) soltar() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.probando = false
}
