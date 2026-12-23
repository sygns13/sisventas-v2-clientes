package aplicacion_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
)

// Parte de memoria (clientes_test.go) para la condición SUNAT: un solo tenant.

func (m *memoria) ContribuyenteEnCache(_ context.Context, ruc string, desde time.Time) (*dominio.Contribuyente, error) {
	if x, ok := m.cache[ruc]; ok && x.ConsultadoEn.After(desde) {
		return &x, nil
	}
	return nil, m.fallo["cache"]
}

func (m *memoria) GuardarContribuyente(_ context.Context, x dominio.Contribuyente) error {
	if err := m.fallo["guardar cache"]; err != nil {
		return err
	}
	m.cache[x.RUC] = x
	return nil
}

func (m *memoria) PurgarCache(_ context.Context, antes time.Time) error {
	for k, x := range m.cache {
		if x.ConsultadoEn.Before(antes) {
			delete(m.cache, k)
		}
	}
	return nil
}

func (m *memoria) TenantsPorConsultar(ctx context.Context, hasta time.Time) ([]uuid.UUID, error) {
	if p, _ := m.ConsultasPendientes(ctx, hasta, 1); len(p) == 0 {
		return nil, m.fallo["tenants"]
	}
	return []uuid.UUID{tenantUno}, nil
}

func (m *memoria) TenantsConCredito(context.Context) ([]uuid.UUID, error) {
	return []uuid.UUID{tenantUno}, m.fallo["tenants"]
}

func (m *memoria) TareaHecha(_ context.Context, n string, dia time.Time) (bool, error) {
	u, ok := m.tareas[n]
	return ok && !u.Before(dia), nil
}

func (m *memoria) MarcarTarea(_ context.Context, n string, dia time.Time) error {
	m.tareas[n] = dia
	return nil
}

func (m *memoria) GuardarCondicion(_ context.Context, c dominio.Cliente) error {
	return m.escribir(c, m.actor)
}

func (m *memoria) ConsultasPendientes(_ context.Context, hasta time.Time, limite int) (out []aplicacion.ConsultaPendiente, _ error) {
	for _, c := range m.clientes {
		if c.Consulta.En != nil && !c.Consulta.En.After(hasta) {
			out = append(out, aplicacion.ConsultaPendiente{ClienteID: c.ID, RUC: c.Documento.Numero})
		}
	}
	slices.SortFunc(out, func(a, b aplicacion.ConsultaPendiente) int {
		return m.clientes[a.ClienteID].Consulta.En.Compare(*m.clientes[b.ClienteID].Consulta.En)
	})
	return out[:min(len(out), limite)], nil
}

func (m *memoria) ProgramarConsultas(_ context.Context, en time.Time) (n int, _ error) {
	for id, c := range m.clientes {
		if c.Documento.EsRUC() && c.Credito.Linea > 0 && c.Consulta.En == nil {
			c.Consulta = dominio.Consulta{En: &en}
			m.clientes[id] = c
			n++
		}
	}
	return n, m.fallo["programar"]
}

var tenantUno = uuid.MustParse("0190a000-0000-7000-8000-000000000001")

// padron: proveedor doble. Falla la prueba si lo llaman dentro de una transacción.
type padron struct {
	t         *testing.T
	m         *memoria
	condicion dominio.CondicionSunat
	err       error
	antes     func() // mientras "consulta"
	n         int
	plazo     time.Duration // hasta el deadline recibido; 0 = sin deadline
	reloj     *time.Time
}

func (p *padron) Configurada() bool { return true }

func (p *padron) Consultar(ctx context.Context, ruc string) (dominio.Contribuyente, error) {
	if p.m.enTx {
		p.t.Error("consulta externa dentro de una transacción")
	}
	p.n++
	p.plazo = 0
	if d, ok := ctx.Deadline(); ok {
		p.plazo = time.Until(d)
	}
	if p.antes != nil {
		p.antes()
	}
	if p.err != nil {
		return dominio.Contribuyente{}, p.err
	}
	return dominio.Contribuyente{RUC: ruc, RazonSocial: "ACME", Condicion: p.condicion, Estado: new("ACTIVO"), ConsultadoEn: *p.reloj}, nil
}

