package aplicacion

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// ActorSistema: creado_por de lo que no pide un usuario (consumidores).
const ActorSistema = "sistema"

// Actor: quién pide el cambio.
type Actor struct {
	Sub string // sub del token (creado_por, actualizado_por)
	// Credito: tiene clientes:credito (R380).
	Credito bool
}

// Servicio implementa los casos de uso de Clientes. El tenant sale siempre
// del contexto (token, CLI-R6): lo aplica Repositorio.EnTx.
type Servicio struct {
	repo     Repositorio
	consulta ConsultaContribuyente
	nuevoID  func() (uuid.UUID, error)
	reloj    func() time.Time
}

// Opcion del servicio.
type Opcion func(*Servicio)

// ConConsulta usa ese proveedor de datos del RUC; sin ella, SinConsulta.
func ConConsulta(c ConsultaContribuyente) Opcion { return func(s *Servicio) { s.consulta = c } }

// ConReloj cambia el reloj (pruebas).
func ConReloj(ahora func() time.Time) Opcion { return func(s *Servicio) { s.reloj = ahora } }

// NuevoServicio crea el servicio.
func NuevoServicio(repo Repositorio, opciones ...Opcion) *Servicio {
	s := &Servicio{repo: repo, consulta: SinConsulta{}, nuevoID: uuid.NewV7, reloj: time.Now}
	for _, o := range opciones {
		o(s)
	}
	return s
}

// ahora en UTC y con la precisión de PostgreSQL: lo publicado y lo guardado coinciden.
func (s *Servicio) ahora() time.Time { return s.reloj().UTC().Truncate(time.Microsecond) }

// Crear aplica POST /clientes (H-CLI-01). Con RUC la condición sale de la
// caché del padrón o queda DESCONOCIDO, con una consulta pendiente: el
// registro nunca espera al proveedor.
func (s *Servicio) Crear(ctx context.Context, actor Actor, d dominio.DatosCliente) (dominio.Cliente, error) {
	d = d.Normalizar()
	cache, err := s.enCache(ctx, d.Documento)
	if err != nil {
		return dominio.Cliente{}, err
	}
	var res dominio.Cliente
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		if err := validar(ctx, tx, d, uuid.Nil); err != nil {
			return err
		}
		id, err := s.nuevoID()
		if err != nil {
			return fmt.Errorf("aplicacion: generar id: %w", err)
		}
		res = dominio.NuevoCliente(id, d).IniciarCondicion(cache, s.ahora())
		if err := tx.InsertarCliente(ctx, res, actor.Sub); err != nil {
			return err
		}
		return tx.Publicar(ctx, evento(TipoClienteRegistrado, res))
	})
	return res, s.completarDuplicado(ctx, d.Documento, err)
}

// Modificar aplica PUT /clientes/{id}, también a un cliente inactivo.
func (s *Servicio) Modificar(ctx context.Context, actor Actor, id uuid.UUID, version int, d dominio.DatosCliente) (dominio.Cliente, error) {
	d = d.Normalizar()
	cache, err := s.enCache(ctx, d.Documento)
	if err != nil {
		return dominio.Cliente{}, err
	}
	var res dominio.Cliente
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.ClienteParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		// Antes de validar los datos: inmutable y sin permiso no dependen de ellos.
		nuevo, err := actual.Modificar(d, actor.Credito)
		if errors.Is(err, dominio.ErrInmutable) {
			return err
		}
		if actual.Version != version {
			return dominio.ErrVersion
		}
		if err != nil {
			return err
		}
		if err := validar(ctx, tx, d, id); err != nil {
			return err
		}
		if nuevo.Documento != actual.Documento {
			nuevo = nuevo.IniciarCondicion(cache, s.ahora())
		}
		if err := tx.GuardarCliente(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		res = nuevo
		return tx.Publicar(ctx, evento(TipoClienteActualizado, res))
	})
	return res, s.completarDuplicado(ctx, d.Documento, err)
}

