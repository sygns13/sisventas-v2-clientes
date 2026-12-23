// Package modelo tiene la entidad federada del subgrafo; el resto de los tipos
// son los de aplicacion (gqlgen.yml).
package modelo

import "github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"

// Cliente: entidad que extienden Ventas (ultimosComprobantes, ultimaCompra) y
// Caja (saldoPorCobrar). La misma vista que REST, gRPC y los eventos.
type Cliente struct{ aplicacion.ClienteVista }

// IsEntity la marca como entidad federada.
func (Cliente) IsEntity() {}

// DeClientes envuelve las vistas.
func DeClientes(vs []aplicacion.ClienteVista) []*Cliente {
	out := make([]*Cliente, 0, len(vs))
	for _, v := range vs {
		out = append(out, &Cliente{v})
	}
	return out
}