// conPadron arma el servicio con un proveedor doble y un reloj que mueve la prueba.
func conPadron(t *testing.T) (*memoria, *padron, *aplicacion.Servicio, *time.Time) {
	ahora := time.Date(2026, 12, 23, 15, 0, 0, 0, time.UTC) // 10:00 en Lima
	m := nueva()
	p := &padron{t: t, m: m, condicion: dominio.Habido, reloj: &ahora}
	return m, p, aplicacion.NuevoServicio(m, aplicacion.ConConsulta(p), aplicacion.ConReloj(func() time.Time { return ahora })), &ahora
}

func TestCrear_NoEsperaAlProveedor(t *testing.T) {
	m, p, s, ahora := conPadron(t)
	c, err := s.Crear(t.Context(), vendedor, datos("6", ruc))
	if err != nil || c.Condicion.Condicion != dominio.Desconocido || c.Consulta.En == nil || p.n != 0 {
		t.Fatalf("%+v %v (%d consultas)", c, err, p.n)
	}
	// Con el RUC en la caché nace con su condición y sin consulta pendiente.
	m.cache["20100047218"] = dominio.Contribuyente{RUC: "20100047218", Condicion: dominio.NoHabido, ConsultadoEn: ahora.Add(-23 * time.Hour)}
	if c, err = s.Crear(t.Context(), vendedor, datos("6", "20100047218")); err != nil || c.Condicion.Condicion != dominio.NoHabido || c.Consulta.En != nil {
		t.Fatalf("%+v %v", c, err)
	}
	m.fallo["cache"] = errors.New("bd")
	if _, err = s.Crear(t.Context(), vendedor, datos("6", "20100070970")); err == nil {
		t.Fatal("ignoró un error de la BD")
	}
}

func TestModificar_CambioDeRUCPideConsulta(t *testing.T) {
	m, _, s, ahora := conPadron(t)
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("1", "12345678"))
	if c.Consulta.En != nil {
		t.Fatal("un DNI no se consulta")
	}
	c, err := s.Modificar(ctx, vendedor, c.ID, 1, datos("6", ruc))
	if err != nil || c.Consulta.En == nil {
		t.Fatalf("%+v %v", c, err)
	}
	// Mismo RUC: la consulta pendiente sigue como estaba.
	previa := *c.Consulta.En
	*ahora = ahora.Add(time.Hour)
	if c, err = s.Modificar(ctx, vendedor, c.ID, 2, datos("6", ruc)); err != nil || !c.Consulta.En.Equal(previa) {
		t.Fatalf("%+v %v", c, err)
	}
	if c, err = s.Modificar(ctx, vendedor, c.ID, 3, datos("1", "12345678")); err != nil || m.clientes[c.ID].Consulta.En != nil {
		t.Fatalf("%+v %v", c, err)
	}
}

func TestContribuyente(t *testing.T) {
	m, p, s, ahora := conPadron(t)
	ctx := t.Context()
	x, err := s.Contribuyente(ctx, " 2013 1312955 ")
	if err != nil || x.RUC != ruc || p.n != 1 || p.plazo <= 0 || p.plazo > aplicacion.PlazoPrellenado {
		t.Fatalf("%+v %v %+v", x, err, p)
	}
	*ahora = ahora.Add(aplicacion.VigenciaCache - time.Second)
	if _, err = s.Contribuyente(ctx, ruc); err != nil || p.n != 1 {
		t.Fatal("no usó la caché", err, p.n)
	}
	*ahora = ahora.Add(2 * time.Second)
	if _, err = s.Contribuyente(ctx, ruc); err != nil || p.n != 2 {
		t.Fatal("usó la caché vencida", err, p.n)
	}
	// Con la caché caída el usuario igual recibe los datos.
	m.fallo["guardar cache"] = errors.New("bd")
	if x, err = s.Contribuyente(ctx, "20100047218"); err != nil || x.RazonSocial != "ACME" {
		t.Fatal(x, err)
	}
	p.err = aplicacion.ErrProveedor
	if _, err = s.Contribuyente(ctx, "20100070970"); !errors.Is(err, aplicacion.ErrProveedor) {
		t.Fatal(err)
	}
	_, err = s.Contribuyente(ctx, "20131312954")
	invalido(t, err, "ruc")
	if _, err = aplicacion.NuevoServicio(nueva()).Contribuyente(ctx, ruc); !errors.Is(err, aplicacion.ErrSinProveedor) {
		t.Fatal(err)
	}
}

