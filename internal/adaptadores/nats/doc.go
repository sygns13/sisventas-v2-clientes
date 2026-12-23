// Package nats tiene los consumidores de eventos del servicio (ADR-015,
// 05-clientes design §4): cada uno es un eventos.Handler que corre en la
// transacción de la inbox, con el tenant del evento fijado (RLS).
// EmpresaRegistrada (T4); SaldoClienteActualizado llega en T5.
package nats
