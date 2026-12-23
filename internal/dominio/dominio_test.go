package dominio

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/sygns13/sisventas-v2-libs-go/peru"
)

const ruc = "20131312955"

// Filas del catálogo 06 que usan las pruebas (catalogos/sunat-06).
var tipos = map[string]*peru.Tipo{
	"0": {Codigo: "0"},
	"1": {Codigo: "1", LongitudMin: new(8), LongitudMax: new(8), SoloDigitos: true},
	"4": {Codigo: "4", LongitudMax: new(12)},
	"6": {Codigo: "6", LongitudMin: new(11), LongitudMax: new(11), SoloDigitos: true},
	"7": {Codigo: "7", LongitudMax: new(12)},
}

func datos(tipo, numero string) DatosCliente {
	return DatosCliente{Documento: Documento{tipo, numero}, Nombre: "Ana"}
}

func campos(errs Errores) string {
	var c []string
	for k := range errs {
		c = append(c, k)
	}
	slices.Sort(c)
	return strings.Join(c, " ")
}

// CLI-R2: formato por tipo, después de normalizar (R371).
func TestDocumento(t *testing.T) {
	for _, c := range []struct{ tipo, numero, normal, campos, msg string }{
		{"6", " 2013 1312955 ", ruc, "", ""},
		{"6", "2013131295", "2013131295", "numeroDocumento", "El RUC debe tener 11 dígitos."},
		{"6", "2013131295X", "2013131295X", "numeroDocumento", "El RUC debe tener 11 dígitos."},
		{"6", "20131312954", "20131312954", "numeroDocumento", "El RUC no es válido."},
		{"6", "30131312955", "30131312955", "numeroDocumento", "El RUC no es válido."},
		{"1", "12345678", "12345678", "", ""},
		{"1", "1234567", "1234567", "numeroDocumento", "El DNI debe tener 8 dígitos."},
		{"4", "ab 123", "AB123", "", ""},
		{"4", "AB-123", "AB-123", "numeroDocumento", msgCaracteres},
		{"7", "1234567890123", "1234567890123", "numeroDocumento", "No tiene la cantidad de caracteres de ese tipo de documento."},
		{"0", "12-3456789", "12-3456789", "", ""},
		{VariosTipo, VariosNumero, "-", "numeroDocumento", msgCaracteres}, // CLI-R4: nadie lo registra a mano
		{"1", "  ", "", "numeroDocumento", msgObligatorio},
		{"Z", "1", "1", "tipoDocumento", ""},
		{"", "", "", "numeroDocumento tipoDocumento", msgObligatorio},
	} {
		d := Documento{c.tipo, c.numero}.Normalizar()
		errs := d.Validar(tipos[d.Tipo])
		if d.Numero != c.normal || campos(errs) != c.campos {
			t.Errorf("%q %q: %q con errores %v", c.tipo, c.numero, d.Numero, errs)
		}
		if c.msg != "" && errs["numeroDocumento"][0] != c.msg {
			t.Errorf("%q %q: %v", c.tipo, c.numero, errs)
		}
	}
}

func TestDatosCliente(t *testing.T) {
	d := DatosCliente{
		Documento: Documento{"1", "12345678"}, Nombre: " Ana ", NombreComercial: new(" "), Direccion: new(" Av. Grau 1 "),
		Ubigeo: new("150101"), Correos: []string{" a@b.pe "}, Telefono: new(""),
	}.Normalizar()
	if d.Nombre != "Ana" || d.NombreComercial != nil || *d.Direccion != "Av. Grau 1" || d.Telefono != nil || d.Correos[0] != "a@b.pe" {
		t.Fatalf("%+v", d)
	}
	if errs := d.Validar(tipos["1"]); len(errs) != 0 {
		t.Fatal(errs)
	}
	if n := datos("1", "12345678").Normalizar(); n.Correos == nil {
		t.Fatal("correos nil: el JSON sería null")
	}

	largo := strings.Repeat("ñ", 501)
	for campo, cambiar := range map[string]func(*DatosCliente){
		"nombre":                 func(d *DatosCliente) { d.Nombre = "" },
		"nombre nombreComercial": func(d *DatosCliente) { d.Nombre, d.NombreComercial = largo, &largo },
		"direccion":              func(d *DatosCliente) { d.Direccion = new("a\x00b") },
		"telefono":               func(d *DatosCliente) { d.Telefono = new(strings.Repeat("9", 26)) },
		"ubigeo":                 func(d *DatosCliente) { d.Ubigeo = new("15010") },
		"correos":                func(d *DatosCliente) { d.Correos = []string{"a@b.pe", "b@b.pe", "c@b.pe", "d@b.pe"} },
	} {
		d := datos("1", "12345678").Normalizar()
		cambiar(&d)
		if errs := d.Validar(tipos["1"]); campos(errs) != campo {
			t.Errorf("%s: %v", campo, errs)
		}
	}
	for _, c := range []string{"", "a", "a@", "Ana <a@b.pe>", "a@b.pe, c@d.pe", "a b@c.pe", strings.Repeat("a", 250) + "@b.pe"} {
		d.Correos = []string{c}
		if campos(d.Validar(tipos["1"])) != "correos" {
			t.Errorf("correo %q aceptado", c)
		}
	}
	d.Correos = []string{"a@b.pe", "A@B.pe"}
	if campos(d.Validar(tipos["1"])) != "correos" {
		t.Error("correo repetido aceptado")
	}
	// El límite se cuenta en caracteres, no en bytes.
	d = datos("1", "12345678").Normalizar()
	d.Nombre = strings.Repeat("ñ", 500)
	if errs := d.Validar(tipos["1"]); len(errs) != 0 {
		t.Error(errs)
	}
}

