package httpapi_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/httpx"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	httpapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/http"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// doble de los casos de uso: devuelve err y recuerda la última llamada.
type doble struct {
	err     error
	actor   aplicacion.Actor
	version int
	datos   dominio.DatosCliente
	activo  bool
	linea   dominio.Dinero
	n       int

	condicion string
	estado    *string
}

func (d *doble) AsignarCredito(_ context.Context, a aplicacion.Actor, id uuid.UUID, v int, linea dominio.Dinero, bloqueado bool) (dominio.Cliente, error) {
	d.actor, d.version, d.linea, d.activo, d.n = a, v, linea, bloqueado, d.n+1
	c := dominio.NuevoCliente(id, dominio.DatosCliente{})
	c.Version, c.Credito.Linea, c.Credito.BloqueoManual = v+1, linea, bloqueado
	return c, d.err
}

func (d *doble) Crear(_ context.Context, a aplicacion.Actor, x dominio.DatosCliente) (dominio.Cliente, error) {
	d.actor, d.datos, d.n = a, x, d.n+1
	return dominio.NuevoCliente(uuid.MustParse(idFijo), x), d.err
}

func (d *doble) Modificar(_ context.Context, a aplicacion.Actor, id uuid.UUID, v int, x dominio.DatosCliente) (dominio.Cliente, error) {
	d.actor, d.version, d.datos, d.n = a, v, x, d.n+1
	c := dominio.NuevoCliente(id, x)
	c.Version = v + 1
	return c, d.err
}

func (d *doble) CambiarEstado(_ context.Context, a aplicacion.Actor, _ uuid.UUID, activo bool) error {
	d.actor, d.activo, d.n = a, activo, d.n+1
	return d.err
}

func (d *doble) RegistrarCondicion(_ context.Context, a aplicacion.Actor, id uuid.UUID, v int, condicion string, estado *string) (dominio.Cliente, error) {
	d.actor, d.version, d.condicion, d.estado, d.n = a, v, condicion, estado, d.n+1
	c := dominio.NuevoCliente(id, dominio.DatosCliente{})
	c.Version, c.Condicion.Condicion = v+1, dominio.CondicionSunat(condicion)
	return c, d.err
}

func (d *doble) PedirCondicion(context.Context, uuid.UUID) error {
	d.n++
	return d.err
}

func (d *doble) Contribuyente(_ context.Context, ruc string) (dominio.Contribuyente, error) {
	d.n++
	return dominio.Contribuyente{RUC: ruc, RazonSocial: "ACME", Condicion: dominio.Habido, ConsultadoEn: time.Unix(0, 0)}, d.err
}

const (
	idFijo = "01938f00-0000-7000-8000-0000000c0042"
	cuerpo = `{"tipoDocumento":"1","numeroDocumento":"12345678","nombre":"Ana"}`
)

func sinIdem(h http.Handler) http.Handler { return h }

func montar(t *testing.T) (*doble, *authkit.IdP, http.Handler) {
	t.Helper()
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	d := &doble{}
	return d, idp, httpx.Handler(httpx.Config{}, httpapi.Rutas(httpapi.Opciones{
		Autenticacion: auth.HTTPMiddleware(v), Idempotencia: sinIdem, Clientes: d, GraphQL: http.NotFoundHandler(),
	}))
}