func TestPedirCondicion(t *testing.T) {
	m, _, s, ahora := conPadron(t)
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	c.Consulta = dominio.Consulta{En: new(ahora.Add(time.Hour)), Intentos: 7}
	m.clientes[c.ID] = c
	if err := s.PedirCondicion(ctx, c.ID); err != nil || !m.clientes[c.ID].Consulta.En.Equal(*ahora) || m.clientes[c.ID].Consulta.Intentos != 0 || m.clientes[c.ID].Version != 1 || len(m.eventos) != 1 {
		t.Fatalf("%+v %v", m.clientes[c.ID], err)
	}
	dni, _ := s.Crear(ctx, vendedor, datos("1", "12345678"))
	if err := s.PedirCondicion(ctx, dni.ID); !errors.Is(err, dominio.ErrNoEsRUC) {
		t.Fatal(err)
	}
	if err := s.PedirCondicion(ctx, uuid.New()); !errors.Is(err, dominio.ErrNoEncontrado) {
		t.Fatal(err)
	}
	if err := aplicacion.NuevoServicio(m).PedirCondicion(ctx, c.ID); !errors.Is(err, aplicacion.ErrSinProveedor) {
		t.Fatal(err)
	}
}

func TestRegistrarCondicion(t *testing.T) {
	m, _, _, ahora := conPadron(t)
	s := aplicacion.NuevoServicio(m, aplicacion.ConReloj(func() time.Time { return *ahora })) // también sin proveedor
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	n, err := s.RegistrarCondicion(ctx, admin, c.ID, 1, "NO_HABIDO", new("activo"))
	if err != nil || n.Version != 2 || n.Condicion.Condicion != dominio.NoHabido || *n.Condicion.Fuente != dominio.FuenteManual ||
		n.Consulta.En != nil || m.actor != "adm" || len(m.eventos) != 2 { // R398: cancela la pendiente
		t.Fatalf("%+v %v", n, err)
	}
	a := m.audit[0]
	antes, despues := a.Antes.(aplicacion.CondicionAuditada), a.Despues.(aplicacion.CondicionAuditada)
	if len(m.audit) != 1 || a.Accion != aplicacion.AccionRegistrarCondicion || a.Actor != "adm" || antes.CondicionSunat != "DESCONOCIDO" ||
		antes.EstadoContribuyente != nil || despues.CondicionSunat != "NO_HABIDO" || *despues.EstadoContribuyente != "ACTIVO" {
		t.Fatalf("%+v", m.audit)
	}
	// Igual: solo la fecha (R394), pero revisa la versión.
	*ahora = ahora.Add(time.Hour)
	if n, err = s.RegistrarCondicion(ctx, admin, c.ID, 2, "NO_HABIDO", new("ACTIVO")); err != nil || n.Version != 2 || !m.clientes[c.ID].Condicion.ConsultadaEn.Equal(*ahora) {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err = s.RegistrarCondicion(ctx, admin, c.ID, 1, "HABIDO", nil); !errors.Is(err, dominio.ErrVersion) {
		t.Fatal(err)
	}
	_, err = s.RegistrarCondicion(ctx, admin, c.ID, 2, "NO_APLICA", nil)
	invalido(t, err, "condicionSunat")
	dni, _ := s.Crear(ctx, vendedor, datos("1", "12345678"))
	if _, err = s.RegistrarCondicion(ctx, admin, dni.ID, 1, "HABIDO", nil); !errors.Is(err, dominio.ErrNoEsRUC) {
		t.Fatal(err)
	}
	if len(m.audit) != 1 || len(m.eventos) != 3 {
		t.Fatalf("%d auditorías, %d eventos", len(m.audit), len(m.eventos))
	}
	m.fallo["auditar"] = errors.New("bd")
	if _, err = s.RegistrarCondicion(ctx, admin, c.ID, 2, "HABIDO", nil); err == nil || len(m.eventos) != 3 {
		t.Fatal("publicó sin auditar")
	}
}

func TestProcesarConsultas(t *testing.T) {
	m, p, s, ahora := conPadron(t)
	ctx := t.Context()
	c, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	ver := func() dominio.Cliente { return m.clientes[c.ID] }
	ciclo := func(want aplicacion.ReporteConsultas) {
		t.Helper()
		if rep, err := s.ProcesarConsultas(ctx); err != nil || rep != want {
			t.Fatalf("%+v %v, se esperaba %+v", rep, err, want)
		}
	}

	// Caído: sigue DESCONOCIDO y se reintenta con espera.
	p.err = aplicacion.ErrProveedor
	ciclo(aplicacion.ReporteConsultas{Fallidas: 1})
	ciclo(aplicacion.ReporteConsultas{}) // aún no toca
	*ahora = ahora.Add(time.Minute)
	// En pausa: no cuenta como intento.
	p.err = aplicacion.ErrProveedorEnPausa
	ciclo(aplicacion.ReporteConsultas{EnPausa: true})
	if x := ver(); x.Consulta.Intentos != 1 || x.Condicion.Condicion != dominio.Desconocido || x.Version != 1 {
		t.Fatalf("%+v", x)
	}
	// Vuelve: queda HABIDO, con evento, sin tocar quién lo modificó, y renueva la caché.
	p.err = nil
	ciclo(aplicacion.ReporteConsultas{Consultadas: 1, Cambiadas: 1})
	if x := ver(); x.Condicion.Condicion != dominio.Habido || x.Version != 2 || x.Consulta != (dominio.Consulta{}) || m.actor != "vend" || len(m.eventos) != 2 || len(m.audit) != 0 {
		t.Fatalf("%+v", x)
	}
	if x := ver(); x.Nombre != "Ana" || x.Direccion != nil { // R393
		t.Fatalf("pisó los datos del usuario: %+v", x)
	}
	if _, ok := m.cache[ruc]; !ok || p.plazo != 0 {
		t.Fatal("no renovó la caché, o el trabajador le puso plazo al turno")
	}
	// "Actualizar" no mira la caché (R396). Mismo resultado: solo la fecha.
	n := p.n
	*ahora = ahora.Add(time.Minute)
	_ = s.PedirCondicion(ctx, c.ID)
	ciclo(aplicacion.ReporteConsultas{Consultadas: 1})
	if x := ver(); p.n != n+1 || x.Version != 2 || !x.Condicion.ConsultadaEn.Equal(*ahora) || len(m.eventos) != 2 {
		t.Fatalf("%+v", x)
	}
	// El proveedor cae con un NO_HABIDO conocido: se conserva (R395).
	p.condicion = dominio.NoHabido
	_ = s.PedirCondicion(ctx, c.ID)
	ciclo(aplicacion.ReporteConsultas{Consultadas: 1, Cambiadas: 1})
	_ = s.PedirCondicion(ctx, c.ID)
	p.err = aplicacion.ErrProveedor
	ciclo(aplicacion.ReporteConsultas{Fallidas: 1})
	if x := ver(); x.Condicion.Condicion != dominio.NoHabido || x.MotivoBloqueo() != dominio.BloqueoNoHabido {
		t.Fatalf("%+v", x)
	}
	// No figura: DESCONOCIDO con fecha y sin reintento (R397).
	_ = s.PedirCondicion(ctx, c.ID)
	p.err = aplicacion.ErrNoFigura
	ciclo(aplicacion.ReporteConsultas{Consultadas: 1, NoFiguran: 1, Cambiadas: 1})
	if x := ver(); x.Condicion.Condicion != dominio.Desconocido || x.Condicion.ConsultadaEn == nil || x.Condicion.Estado != nil || x.Consulta.En != nil {
		t.Fatalf("%+v", x)
	}
	// Un RUC inválido (migrado) no gasta una consulta.
	x := ver()
	x.Documento.Numero, x.Consulta.En = "2013131295", ahora
	m.clientes[c.ID] = x
	n = p.n
	ciclo(aplicacion.ReporteConsultas{Consultadas: 1, NoFiguran: 1})
	if p.n != n {
		t.Fatal("consultó un RUC inválido")
	}
}

// Lo que hace el usuario mientras se consulta gana al resultado.
func TestProcesarConsultas_CambioDuranteLaConsulta(t *testing.T) {
	for nombre, cambio := range map[string]func(s *aplicacion.Servicio, id uuid.UUID) error{
		"registro manual": func(s *aplicacion.Servicio, id uuid.UUID) error {
			_, err := s.RegistrarCondicion(t.Context(), admin, id, 1, "NO_HABIDO", nil)
			return err
		},
		"otro documento": func(s *aplicacion.Servicio, id uuid.UUID) error {
			_, err := s.Modificar(t.Context(), admin, id, 1, datos("6", "20100047218"))
			return err
		},
	} {
		t.Run(nombre, func(t *testing.T) {
			m, p, s, _ := conPadron(t)
			c, _ := s.Crear(t.Context(), vendedor, datos("6", ruc))
			p.antes = func() {
				if err := cambio(s, c.ID); err != nil {
					t.Fatal(err)
				}
			}
			rep, err := s.ProcesarConsultas(t.Context())
			if x := m.clientes[c.ID]; err != nil || rep.Cambiadas != 0 || x.Version != 2 || x.Condicion.Condicion == dominio.Habido {
				t.Fatalf("%+v %+v %v", rep, x, err)
			}
		})
	}
}

func TestProcesarConsultas_Errores(t *testing.T) {
	m, p, s, _ := conPadron(t)
	c, _ := s.Crear(t.Context(), vendedor, datos("6", ruc))
	if rep, err := aplicacion.NuevoServicio(m).ProcesarConsultas(t.Context()); err != nil || rep != (aplicacion.ReporteConsultas{}) {
		t.Fatal("sin proveedor no hace nada", rep, err)
	}
	// Al apagarse no cuenta el intento.
	ctx, cancel := context.WithCancel(t.Context())
	p.antes, p.err = cancel, context.Canceled
	if _, err := s.ProcesarConsultas(ctx); !errors.Is(err, context.Canceled) || m.clientes[c.ID].Consulta.Intentos != 0 {
		t.Fatal(err)
	}
	p.antes, p.err = nil, nil
	m.fallo["escribir"] = errors.New("bd")
	if _, err := s.ProcesarConsultas(t.Context()); !errors.Is(err, m.fallo["escribir"]) || len(m.eventos) != 1 {
		t.Fatal(err)
	}
}

func TestProgramarCicloDiario(t *testing.T) {
	m, _, s, ahora := conPadron(t)
	ctx := tenant.With(t.Context(), tenantUno)
	const hora = 3 * time.Hour
	con, _ := s.Crear(ctx, vendedor, datos("6", ruc))
	con, _ = s.AsignarCredito(ctx, admin, con.ID, 1, 100, false)
	sin, _ := s.Crear(ctx, vendedor, datos("6", "20100047218"))
	dni, _ := s.Crear(ctx, vendedor, datos("1", "12345678"))
	_, _ = s.AsignarCredito(ctx, admin, dni.ID, 1, 100, false)
	limpiar := func() {
		for id, c := range m.clientes {
			c.Consulta = dominio.Consulta{}
			m.clientes[id] = c
		}
	}
	limpiar()
	m.cache["viejo"] = dominio.Contribuyente{ConsultadoEn: ahora.Add(-25 * time.Hour)}
	paso := func(en time.Time, want int) {
		t.Helper()
		*ahora = en
		if n, err := s.ProgramarCicloDiario(ctx, hora); err != nil || n != want {
			t.Fatalf("%s: %d programadas, se esperaban %d, %v", en, n, want, err)
		}
	}
	lima := func(d, h, min int) time.Time { return time.Date(2026, 12, d, h, min, 0, 0, aplicacion.Lima) }

	paso(lima(23, 2, 59), 0)
	paso(lima(23, 10, 0), 1) // estaba caído a las 03:00: lo recupera
	if m.clientes[con.ID].Consulta.En == nil || m.clientes[sin.ID].Consulta.En != nil || m.clientes[dni.ID].Consulta.En != nil || len(m.cache) != 0 {
		t.Fatal("programó de más o no purgó la caché")
	}
	limpiar()
	paso(lima(23, 23, 59), 0) // una vez al día, en día de Lima (ya es 24 en UTC)
	paso(lima(24, 2, 59), 0)
	// Si falla a medias, el día no se marca y se repite.
	m.fallo["programar"] = errors.New("bd")
	*ahora = lima(24, 3, 0)
	if _, err := s.ProgramarCicloDiario(ctx, hora); !errors.Is(err, m.fallo["programar"]) {
		t.Fatal(err)
	}
	delete(m.fallo, "programar")
	limpiar()
	paso(lima(24, 3, 1), 1)
}