// H-CLI-03: condición inicial; H-CLI-01: nace activo y sin crédito.
func TestNuevoCliente(t *testing.T) {
	id := uuid.New()
	for tipo, want := range map[string]CondicionSunat{"6": Desconocido, "1": NoAplica, "0": NoAplica} {
		c := NuevoCliente(id, datos(tipo, "x"))
		if c.Condicion.Condicion != want || !c.Activo || c.Version != 1 || c.EsVarios || c.MotivoBloqueo() != BloqueoSinLinea {
			t.Errorf("%s: %+v", tipo, c)
		}
	}
	v := NuevoClientesVarios(id)
	if !v.EsVarios || v.Documento != (Documento{"0", "-"}) || v.Condicion.Condicion != NoAplica || v.Correos == nil || v.Credito != (Credito{}) {
		t.Fatalf("%+v", v)
	}
}

func TestModificar(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc))
	c.Condicion = DatosCondicion{Condicion: NoHabido, Estado: new("ACTIVO"), ConsultadaEn: new(time.Now()), Fuente: new("API")}
	c.Activo = false

	// Mismo documento: conserva la condición y el estado.
	d := datos("6", ruc)
	d.Nombre = "Otro"
	n, err := c.Modificar(d, false)
	if err != nil || n.Nombre != "Otro" || n.Version != 2 || n.Condicion != c.Condicion || n.Activo {
		t.Fatalf("%+v %v", n, err)
	}

	// Otro documento: es otro contribuyente.
	for _, x := range []struct {
		d    DatosCliente
		want CondicionSunat
	}{{datos("6", "20100047218"), Desconocido}, {datos("1", "12345678"), NoAplica}} {
		n, err = c.Modificar(x.d, false)
		if err != nil || n.Condicion != (DatosCondicion{Condicion: x.want}) {
			t.Fatalf("%+v %v", n.Condicion, err)
		}
	}

	// R380: con línea exige clientes:credito, y la línea se conserva.
	c.Credito = Credito{Linea: 100, Usado: 50, BloqueoManual: true}
	if n, err = c.Modificar(datos("1", "12345678"), false); !errors.Is(err, ErrRequiereCredito) || n.Version != 1 {
		t.Fatalf("%+v %v", n, err)
	}
	if n, err = c.Modificar(datos("1", "12345678"), true); err != nil || n.Credito != c.Credito {
		t.Fatalf("%+v %v", n, err)
	}
	if _, err = c.Modificar(d, false); err != nil { // sin cambiar el documento
		t.Fatal(err)
	}
}

func TestClientesVarios_Inmutable(t *testing.T) {
	v := NuevoClientesVarios(uuid.New())
	if _, err := v.Modificar(datos("1", "12345678"), true); !errors.Is(err, ErrInmutable) {
		t.Error(err)
	}
	if _, _, err := v.ConActivo(false); !errors.Is(err, ErrInmutable) {
		t.Error(err)
	}
	if _, cambio, err := v.ConActivo(true); cambio || err != nil {
		t.Error(cambio, err)
	}
}

func TestConActivo(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc))
	if n, cambio, err := c.ConActivo(true); cambio || err != nil || n.Version != 1 {
		t.Fatal(n, cambio, err)
	}
	if n, cambio, err := c.ConActivo(false); !cambio || err != nil || n.Version != 2 || n.Activo {
		t.Fatal(n, cambio, err)
	}
}

// CLI-R3: disponible y motivo, en su orden.
func TestCredito(t *testing.T) {
	for _, c := range []struct {
		cond       CondicionSunat
		cr         Credito
		motivo     MotivoBloqueo
		disponible string
	}{
		{Habido, Credito{Linea: 150000, Usado: 32050}, "", "1179.50"},
		{Desconocido, Credito{Linea: 100, Usado: 101}, "", "0"},
		{NoHabido, Credito{Linea: 150000, BloqueoManual: true}, BloqueoNoHabido, "0"},
		{Habido, Credito{BloqueoManual: true}, BloqueoManual, "0"},
		{Habido, Credito{}, BloqueoSinLinea, "0"},
	} {
		x := Cliente{Condicion: DatosCondicion{Condicion: c.cond}, Credito: c.cr}
		if x.MotivoBloqueo() != c.motivo || x.Disponible().String() != c.disponible {
			t.Errorf("%+v: %q %s", c, x.MotivoBloqueo(), x.Disponible())
		}
	}
	for d, want := range map[Dinero]string{0: "0", 5: "0.05", 150000: "1500.00", -5: "-0.05", 999999999999999999: "9999999999999999.99"} {
		if d.String() != want {
			t.Errorf("%d: %s", d, d)
		}
	}
}

