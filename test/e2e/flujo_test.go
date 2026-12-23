//go:build e2e

package e2e_test

// Flujo funcional de punta a punta (05-clientes T9) con el token real del
// vendedor de A (semilla): registra un cliente con RUC (REST por Traefik) → el
// trabajador lo consulta en el simulador y queda HABIDO → lo busca por
// documento en GraphQL. El subgrafo no tiene ruta en Traefik (solo lo consume
// el router, 13): la lectura va a http://clientes:8080/graphql desde un
// contenedor en sv-internal, con el mismo token (R252), hasta 13 T3. Borra lo
// que crea. Lee además SV_IMG_BUSYBOX (versions.env).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/sygns13/sisventas-v2-libs-go/auth/testkit/kc"

	"github.com/sygns13/sisventas-v2-clientes/internal/simulador"
)

// graphql hace la consulta al subgrafo por la red interna (busybox wget en
// sv-internal; un estado distinto de 200 sale como error de wget). El token y
// la consulta van por el entorno, no en argv.
func graphql(t *testing.T, tok, consulta string, variables map[string]any, v any) {
	t.Helper()
	cuerpo, err := json.Marshal(map[string]any{"query": consulta, "variables": variables})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "docker", "run", "--rm", "--network", "sv-internal", "-e", "TOK", "-e", "Q",
		env(t, "SV_IMG_BUSYBOX", ""), "sh", "-c",
		`wget -q -O - -T 15 --header "Authorization: Bearer $TOK" --header "Content-Type: application/json" `+
			`--post-data "$Q" http://clientes:8080/graphql`)
	cmd.Env = append(os.Environ(), "TOK="+tok, "Q="+string(cuerpo))
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("graphql: %v: %s", err, errb.String())
	}
	var res struct {
		Data   json.RawMessage   `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || len(res.Errors) > 0 {
		t.Fatalf("graphql: %s", out.String())
	}
	if err := json.Unmarshal(res.Data, v); err != nil {
		t.Fatalf("graphql: %v: %s", err, out.String())
	}
}

// esperar repite listo cada 200 ms hasta que devuelve true; a los 20 s falla.
func esperar(t *testing.T, que string, listo func() bool) {
	t.Helper()
	for lim := time.Now().Add(20 * time.Second); !listo(); time.Sleep(200 * time.Millisecond) {
		if time.Now().After(lim) {
			t.Fatalf("no llegó a tiempo: %s", que)
		}
	}
}

func TestE2E_Flujo(t *testing.T) {
	dominio := env(t, "SV_DOMINIO", "sisventas.localhost")
	base := "https://app." + dominio + "/api/" + svc
	c := cliente(t)
	serie := int(time.Now().Unix() % 1_000_000)
	ruc, otro := simulador.RUC(serie, "77"), simulador.RUC(serie, "78")
	limpiar(t, kc.TenantA, ruc) // de una corrida abortada
	defer limpiar(t, kc.TenantA, ruc)

	// 1. Login real (PKCE) del vendedor de A. Sin token, el RUC no pasa del borde.
	if r := pedir(t, c, http.MethodGet, base+"/contribuyentes/"+ruc, nil, ""); r.estado != http.StatusUnauthorized {
		t.Fatalf("prellenado sin token = %d", r.estado)
	}
	tok := kc.Nuevo(t, "https://auth."+dominio+"/realms/sisventas", c).Token(t, kc.VendA)
	enviar := func(metodo, ruta, cuerpo string, estado int) respuesta {
		t.Helper()
		r := pedir(t, c, metodo, base+ruta, map[string]string{
			"Authorization": "Bearer " + tok, "Content-Type": "application/json", "Idempotency-Key": uuid.NewString(),
		}, cuerpo)
		if r.estado != estado {
			t.Fatalf("%s %s = %d %s, se esperaba %d", metodo, ruta, r.estado, r.cuerpo, estado)
		}
		return r
	}

	// 2. Alta con RUC: no espera al proveedor (CLI-NF2) y nace DESCONOCIDO.
	var cli struct{ ID, CondicionSunat string }
	r := enviar(http.MethodPost, "/clientes", fmt.Sprintf(`{"tipoDocumento":"6","numeroDocumento":%q,"nombre":"Cliente e2e"}`, ruc), http.StatusCreated)
	if err := json.Unmarshal(r.cuerpo, &cli); err != nil || cli.CondicionSunat != "DESCONOCIDO" {
		t.Fatalf("alta: %s", r.cuerpo)
	}

	// 3. El trabajador lo consulta y publica ClienteActualizado con HABIDO.
	relay := conectar(t, "relay")
	esperar(t, "ClienteActualizado con HABIDO", func() bool {
		var condicion string
		err := relay.QueryRow(t.Context(), `SELECT payload->'data'->>'condicionSunat' FROM outbox
			WHERE payload->>'subject' = $1 AND publicado_en IS NOT NULL ORDER BY creado_en DESC, id DESC LIMIT 1`, cli.ID).Scan(&condicion)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			t.Fatal(err)
		}
		return condicion == "HABIDO"
	})

	// 4. La búsqueda por documento de la venta (H-CLI-05), por GraphQL. El
	// nombre es el del usuario, no el del padrón (R393).
	const consulta = `query($ruc: String!, $otro: String!) {
	  hallado: clientePorDocumento(tipoDocumento: "6", numero: $ruc) {
	    id numeroDocumento nombre activo condicionSunat estadoContribuyente
	    tipoDocumento { codigo } credito { bloqueado motivoBloqueo }
	  }
	  nadie: clientePorDocumento(tipoDocumento: "6", numero: $otro) { id }
	}`
	type hallado struct {
		ID, NumeroDocumento, Nombre, CondicionSunat, EstadoContribuyente string
		Activo                                                           bool
		TipoDocumento                                                    struct{ Codigo string }
		Credito                                                          struct {
			Bloqueado     bool
			MotivoBloqueo string
		}
	}
	leer := func() (h, nadie *hallado) {
		t.Helper()
		var leido struct{ Hallado, Nadie *hallado }
		graphql(t, tok, consulta, map[string]any{"ruc": " " + ruc + " ", "otro": otro}, &leido) // se normaliza (R371)
		return leido.Hallado, leido.Nadie
	}
	quiero := hallado{ID: cli.ID, NumeroDocumento: ruc, Nombre: "Cliente e2e", CondicionSunat: "HABIDO", EstadoContribuyente: "ACTIVO", Activo: true}
	quiero.TipoDocumento.Codigo = "6"
	quiero.Credito.Bloqueado, quiero.Credito.MotivoBloqueo = true, "SIN_LINEA"
	h, nadie := leer()
	if h == nil || *h != quiero {
		t.Errorf("clientePorDocumento = %+v, se esperaba %+v", h, quiero)
	}
	if nadie != nil {
		t.Errorf("un RUC sin registrar devolvió %+v", nadie)
	}

	// 5. El prellenado sale de la caché que dejó el trabajador, y "actualizar" vuelve a consultar.
	if r = enviar(http.MethodGet, "/contribuyentes/"+ruc, "", http.StatusOK); !strings.Contains(string(r.cuerpo), "EMPRESA SIMULADA") {
		t.Errorf("prellenado: %s", r.cuerpo)
	}
	consultada := func() (en time.Time, pendiente bool) {
		t.Helper()
		if err := enTenant(t.Context(), t, kc.TenantA, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT condicion_consultada_en, condicion_consultar_en IS NOT NULL FROM clientes WHERE id = $1", cli.ID).
				Scan(&en, &pendiente)
		}); err != nil {
			t.Fatal(err)
		}
		return en, pendiente
	}
	antes, _ := consultada()
	enviar(http.MethodPost, "/clientes/"+cli.ID+"/condicion-sunat/actualizar", "", http.StatusAccepted)
	esperar(t, "la segunda consulta", func() bool {
		en, pendiente := consultada()
		return en.After(antes) && !pendiente
	})

	// 6. Desactivado se sigue encontrando, como inactivo (L2, CLI-R5).
	enviar(http.MethodPost, "/clientes/"+cli.ID+"/desactivar", "", http.StatusNoContent)
	if h, _ = leer(); h == nil || h.Activo {
		t.Errorf("desactivado: %+v", h)
	}
}