// CambiarEstado aplica POST …/activar y …/desactivar. Idempotente: sin cambio
// no sube la versión ni publica. Un cliente con el documento inválido
// (migrado del legado, design §7) no se activa hasta corregirlo (R381).
func (s *Servicio) CambiarEstado(ctx context.Context, actor Actor, id uuid.UUID, activo bool) error {
	return s.repo.EnTx(ctx, func(tx Tx) error {
		actual, err := tx.ClienteParaActualizar(ctx, id)
		if err != nil {
			return err
		}
		nuevo, cambio, err := actual.ConActivo(activo)
		if err != nil || !cambio {
			return err
		}
		if activo {
			tipo, err := tx.TipoDocumento(ctx, nuevo.Documento.Tipo)
			if err != nil {
				return err
			}
			if err := nuevo.Documento.Validar(tipo).Err(); err != nil {
				return err
			}
		}
		if err := tx.GuardarCliente(ctx, nuevo, actor.Sub); err != nil {
			return err
		}
		return tx.Publicar(ctx, evento(TipoClienteActualizado, nuevo))
	})
}

// PorDocumento busca por tipo y número, activo o no (L2). La expone el
// subgrafo (T7).
func (s *Servicio) PorDocumento(ctx context.Context, d dominio.Documento) (res dominio.Cliente, err error) {
	err = s.repo.EnTx(ctx, func(tx Tx) error {
		res, err = tx.ClientePorDocumento(ctx, d.Normalizar())
		return err
	})
	return res, err
}

// CrearClientesVarios crea el cliente genérico del tenant si no existe
// (H-CLI-04, CLI-R4) y publica ClienteRegistrado. Corre en la transacción de
// la inbox (EmpresaRegistrada).
func CrearClientesVarios(ctx context.Context, tx Tx) error {
	id, err := uuid.NewV7()
	if err != nil {
		return fmt.Errorf("aplicacion: generar id: %w", err)
	}
	c := dominio.NuevoClientesVarios(id)
	creado, err := tx.InsertarClientesVarios(ctx, c, ActorSistema)
	if err != nil || !creado {
		return err
	}
	return tx.Publicar(ctx, evento(TipoClienteRegistrado, c))
}

// validar: CLI-R2, datos de contacto y CLI-R1 (≠ excluir).
func validar(ctx context.Context, tx Tx, d dominio.DatosCliente, excluir uuid.UUID) error {
	tipo, err := tx.TipoDocumento(ctx, d.Documento.Tipo)
	if err != nil {
		return err
	}
	if err := d.Validar(tipo).Err(); err != nil {
		return err
	}
	otro, err := tx.ClientePorDocumento(ctx, d.Documento)
	switch {
	case errors.Is(err, dominio.ErrNoEncontrado):
		return nil
	case err != nil:
		return err
	case otro.ID == excluir:
		return nil
	}
	return &dominio.ErrDocumentoDuplicado{ClienteID: otro.ID}
}

// completarDuplicado pone el ClienteID cuando el índice único rechazó una
// carrera: la transacción quedó abortada y hay que leer en otra.
func (s *Servicio) completarDuplicado(ctx context.Context, d dominio.Documento, err error) error {
	var dup *dominio.ErrDocumentoDuplicado
	if !errors.As(err, &dup) || dup.ClienteID != uuid.Nil {
		return err
	}
	otro, errLeer := s.PorDocumento(ctx, d)
	if errLeer != nil && !errors.Is(errLeer, dominio.ErrNoEncontrado) {
		return errLeer
	}
	return &dominio.ErrDocumentoDuplicado{ClienteID: otro.ID} // Nil si el otro ya cambió de documento
}

func evento(tipo string, c dominio.Cliente) Evento {
	return Evento{Tipo: tipo, Agregado: c.ID, Version: c.Version, Data: VistaCliente(c)}
}
