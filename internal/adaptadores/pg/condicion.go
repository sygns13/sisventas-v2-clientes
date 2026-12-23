package pg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// datosCache: columna cache_contribuyente.datos. Formato propio, no el del proveedor.
type datosCache struct {
	RazonSocial string  `json:"razonSocial"`
	Direccion   *string `json:"direccion"`
	Ubigeo      *string `json:"ubigeo"`
	Condicion   string  `json:"condicionSunat"`
	Estado      *string `json:"estadoContribuyente"`
}

// ContribuyenteEnCache lee la caché global (sin tenant).
func (r *Repositorio) ContribuyenteEnCache(ctx context.Context, ruc string, desde time.Time) (*dominio.Contribuyente, error) {
	f, err := sqlc.New(r.pool).ContribuyenteEnCache(ctx, sqlc.ContribuyenteEnCacheParams{Ruc: ruc, Desde: desde})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var d datosCache
	if err := json.Unmarshal(f.Datos, &d); err != nil {
		return nil, fmt.Errorf("pg: caché de contribuyente: %w", err)
	}
	return &dominio.Contribuyente{
		RUC: ruc, RazonSocial: d.RazonSocial, Direccion: d.Direccion, Ubigeo: d.Ubigeo,
		Condicion: dominio.CondicionSunat(d.Condicion), Estado: d.Estado, ConsultadoEn: f.ConsultadoEn,
	}, nil
}

// GuardarContribuyente reemplaza lo guardado si es más nuevo.
func (r *Repositorio) GuardarContribuyente(ctx context.Context, x dominio.Contribuyente) error {
	b, err := json.Marshal(datosCache{
		RazonSocial: x.RazonSocial, Direccion: x.Direccion, Ubigeo: x.Ubigeo, Condicion: string(x.Condicion), Estado: x.Estado,
	})
	if err != nil {
		return fmt.Errorf("pg: serializar contribuyente: %w", err)
	}
	return sqlc.New(r.pool).GuardarContribuyente(ctx, sqlc.GuardarContribuyenteParams{Ruc: x.RUC, Datos: b, ConsultadoEn: x.ConsultadoEn})
}

// PurgarCache borra lo vencido.
func (r *Repositorio) PurgarCache(ctx context.Context, antes time.Time) error {
	_, err := sqlc.New(r.pool).PurgarCache(ctx, antes)
	return err
}

// TenantsPorConsultar usa una función SECURITY DEFINER (00003): solo devuelve ids.
func (r *Repositorio) TenantsPorConsultar(ctx context.Context, hasta time.Time) ([]uuid.UUID, error) {
	return sqlc.New(r.pool).TenantsPorConsultar(ctx, hasta)
}

// TenantsConCredito: ídem.
func (r *Repositorio) TenantsConCredito(ctx context.Context) ([]uuid.UUID, error) {
	return sqlc.New(r.pool).TenantsConCredito(ctx)
}

// TotalDesconocida cuenta los clientes de todas las empresas con la condición
// DESCONOCIDO (métrica, design §6).
func (r *Repositorio) TotalDesconocida(ctx context.Context) (int64, error) {
	return sqlc.New(r.pool).TotalDesconocida(ctx)
}

// TareaHecha y MarcarTarea: tareas_diarias.
func (r *Repositorio) TareaHecha(ctx context.Context, nombre string, dia time.Time) (bool, error) {
	return sqlc.New(r.pool).TareaHecha(ctx, sqlc.TareaHechaParams{Nombre: nombre, Dia: pgtype.Date{Time: dia, Valid: true}})
}

// MarcarTarea guarda el último día en que se hizo.
func (r *Repositorio) MarcarTarea(ctx context.Context, nombre string, dia time.Time) error {
	return sqlc.New(r.pool).MarcarTarea(ctx, sqlc.MarcarTareaParams{Nombre: nombre, Dia: pgtype.Date{Time: dia, Valid: true}})
}

// claveTrabajador del bloqueo consultivo de PostgreSQL ("clicond").
const claveTrabajador = int64(0x636c69636f6e64)

// ConBloqueo ejecuta fn si ninguna otra réplica tiene el bloqueo del
// trabajador; ok = false si otra lo tiene.
func (r *Repositorio) ConBloqueo(ctx context.Context, fn func(ctx context.Context) error) (ok bool, err error) {
	conn, err := r.pool.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", claveTrabajador).Scan(&ok); err != nil || !ok {
		return false, err
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, "SELECT pg_advisory_unlock($1)", claveTrabajador); err != nil {
			// No devolver al pool una conexión que quizá conserva el bloqueo.
			_ = conn.Conn().Close(uctx)
		}
	}()
	return true, fn(ctx)
}

func (t *txPG) GuardarCondicion(ctx context.Context, c dominio.Cliente) error {
	return unaFila(t.q.GuardarCondicion(ctx, sqlc.GuardarCondicionParams{
		CondicionSunat: string(c.Condicion.Condicion), EstadoContribuyente: aTexto(c.Condicion.Estado),
		CondicionConsultadaEn: aInstante(c.Condicion.ConsultadaEn), CondicionFuente: aTexto(c.Condicion.Fuente),
		CondicionConsultarEn: aInstante(c.Consulta.En), CondicionIntentos: aIntentos(c.Consulta.Intentos),
		Version: int32(c.Version), //nolint:gosec // G115: viene de una columna integer, más 1
		ID:      c.ID,
	}))
}

func (t *txPG) ConsultasPendientes(ctx context.Context, hasta time.Time, limite int) ([]aplicacion.ConsultaPendiente, error) {
	filas, err := t.q.ConsultasPendientes(ctx, sqlc.ConsultasPendientesParams{
		Hasta: hasta, Limite: int32(min(limite, math.MaxInt32)), //nolint:gosec // G115: acotado
	})
	if err != nil {
		return nil, err
	}
	out := make([]aplicacion.ConsultaPendiente, len(filas))
	for i, f := range filas {
		out[i] = aplicacion.ConsultaPendiente{ClienteID: f.ID, RUC: f.NumeroDocumento}
	}
	return out, nil
}

func (t *txPG) ProgramarConsultas(ctx context.Context, en time.Time) (int, error) {
	n, err := t.q.ProgramarConsultas(ctx, aInstante(&en))
	return int(n), err
}

// aIntentos acota a smallint: solo sirve para la espera, que ya llegó al máximo.
func aIntentos(n int) int16 {
	return int16(min(n, math.MaxInt16)) //nolint:gosec // G115: acotado
}
