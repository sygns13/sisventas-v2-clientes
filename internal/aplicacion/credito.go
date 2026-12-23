package aplicacion

import (
	"context"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// AccionModificarCredito en auditoria_credito: cambió la línea o el bloqueo manual.
const AccionModificarCredito = "MODIFICAR_CREDITO" //nolint:gosec // G101: es una acción, no una credencial

// CreditoAuditado: antes y después de AccionModificarCredito, con los nombres
// de CreditoCambio del contrato.
type CreditoAuditado struct {
	LineaCredito     string `json:"lineaCredito"`
	CreditoBloqueado bool   `json:"creditoBloqueado"`
}

// AsignarCredito aplica PUT /clientes/{id}/credito (H-CLI-02). Exige
// clientes:credito, que revisa la ruta. Sin cambio devuelve el cliente igual,
// sin auditoría ni evento (R386).
func (s *Servicio) AsignarCredito(ctx context.Context, actor Actor, id uuid.UUID, version int, linea dominio.Dinero, bloqueado bool) (dominio.Cliente, error) {
	var res dominio.Cliente
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.ClienteParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		nuevo, cambio, err := actual.AsignarCredito(linea, bloqueado)
		if err != nil {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		res = nuevo
		if !cambio {
			return nil
		}
		if err := tx.GuardarCredito(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		if err := tx.Auditar(ctx, Auditoria{
			Actor: actor.Sub, Accion: AccionModificarCredito, ClienteID: id,
			Antes: auditado(actual.Credito), Despues: auditado(nuevo.Credito),
		}); err != nil {
			return err
		}
		return tx.Publicar(ctx, evento(TipoClienteActualizado, nuevo))
	})
	return res, err
}

func auditado(c dominio.Credito) CreditoAuditado {
	return CreditoAuditado{LineaCredito: c.Linea.String(), CreditoBloqueado: c.BloqueoManual}
}

// Saldo por cobrar de un cliente según Caja.
type Saldo struct {
	ClienteID uuid.UUID
	Importe   dominio.Dinero
	Version   int64 // del saldo en Caja, creciente por cliente
}

// ProyectarSaldo actualiza el crédito usado (SaldoClienteActualizado) y, si
// cambió, publica ClienteActualizado. Descarta un saldo viejo. Corre en la
// transacción de la inbox. dominio.ErrNoEncontrado si el cliente no existe.
func ProyectarSaldo(ctx context.Context, tx Tx, s Saldo) error {
	actual, err := tx.ClienteParaActualizar(ctx, s.ClienteID)
	if err != nil {
		return err
	}
	nuevo, aplicar := actual.ConSaldo(s.Importe, s.Version)
	if !aplicar {
		return nil
	}
	if err := tx.GuardarSaldo(ctx, nuevo); err != nil {
		return err
	}
	if nuevo.Version == actual.Version {
		return nil
	}
	return tx.Publicar(ctx, evento(TipoClienteActualizado, nuevo))
}
