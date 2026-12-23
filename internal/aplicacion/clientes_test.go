package aplicacion_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// memoria implementa Repositorio y Tx sin BD (un tenant). Las transacciones
// no se deshacen: las pruebas miran que un rechazo no llegue a escribir.
type memoria struct {
	clientes map[uuid.UUID]dominio.Cliente
	eventos  []aplicacion.Evento
	audit    []aplicacion.Auditoria
	actor    string
	carrera  *dominio.Cliente // otro cliente que aparece al escribir
	fallo    map[string]error // método → error
	cache    map[string]dominio.Contribuyente
	tareas   map[string]time.Time
	enTx     bool // hay una transacción abierta
}

func nueva() *memoria {
	return &memoria{
		clientes: map[uuid.UUID]dominio.Cliente{}, fallo: map[string]error{},
		cache: map[string]dominio.Contribuyente{}, tareas: map[string]time.Time{},
	}
}

func (m *memoria) EnTx(_ context.Context, fn func(aplicacion.Tx) error) error {
	m.enTx = true
	defer func() { m.enTx = false }()
	return fn(m)
}

func (m *memoria) TipoDocumento(_ context.Context, codigo string) (*peru.Tipo, error) {
	if err := m.fallo["tipo"]; err != nil {
		return nil, err
	}
	switch codigo {
	case "1", "4", "6":
		return &peru.Tipo{Codigo: codigo}, nil
	}
	return nil, nil
}

func (m *memoria) ClienteParaActualizar(_ context.Context, id uuid.UUID) (dominio.Cliente, error) {
	if c, ok := m.clientes[id]; ok {
		return c, nil
	}
	return dominio.Cliente{}, dominio.ErrNoEncontrado
}

func (m *memoria) ClientePorDocumento(_ context.Context, d dominio.Documento) (dominio.Cliente, error) {
	if err := m.fallo["documento"]; err != nil {
		return dominio.Cliente{}, err
	}
	for _, c := range m.clientes {
		if c.Documento == d {
			return c, nil
		}
	}
	return dominio.Cliente{}, dominio.ErrNoEncontrado
}

func (m *memoria) escribir(c dominio.Cliente, actor string) error {
	if m.carrera != nil {
		m.clientes[m.carrera.ID] = *m.carrera
		return &dominio.ErrDocumentoDuplicado{}
	}
	if err := m.fallo["escribir"]; err != nil {
		return err
	}
	m.clientes[c.ID], m.actor = c, actor
	return nil
}

func (m *memoria) InsertarCliente(_ context.Context, c dominio.Cliente, actor string) error {
	return m.escribir(c, actor)
}

func (m *memoria) GuardarCliente(_ context.Context, c dominio.Cliente, actor string) error {
	return m.escribir(c, actor)
}

func (m *memoria) GuardarCredito(_ context.Context, c dominio.Cliente, actor string) error {
	return m.escribir(c, actor)
}

func (m *memoria) GuardarSaldo(_ context.Context, c dominio.Cliente) error {
	return m.escribir(c, m.actor)
}

func (m *memoria) Auditar(_ context.Context, a aplicacion.Auditoria) error {
	if err := m.fallo["auditar"]; err != nil {
		return err
	}
	m.audit = append(m.audit, a)
	return nil
}

func (m *memoria) InsertarClientesVarios(_ context.Context, c dominio.Cliente, actor string) (bool, error) {
	for _, x := range m.clientes {
		if x.EsVarios {
			return false, nil
		}
	}
	return true, m.escribir(c, actor)
}

func (m *memoria) Publicar(_ context.Context, evs ...aplicacion.Evento) error {
	m.eventos = append(m.eventos, evs...)
	return nil
}

var (
	vendedor = aplicacion.Actor{Sub: "vend"}
	admin    = aplicacion.Actor{Sub: "adm", Credito: true}
)

const ruc = "20131312955"

func datos(tipo, numero string) dominio.DatosCliente {
	return dominio.DatosCliente{Documento: dominio.Documento{Tipo: tipo, Numero: numero}, Nombre: "Ana"}
}