func pedir(t *testing.T, h http.Handler, metodo, ruta, token, cuerpo string, cab ...string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), metodo, httpapi.Prefijo+ruta, strings.NewReader(cuerpo))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(cab); i += 2 {
		req.Header.Set(cab[i], cab[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// Todo lo que cuelga de /api/clientes exige JWT válido, empresa activa y, en
// los comandos, clientes:editar; también lo inexistente (404) y lo no admitido (405).
func TestRutas_Acceso(t *testing.T) {
	d, idp, h := montar(t)
	usuario := func(rol string) string { return idp.Firmar(idp.Usuario(testkit.TenantA, rol)) }
	for nombre, c := range map[string]struct {
		metodo, ruta, token string
		want                int
	}{
		"sin token":              {"POST", "/clientes", "", 401},
		"sin token, inexistente": {"GET", "/nada", "", 401},
		"clave no publicada":     {"POST", "/clientes", idp.FirmarNoPublicada(idp.Usuario(testkit.TenantA, "vendedor")), 401},
		"platform-admin":         {"POST", "/clientes", idp.Firmar(idp.Plataforma()), 403},
		"almacenero":             {"POST", "/clientes", usuario("almacenero"), 403},
		"reportes":               {"POST", "/clientes/" + idFijo + "/desactivar", usuario("reportes-lectura"), 403},
		"vendedor":               {"POST", "/clientes", usuario("vendedor"), 201},
		"cajero":                 {"POST", "/clientes", usuario("cajero"), 201},
		"inexistente":            {"GET", "/nada", usuario("vendedor"), 404},
		"lectura por REST":       {"GET", "/clientes", usuario("vendedor"), 405},
		"nada se borra (CLI-R5)": {"DELETE", "/clientes/" + idFijo, usuario("empresa-owner"), 405},
	} {
		t.Run(nombre, func(t *testing.T) {
			d.n = 0
			if rec := pedir(t, h, c.metodo, c.ruta, c.token, cuerpo); rec.Code != c.want || (d.n == 1) != (c.want == 201) {
				t.Fatalf("estado %d (%d llamadas), se esperaba %d: %s", rec.Code, d.n, c.want, rec.Body)
			}
		})
	}
}

func TestRutas_Peticion(t *testing.T) {
	d, idp, h := montar(t)
	vend, adm := idp.Firmar(idp.Usuario(testkit.TenantA, "vendedor")), idp.Firmar(idp.Usuario(testkit.TenantA, "empresa-admin"))
	uno := "/clientes/" + idFijo

	rec := pedir(t, h, "POST", "/clientes", vend, cuerpo)
	if rec.Header().Get("Location") != httpapi.Prefijo+uno || rec.Header().Get("ETag") != `"1"` || d.actor.Credito || d.actor.Sub == "" {
		t.Fatalf("%v %+v", rec.Header(), d.actor)
	}
	rec = pedir(t, h, "PUT", uno, adm, cuerpo, "If-Match", `"3"`)
	if rec.Code != 200 || rec.Header().Get("ETag") != `"4"` || d.version != 3 || !d.actor.Credito {
		t.Fatalf("%d %v %+v", rec.Code, rec.Header(), d)
	}
	if rec = pedir(t, h, "POST", uno+"/activar", vend, ""); rec.Code != 204 || !d.activo {
		t.Fatal(rec.Code, d.activo)
	}
	if rec = pedir(t, h, "POST", uno+"/desactivar", vend, ""); rec.Code != 204 || d.activo {
		t.Fatal(rec.Code, d.activo)
	}

	d.n = 0
	for nombre, c := range map[string]struct {
		metodo, ruta, cuerpo, ifMatch string
		want                          int
		contiene                      string
	}{
		"JSON roto":              {"POST", "/clientes", `{`, "", 400, ""},
		"dos objetos":            {"POST", "/clientes", cuerpo + cuerpo, "", 400, ""},
		"sin obligatorios":       {"POST", "/clientes", `{}`, "", 422, "numeroDocumento"},
		"tenant en el cuerpo":    {"POST", "/clientes", `{"empresaId":1}`, "", 422, `"empresaId"`},
		"crédito en el cuerpo":   {"POST", "/clientes", `{"credito":{}}`, "", 422, `"credito"`},
		"tipo de dato":           {"POST", "/clientes", `{"correos":[1]}`, "", 422, `"correos"`},
		"cuerpo enorme":          {"POST", "/clientes", `{"nombre":"` + strings.Repeat("a", 70<<10) + `"}`, "", 413, ""},
		"PUT sin If-Match":       {"PUT", uno, cuerpo, "", 400, "If-Match"},
		"If-Match sin comillas":  {"PUT", uno, cuerpo, "3", 400, "If-Match"},
		"id que no es UUID":      {"PUT", "/clientes/33", cuerpo, `"1"`, 404, ""},
		"estado con id inválido": {"POST", "/clientes/33/activar", "", "", 404, ""},
	} {
		t.Run(nombre, func(t *testing.T) {
			var cab []string
			if c.ifMatch != "" {
				cab = []string{"If-Match", c.ifMatch}
			}
			rec := pedir(t, h, c.metodo, c.ruta, vend, c.cuerpo, cab...)
			if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.contiene) || rec.Header().Get("Content-Type") != "application/problem+json" {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
		})
	}
	if d.n != 0 {
		t.Fatalf("%d peticiones inválidas llegaron al caso de uso", d.n)
	}
}

// Errores de dominio → RFC 9457.
func TestRutas_Errores(t *testing.T) {
	d, idp, h := montar(t)
	tok := idp.Firmar(idp.Usuario(testkit.TenantA, "vendedor"))
	for nombre, c := range map[string]struct {
		err         error
		want        int
		tiene, noHa string
	}{
		"validación":       {dominio.Validacion("numeroDocumento", "El RUC no es válido."), 422, "El RUC no es válido.", "clienteId"},
		"duplicado":        {&dominio.ErrDocumentoDuplicado{ClienteID: uuid.MustParse(idFijo)}, 422, `"clienteId":"` + idFijo + `"`, ""},
		"duplicado sin id": {&dominio.ErrDocumentoDuplicado{}, 422, "Ya existe un cliente con ese documento.", "clienteId"},
		"inmutable":        {dominio.ErrInmutable, 422, "Cliente inmutable", `"errors"`},
		"sin crédito":      {dominio.ErrRequiereCredito, 403, "permiso de crédito", ""},
		"no encontrado":    {dominio.ErrNoEncontrado, 404, "", ""},
		"versión":          {dominio.ErrVersion, 412, "", ""},
		"no es RUC":        {dominio.ErrNoEsRUC, 422, "no es un RUC", `"errors"`},
		"no figura":        {aplicacion.ErrNoFigura, 404, "padrón", ""},
		"sin proveedor":    {aplicacion.ErrSinProveedor, 503, "no está configurada", ""},
		"proveedor caído":  {fmt.Errorf("%w: http_500", aplicacion.ErrProveedor), 503, "a mano", "http_500"},
		"en pausa":         {aplicacion.ErrProveedorEnPausa, 503, "a mano", ""},
		"interno":          {errors.New("detalle interno"), 500, "", "detalle interno"},
	} {
		t.Run(nombre, func(t *testing.T) {
			d.err = c.err
			rec := pedir(t, h, "PUT", "/clientes/"+idFijo, tok, cuerpo, "If-Match", `"1"`)
			if rec.Code != c.want || !strings.Contains(rec.Body.String(), c.tiene) || c.noHa != "" && strings.Contains(rec.Body.String(), c.noHa) {
				t.Fatalf("%d %s", rec.Code, rec.Body)
			}
		})
	}
}

// PUT …/credito exige clientes:credito (owner y admin; 05 §5.1).
func TestRutas_Credito(t *testing.T) {
	d, idp, h := montar(t)
	ruta := "/clientes/" + idFijo + "/credito"
	const bien = `{"lineaCredito":"1500.5","creditoBloqueado":true}`
	for rol, want := range map[string]int{
		"empresa-owner": 200, "empresa-admin": 200, "vendedor": 403, "cajero": 403, "almacenero": 403, "reportes-lectura": 403,
	} {
		d.n = 0
		rec := pedir(t, h, "PUT", ruta, idp.Firmar(idp.Usuario(testkit.TenantA, rol)), bien, "If-Match", `"3"`)
		if rec.Code != want || (d.n == 1) != (want == 200) {
			t.Errorf("%s: %d %s", rol, rec.Code, rec.Body)
		}
	}
	if rec := pedir(t, h, "PUT", ruta, "", bien, "If-Match", `"3"`); rec.Code != 401 {
		t.Errorf("sin token: %d", rec.Code)
	}
	adm := idp.Firmar(idp.Usuario(testkit.TenantA, "empresa-admin"))
	rec := pedir(t, h, "PUT", ruta, adm, bien, "If-Match", `"3"`)
	if rec.Code != 200 || rec.Header().Get("ETag") != `"4"` || d.version != 3 || d.linea != 150050 || !d.activo || d.actor.Sub == "" ||
		!strings.Contains(rec.Body.String(), `"linea":"1500.50"`) {
		t.Fatalf("%d %v %s", rec.Code, rec.Header(), rec.Body)
	}

	d.n = 0
	for nombre, c := range map[string]struct {
		ruta, cuerpo, ifMatch string
		want                  int
		contiene              string
	}{
		"sin If-Match":      {ruta, bien, "", 400, "If-Match"},
		"JSON roto":         {ruta, `{`, `"1"`, 400, ""},
		"vacío":             {ruta, `{}`, `"1"`, 422, `"creditoBloqueado":["Es obligatorio."],"lineaCredito":["Es obligatorio."]`},
		"línea negativa":    {ruta, `{"lineaCredito":"-1","creditoBloqueado":false}`, `"1"`, 422, `"lineaCredito"`},
		"tres decimales":    {ruta, `{"lineaCredito":"1.005","creditoBloqueado":false}`, `"1"`, 422, `"lineaCredito"`},
		"número JSON":       {ruta, `{"lineaCredito":1500,"creditoBloqueado":false}`, `"1"`, 422, `"lineaCredito"`},
		"usado no se pone":  {ruta, `{"lineaCredito":"1","creditoBloqueado":false,"usado":"0"}`, `"1"`, 422, `"usado"`},
		"id que no es UUID": {"/clientes/33/credito", bien, `"1"`, 404, ""},
	} {
		var cab []string
		if c.ifMatch != "" {
			cab = []string{"If-Match", c.ifMatch}
		}
		if rec := pedir(t, h, "PUT", c.ruta, adm, c.cuerpo, cab...); rec.Code != c.want || !strings.Contains(rec.Body.String(), c.contiene) {
			t.Errorf("%s: %d %s", nombre, rec.Code, rec.Body)
		}
	}
	if d.n != 0 {
		t.Fatalf("%d peticiones inválidas llegaron al caso de uso", d.n)
	}
}

// Condición SUNAT (H-CLI-03): permisos, petición y respuesta.
func TestRutas_Condicion(t *testing.T) {
	d, idp, h := montar(t)
	uno := "/clientes/" + idFijo + "/condicion-sunat"
	const bien = `{"condicionSunat":"NO_HABIDO","estadoContribuyente":"ACTIVO"}`
	todos := []string{"empresa-owner", "empresa-admin", "vendedor", "cajero", "almacenero", "reportes-lectura"}
	for _, c := range []struct {
		metodo, ruta string
		ok, pasan    int // estado, y cuántos roles de todos lo tienen
	}{
		{"PUT", uno, 200, 2}, {"POST", uno + "/actualizar", 202, 4}, {"GET", "/contribuyentes/20131312955", 200, 4},
	} {
		for i, rol := range todos {
			d.n = 0
			want := c.ok
			if i >= c.pasan {
				want = 403
			}
			rec := pedir(t, h, c.metodo, c.ruta, idp.Firmar(idp.Usuario(testkit.TenantA, rol)), bien, "If-Match", `"3"`)
			if rec.Code != want || (d.n == 1) != (want == c.ok) {
				t.Errorf("%s %s como %s: %d %s", c.metodo, c.ruta, rol, rec.Code, rec.Body)
			}
		}
		if rec := pedir(t, h, c.metodo, c.ruta, "", bien, "If-Match", `"3"`); rec.Code != 401 {
			t.Errorf("%s sin token: %d", c.ruta, rec.Code)
		}
	}

	adm := idp.Firmar(idp.Usuario(testkit.TenantA, "empresa-admin"))
	rec := pedir(t, h, "PUT", uno, adm, bien, "If-Match", `"3"`)
	if rec.Header().Get("ETag") != `"4"` || d.version != 3 || d.condicion != "NO_HABIDO" || *d.estado != "ACTIVO" || d.actor.Sub == "" ||
		!strings.Contains(rec.Body.String(), `"condicionSunat":"NO_HABIDO"`) {
		t.Fatalf("%v %s %+v", rec.Header(), rec.Body, d)
	}
	rec = pedir(t, h, "GET", "/contribuyentes/20131312955", adm, "")
	const want = `{"ruc":"20131312955","razonSocial":"ACME","direccion":null,"ubigeo":null,"condicionSunat":"HABIDO","estadoContribuyente":null,"consultadoEn":"1970-01-01T00:00:00Z"}`
	if rec.Body.String() != want || rec.Header().Get("ETag") != "" {
		t.Fatalf("%v %s", rec.Header(), rec.Body)
	}

	d.n = 0
	for nombre, c := range map[string]struct {
		metodo, ruta, cuerpo, ifMatch string
		want                          int
		contiene                      string
	}{
		"sin If-Match":       {"PUT", uno, bien, "", 400, "If-Match"},
		"JSON roto":          {"PUT", uno, `{`, `"1"`, 400, ""},
		"vacío":              {"PUT", uno, `{}`, `"1"`, 422, `"condicionSunat":["Es obligatorio."]`},
		"fuente no se pone":  {"PUT", uno, `{"condicionSunat":"HABIDO","fuente":"API"}`, `"1"`, 422, `"fuente"`},
		"id que no es UUID":  {"PUT", "/clientes/33/condicion-sunat", bien, `"1"`, 404, ""},
		"actualizar, sin id": {"POST", "/clientes/33/condicion-sunat/actualizar", "", "", 404, ""},
	} {
		var cab []string
		if c.ifMatch != "" {
			cab = []string{"If-Match", c.ifMatch}
		}
		if rec := pedir(t, h, c.metodo, c.ruta, adm, c.cuerpo, cab...); rec.Code != c.want || !strings.Contains(rec.Body.String(), c.contiene) {
			t.Errorf("%s: %d %s", nombre, rec.Code, rec.Body)
		}
	}
	if d.n != 0 {
		t.Fatalf("%d peticiones inválidas llegaron al caso de uso", d.n)
	}
}

func TestRutas_OpcionesObligatorias(t *testing.T) {
	for i, opt := range []httpapi.Opciones{
		{}, {Autenticacion: sinIdem}, {Autenticacion: sinIdem, Idempotencia: sinIdem},
		{Autenticacion: sinIdem, Idempotencia: sinIdem, Clientes: &doble{}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("caso %d: se esperaba pánico", i)
				}
			}()
			httpapi.Rutas(opt)
		}()
	}
}