// CLI-NF3: los errores no llevan los valores.
func TestErrores_SinDatosPersonales(t *testing.T) {
	err := datos("1", "1234567").Validar(tipos["1"]).Err()
	if err == nil || err.Error() != "datos inválidos: numeroDocumento" {
		t.Fatal(err)
	}
	if e := (&ErrDocumentoDuplicado{}).Error(); e != "documento repetido" {
		t.Fatal(e)
	}
	if (Errores{}).Err() != nil {
		t.Fatal("sin errores debe ser nil")
	}
}

func TestParseDinero(t *testing.T) {
	for s, want := range map[string]Dinero{
		"0": 0, "0.00": 0, "0.05": 5, "0.5": 50, "1500": 150000, "1500.5": 150050, "1500.00": 150000,
		"9999999999999999.99": 999999999999999999,
	} {
		if d, err := ParseDinero(s); err != nil || d != want {
			t.Errorf("%s: %d %v", s, d, err)
		}
	}
	for _, s := range []string{"", " 1", "-1", "-0.01", "+1", "01", "1.", ".5", "1.005", "1,5", "1e3", "1\n", "NaN", "10000000000000000"} {
		if d, err := ParseDinero(s); !errors.Is(err, ErrDinero) || d != 0 {
			t.Errorf("%q aceptado: %d %v", s, d, err)
		}
	}
}

// H-CLI-02, R386, R387.
func TestAsignarCredito(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc))
	c.Activo = false // también en uno inactivo
	c.Credito.Usado, c.Credito.UsadoVersion = 5000, 3
	n, cambio, err := c.AsignarCredito(10000, false)
	if err != nil || !cambio || n.Version != 2 || n.Activo || n.Disponible() != 5000 || n.Credito.Usado != 5000 || n.Credito.UsadoVersion != 3 {
		t.Fatalf("%+v %v %v", n, cambio, err)
	}
	if x, cambio, err := n.AsignarCredito(10000, false); cambio || err != nil || x.Version != 2 {
		t.Fatal(x.Version, cambio, err)
	}
	if n, cambio, _ = n.AsignarCredito(10000, true); !cambio || n.Version != 3 || n.MotivoBloqueo() != BloqueoManual || n.Disponible() != 0 {
		t.Fatalf("%+v", n)
	}
	if n, _, _ = n.AsignarCredito(4000, false); n.MotivoBloqueo() != "" || n.Disponible() != 0 { // línea < usado
		t.Fatalf("%+v", n)
	}
	// NO_HABIDO bloquea sin importar la línea.
	n.Condicion.Condicion = NoHabido
	if n, _, _ = n.AsignarCredito(900000, false); n.MotivoBloqueo() != BloqueoNoHabido || n.Disponible() != 0 {
		t.Fatalf("%+v", n)
	}
	if _, cambio, err := NuevoClientesVarios(uuid.New()).AsignarCredito(0, false); cambio || !errors.Is(err, ErrInmutable) {
		t.Fatal(cambio, err)
	}
}

// H-CLI-02: un saldo viejo no hace retroceder lo usado (R385).
func TestConSaldo(t *testing.T) {
	c := NuevoCliente(uuid.New(), datos("6", ruc))
	c.Credito.Linea = 10000
	for i, x := range []struct {
		saldo        Dinero
		version      int64
		nuevo        bool
		usado        Dinero
		usadoVersion int64
		cliVersion   int
	}{
		{3000, 2, true, 3000, 2, 2},
		{1000, 1, false, 3000, 2, 2}, // desordenado
		{9000, 2, false, 3000, 2, 2}, // repetido
		{3000, 5, true, 3000, 5, 2},  // mismo importe: solo su versión
		{2000, 4, false, 3000, 5, 2},
		{0, 6, true, 0, 6, 3}, // pagado
	} {
		var nuevo bool
		if c, nuevo = c.ConSaldo(x.saldo, x.version); nuevo != x.nuevo || c.Credito.Usado != x.usado ||
			c.Credito.UsadoVersion != x.usadoVersion || c.Version != x.cliVersion {
			t.Fatalf("%d: %v %+v", i, nuevo, c)
		}
	}
	// "Clientes varios" también lo proyecta y sigue sin crédito (R388).
	v, nuevo := NuevoClientesVarios(uuid.New()).ConSaldo(500, 1)
	if !nuevo || v.Credito.Usado != 500 || v.MotivoBloqueo() != BloqueoSinLinea || v.Disponible() != 0 {
		t.Fatalf("%+v", v)
	}
}