func duplicado(t *testing.T, err error, id uuid.UUID) {
	t.Helper()
	var dup *dominio.ErrDocumentoDuplicado
	if !errors.As(err, &dup) || dup.ClienteID != id {
		t.Fatalf("se esperaba duplicado de %s, fue %v", id, err)
	}
}

func invalido(t *testing.T, err error, campo string) {
	t.Helper()
	var v *dominio.ErrValidacion
	if !errors.As(err, &v) || len(v.Campos) != 1 || v.Campos[campo] == nil {
		t.Fatalf("se esperaba error en %s, fue %v", campo, err)
	}
}

func TestCrear(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	ctx := t.Context()
	c, err := s.Crear(ctx, vendedor, datos("6", "2013 1312955"))
	if err != nil || c.Documento.Numero != ruc || c.Condicion.Condicion != dominio.Desconocido || m.actor != "vend" {
		t.Fatalf("%+v %v", c, err)
	}
	if len(m.eventos) != 1 || m.eventos[0].Tipo != aplicacion.TipoClienteRegistrado || m.eventos[0].Agregado != c.ID || m.eventos[0].Version != 1 {
		t.Fatalf("%+v", m.eventos)
	}

	_, err = s.Crear(ctx, vendedor, datos("6", ruc))
	duplicado(t, err, c.ID)
	_, err = s.Crear(ctx, vendedor, datos("6", "20131312954"))
	invalido(t, err, "numeroDocumento")
	_, err = s.Crear(ctx, vendedor, datos("Z", "1"))
	invalido(t, err, "tipoDocumento")
	if len(m.clientes) != 1 || len(m.eventos) != 1 {
		t.Fatal("un rechazo escribió")
	}

	falla := errors.New("bd")
	for _, donde := range []string{"tipo", "documento", "escribir"} {
		m.fallo = map[string]error{donde: falla}
		if _, err := s.Crear(ctx, vendedor, datos("1", "12345678")); !errors.Is(err, falla) {
			t.Errorf("%s: %v", donde, err)
		}
	}
}

// Una carrera que rechaza el índice único también trae el clienteId (R372).
func TestCarrera(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	propio, err := s.Crear(t.Context(), vendedor, datos("1", "12345678"))
	if err != nil {
		t.Fatal(err)
	}
	otro := dominio.NuevoCliente(uuid.New(), datos("6", ruc))
	m.carrera = &otro
	_, err = s.Modificar(t.Context(), vendedor, propio.ID, 1, datos("6", ruc))
	duplicado(t, err, otro.ID)
	delete(m.clientes, otro.ID)
	_, err = s.Crear(t.Context(), vendedor, datos("6", ruc))
	duplicado(t, err, otro.ID)
	// El otro ya cambió de documento: 422 igual, sin id.
	delete(m.clientes, otro.ID)
	otro.Documento.Numero = "20100047218"
	_, err = s.Crear(t.Context(), vendedor, datos("6", ruc))
	duplicado(t, err, uuid.Nil)
}

func TestModificar(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	ctx := t.Context()
	a, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	b, _ := s.Crear(ctx, vendedor, datos("1", "12345678"))

	if _, err := s.Modificar(ctx, vendedor, uuid.New(), 1, datos("1", "87654321")); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if _, err := s.Modificar(ctx, vendedor, a.ID, 9, datos("6", ruc)); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	_, err := s.Modificar(ctx, vendedor, b.ID, 1, datos("6", ruc)) // L1 también al modificar
	duplicado(t, err, a.ID)
	_, err = s.Modificar(ctx, vendedor, b.ID, 1, datos("1", "1234567"))
	invalido(t, err, "numeroDocumento")

	con := m.clientes[a.ID]
	con.Credito.Linea = 100
	con.Condicion.Condicion = dominio.NoHabido
	m.clientes[a.ID] = con
	if _, err := s.Modificar(ctx, vendedor, a.ID, 9, datos("6", "20100047218")); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal("la versión se mira antes que el permiso:", err)
	}
	if _, err := s.Modificar(ctx, vendedor, a.ID, 1, datos("6", "20100047218")); !errors.Is(err, dominio.ErrRequiereCredito) {
		t.Fatal(err)
	}
	if n, err := s.Modificar(ctx, vendedor, a.ID, 1, datos("6", " 20131312955")); err != nil || n.Condicion.Condicion != dominio.NoHabido {
		t.Fatal("mismo documento normalizado:", n, err)
	}
	n, err := s.Modificar(ctx, admin, a.ID, 2, datos("6", "20100047218"))
	if err != nil || n.Version != 3 || n.Condicion.Condicion != dominio.Desconocido || m.actor != "adm" {
		t.Fatalf("%+v %v", n, err)
	}
	if e := m.eventos[len(m.eventos)-1]; e.Tipo != aplicacion.TipoClienteActualizado || e.Version != 3 {
		t.Fatalf("%+v", e)
	}
}

