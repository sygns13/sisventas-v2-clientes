package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

const (
	// AccionRegistrarCondicion en auditoria_credito: condición SUNAT registrada a mano.
	AccionRegistrarCondicion = "REGISTRAR_CONDICION"
	// TareaCondicion: ciclo diario de la condición SUNAT (tareas_diarias).
	TareaCondicion = "condicion-sunat"

	// VigenciaCache de un RUC consultado (CLI-NF2).
	VigenciaCache = 24 * time.Hour
	// PlazoPrellenado: lo que espera el usuario por el proveedor (CLI-NF2).
	PlazoPrellenado = 3 * time.Second
	// LotePorTenant: consultas de una empresa por ciclo; así una con muchos
	// clientes no demora a las demás.
	LotePorTenant = 50
)

// Lima: hora del Perú (UTC−5, sin horario de verano).
var Lima = time.FixedZone("America/Lima", -5*60*60)

// CondicionAuditada: antes y después de AccionRegistrarCondicion.
type CondicionAuditada struct {
	CondicionSunat      string  `json:"condicionSunat"`
	EstadoContribuyente *string `json:"estadoContribuyente"`
}

func condicionAuditada(d dominio.DatosCondicion) CondicionAuditada {
	return CondicionAuditada{CondicionSunat: string(d.Condicion), EstadoContribuyente: d.Estado}
}

// enCache: datos vigentes del RUC; nil si no están o no es un RUC válido.
func (s *Servicio) enCache(ctx context.Context, d dominio.Documento) (*dominio.Contribuyente, error) {
	if !d.EsRUC() || peru.ValidarRUC(d.Numero) != nil {
		return nil, nil
	}
	return s.repo.ContribuyenteEnCache(ctx, d.Numero, s.ahora().Add(-VigenciaCache))
}

// Contribuyente aplica GET /contribuyentes/{ruc}: la caché o el proveedor.
func (s *Servicio) Contribuyente(ctx context.Context, ruc string) (dominio.Contribuyente, error) {
	ruc = peru.Normalizar(ruc)
	if err := dominio.ValidarRUC(ruc); err != nil {
		return dominio.Contribuyente{}, err
	}
	cache, err := s.enCache(ctx, dominio.Documento{Tipo: peru.TipoRUC, Numero: ruc})
	if err != nil {
		return dominio.Contribuyente{}, err
	}
	if cache != nil {
		return *cache, nil
	}
	cctx, cancel := context.WithTimeout(ctx, PlazoPrellenado)
	defer cancel()
	x, err := s.consulta.Consultar(cctx, ruc)
	if err != nil {
		return dominio.Contribuyente{}, err
	}
	// Sin la caché el usuario igual tiene sus datos.
	if err := s.repo.GuardarContribuyente(ctx, x); err != nil {
		slog.WarnContext(ctx, "no se guardó la caché del padrón", slog.Any("error", err))
	}
	return x, nil
}

// PedirCondicion aplica POST …/condicion-sunat/actualizar: deja la consulta
// pendiente para el trabajador, sin mirar la caché (R396).
func (s *Servicio) PedirCondicion(ctx context.Context, id uuid.UUID) error {
	if !s.consulta.Configurada() {
		return ErrSinProveedor
	}
	return s.repo.EnTx(ctx, func(tx Tx) error {
		c, err := tx.ClienteParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		if c, err = c.PedirConsulta(s.ahora()); err != nil {
			return err
		}
		return tx.GuardarCondicion(ctx, c)
	})
}

// RegistrarCondicion aplica PUT …/condicion-sunat, con o sin proveedor (R378).
// Exige clientes:credito, que revisa la ruta. Cancela la consulta pendiente:
// el valor vale hasta el próximo ciclo diario o "actualizar" (R398). Sin
// cambio solo guarda la fecha y la fuente (R394).
func (s *Servicio) RegistrarCondicion(ctx context.Context, actor Actor, id uuid.UUID, version int, condicion string, estado *string) (dominio.Cliente, error) {
	datos, errDatos := dominio.CondicionManual(condicion, estado, s.ahora())
	var res dominio.Cliente
	err := s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.ClienteParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		nuevo, cambio, err := actual.ConCondicion(datos)
		switch {
		case err != nil:
			return err
		case actual.Version != version:
			return dominio.ErrVersion
		case errDatos != nil:
			return errDatos
		}
		res = nuevo
		if !cambio {
			return tx.GuardarCondicion(ctx, nuevo)
		}
		if err := tx.GuardarCliente(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		if err := tx.Auditar(ctx, Auditoria{
			Actor: actor.Sub, Accion: AccionRegistrarCondicion, ClienteID: id,
			Antes: condicionAuditada(actual.Condicion), Despues: condicionAuditada(nuevo.Condicion),
		}); err != nil {
			return err
		}
		return tx.Publicar(ctx, evento(TipoClienteActualizado, nuevo))
	})
	return res, err
}

// ProgramarCicloDiario deja pendientes los RUC con línea de crédito de todas
// las empresas (design §5.2), una vez al día desde hora (de Lima, contada
// desde la medianoche). Si el servicio estaba caído a esa hora, lo hace al
// volver. Repetirlo tras un corte a medias es inocuo.
func (s *Servicio) ProgramarCicloDiario(ctx context.Context, hora time.Duration) (programadas int, err error) {
	ahora := s.ahora()
	local := ahora.In(Lima)
	hoy := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	if desdeMedianoche(local) < hora {
		return 0, nil
	}
	if hecha, err := s.repo.TareaHecha(ctx, TareaCondicion, hoy); err != nil || hecha {
		return 0, err
	}
	tenants, err := s.repo.TenantsConCredito(ctx)
	if err != nil {
		return 0, err
	}
	for _, tid := range tenants {
		tctx := tenant.With(ctx, tid)
		if err := s.repo.EnTx(tctx, func(tx Tx) error {
			n, err := tx.ProgramarConsultas(tctx, ahora)
			programadas += n
			return err
		}); err != nil {
			return programadas, fmt.Errorf("aplicacion: programar tenant %s: %w", tid, err)
		}
	}
	if err := s.repo.PurgarCache(ctx, ahora.Add(-VigenciaCache)); err != nil {
		return programadas, err
	}
	return programadas, s.repo.MarcarTarea(ctx, TareaCondicion, hoy)
}

func desdeMedianoche(t time.Time) time.Duration {
	return time.Duration(t.Hour())*time.Hour + time.Duration(t.Minute())*time.Minute + time.Duration(t.Second())*time.Second
}

// ReporteConsultas de un ciclo del trabajador.
type ReporteConsultas struct {
	Consultadas int  // con respuesta del proveedor
	Cambiadas   int  // publicaron ClienteActualizado
	NoFiguran   int  // el RUC no está en el padrón
	Fallidas    int  // reprogramadas
	EnPausa     bool // el proveedor pidió esperar: el resto sigue pendiente
}

// ProcesarConsultas consulta los clientes con la condición pendiente, sin
// mirar la caché, y la renueva. El fallo de una empresa no detiene a las
// demás. Sin proveedor no hace nada.
func (s *Servicio) ProcesarConsultas(ctx context.Context) (rep ReporteConsultas, err error) {
	if !s.consulta.Configurada() {
		return rep, nil
	}
	hasta := s.ahora()
	tenants, err := s.repo.TenantsPorConsultar(ctx, hasta)
	if err != nil {
		return rep, err
	}
	var errs []error
	for _, tid := range tenants {
		err := s.procesarTenant(tenant.With(ctx, tid), hasta, &rep)
		switch {
		case ctx.Err() != nil:
			return rep, ctx.Err()
		case errors.Is(err, ErrProveedorEnPausa):
			rep.EnPausa = true
			return rep, errors.Join(errs...)
		case err != nil:
			errs = append(errs, fmt.Errorf("tenant %s: %w", tid, err))
		}
	}
	return rep, errors.Join(errs...)
}

func (s *Servicio) procesarTenant(ctx context.Context, hasta time.Time, rep *ReporteConsultas) error {
	var pendientes []ConsultaPendiente
	if err := s.repo.EnTx(ctx, func(tx Tx) (err error) {
		pendientes, err = tx.ConsultasPendientes(ctx, hasta, LotePorTenant)
		return err
	}); err != nil {
		return err
	}
	for _, p := range pendientes {
		if err := s.consultarPendiente(ctx, p, rep); err != nil {
			return err
		}
	}
	return nil
}

// consultarPendiente llama al proveedor fuera de toda transacción y guarda el
// resultado en otra.
func (s *Servicio) consultarPendiente(ctx context.Context, p ConsultaPendiente, rep *ReporteConsultas) error {
	x, err := dominio.Contribuyente{}, ErrNoFigura // un RUC inválido (migrado) no se consulta
	if peru.ValidarRUC(p.RUC) == nil {
		x, err = s.consulta.Consultar(ctx, p.RUC)
	}
	aplicar := func(c dominio.Cliente) (dominio.Cliente, bool, error) { return c.ConCondicion(x.DatosCondicion()) }
	switch {
	case err == nil:
		rep.Consultadas++
		if err := s.repo.GuardarContribuyente(ctx, x); err != nil {
			return err
		}
	case errors.Is(err, ErrNoFigura): // R397
		rep.Consultadas++
		rep.NoFiguran++
		ahora := s.ahora()
		aplicar = func(c dominio.Cliente) (dominio.Cliente, bool, error) {
			return c.ConCondicion(dominio.DatosCondicion{
				Condicion: dominio.Desconocido, ConsultadaEn: &ahora, Fuente: new(dominio.FuenteAPI),
			})
		}
	case errors.Is(err, ErrProveedor) && ctx.Err() == nil:
		rep.Fallidas++
		aplicar = func(c dominio.Cliente) (dominio.Cliente, bool, error) {
			return c.ConsultaFallida(s.ahora()), false, nil
		}
	default: // en pausa o apagándose: sigue pendiente, sin contar el intento
		return err
	}
	return s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.ClienteParaActualizar(ctx, p.ClienteID)
		if err != nil {
			return err
		}
		// Mientras se consultaba cambió el documento o se registró a mano: gana el usuario.
		if actual.Documento.Numero != p.RUC || actual.Consulta.En == nil {
			return nil
		}
		nuevo, cambio, err := aplicar(actual)
		if err != nil {
			return err
		}
		if err := tx.GuardarCondicion(ctx, nuevo); err != nil || !cambio {
			return err
		}
		rep.Cambiadas++
		return tx.Publicar(ctx, evento(TipoClienteActualizado, nuevo))
	})
}