func TestCambiarEstado(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	for i, activo := range []bool{true, false, false, true} { // 2 cambios
		if err := s.CambiarEstado(ctx, vendedor, c.ID, activo); err != nil {
			t.Fatal(i, err)
		}
	}
	if len(m.eventos) != 3 || m.clientes[c.ID].Version != 3 || !m.clientes[c.ID].Activo {
		t.Fatalf("%d eventos, %+v", len(m.eventos), m.clientes[c.ID])
	}
	if err := s.CambiarEstado(ctx, vendedor, uuid.New(), false); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}

	// R381: migrado con el documento inválido.
	mal := dominio.NuevoCliente(uuid.New(), datos("1", "1234567"))
	mal.Activo = false
	m.clientes[mal.ID] = mal
	invalido(t, s.CambiarEstado(ctx, vendedor, mal.ID, true), "numeroDocumento")
	if _, err := s.Modificar(ctx, vendedor, mal.ID, 1, datos("1", "12345678")); err != nil {
		t.Fatal(err)
	}
	if err := s.CambiarEstado(ctx, vendedor, mal.ID, true); err != nil {
		t.Fatal(err)
	}
}

func TestClientesVarios(t *testing.T) {
	m := nueva()
	s := aplicacion.NuevoServicio(m)
	ctx := t.Context()
	for range 2 {
		if err := aplicacion.CrearClientesVarios(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if len(m.clientes) != 1 || len(m.eventos) != 1 || m.eventos[0].Tipo != aplicacion.TipoClienteRegistrado || m.actor != aplicacion.ActorSistema {
		t.Fatalf("%+v %+v", m.clientes, m.eventos)
	}
	v, err := s.PorDocumento(ctx, dominio.Documento{Tipo: "0", Numero: "-"})
	if err != nil || !v.EsVarios {
		t.Fatal(v, err)
	}
	// Inmutable, sea cual sea la versión o el permiso.
	if _, err := s.Modificar(ctx, admin, v.ID, 9, datos("1", "12345678")); !errors.Is(err, dominio.ErrInmutable) {
		t.Fatal(err)
	}
	if err := s.CambiarEstado(ctx, admin, v.ID, false); !errors.Is(err, dominio.ErrInmutable) {
		t.Fatal(err)
	}
	if len(m.eventos) != 1 {
		t.Fatal("un rechazo publicó")
	}
}

func TestVistaCliente(t *testing.T) {
	c := dominio.NuevoCliente(uuid.New(), datos("6", ruc))
	hora := time.Date(2026, 12, 22, 10, 4, 5, 0, time.FixedZone("PET", -5*3600))
	c.Condicion = dominio.DatosCondicion{Condicion: dominio.Habido, ConsultadaEn: &hora}
	c.Credito = dominio.Credito{Linea: 150000, Usado: 32050}
	v := aplicacion.VistaCliente(c)
	if v.Correos == nil || v.CondicionConsultadaEn.Location() != time.UTC || v.Credito.Disponible != "1179.50" || v.Credito.Bloqueado || v.Credito.MotivoBloqueo != nil {
		t.Fatalf("%+v", v)
	}
	c.Condicion.Condicion = dominio.NoHabido
	if v = aplicacion.VistaCliente(c); !v.Credito.Bloqueado || *v.Credito.MotivoBloqueo != "NO_HABIDO" || v.Credito.Disponible != "0" || v.Credito.BloqueoManual {
		t.Fatalf("%+v", v.Credito)
	}
}
