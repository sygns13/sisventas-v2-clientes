// Integración del gRPC interno (05-clientes T7, design §3.2): bufconn →
// interceptor de libs-go/auth → aplicación → PostgreSQL (RLS), y la
// reconstrucción de una réplica solo con ClientesSnapshot (outbox → relay →
// NATS → consumidor de libs-go en otra BD).
package integracion_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/eventos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	grpcapi "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/grpc"
	pb "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/grpc/pb/sv/clientes/v1"
	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// clienteGRPC levanta el servidor real sobre bufconn, con el mismo
// verificador y política que el servicio.
func clienteGRPC(t *testing.T, a *api) pb.ClientesServiceClient {
	t.Helper()
	cfg := a.idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	srv := grpcapi.NuevoServidor(v, aplicacion.NuevasReplicas(pg.NuevoRepositorio(a.app)))
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return pb.NewClientesServiceClient(cc)
}

func (a *api) comoServicio(ctx context.Context, azp string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+a.idp.Firmar(a.idp.Servicio(azp)))
}

func listarGRPC(ctx context.Context, c pb.ClientesServiceClient, tid uuid.UUID) (out []*pb.Cliente, err error) {
	s, err := c.ListarClientesTenant(ctx, &pb.ListarClientesTenantRequest{TenantId: tid.String()})
	if err != nil {
		return nil, err
	}
	for {
		r, err := s.Recv()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return out, err
		}
		out = append(out, r.GetCliente())
	}
}

func idsPB(ps []*pb.Cliente) []string {
	out := []string{}
	for _, p := range ps {
		out = append(out, p.GetId())
	}
	slices.Sort(out)
	return out
}

func TestGRPC_Clientes(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	c1, c2 := a.crearOK(t, tA, doc("6", rucA)), a.crearOK(t, tA, doc("1", "12345678"))
	a.sembrarSQL(t, tA, `UPDATE clientes SET linea_credito = 1500, credito_usado = 320.5 WHERE id = $1`, c1)
	a.accion(t, tA, c2, "desactivar").estado(204)
	cB := a.crearOK(t, tB, doc("6", rucA))
	ctx := a.comoServicio(t.Context(), "svc-ventas")

	// Los de otro tenant y los inexistentes se omiten; los inactivos, no.
	res, err := c.ObtenerClientes(ctx, &pb.ObtenerClientesRequest{TenantId: tA.String(), Ids: []string{c1, c2, c1, cB, uuid.NewString()}})
	want := []string{c1, c2}
	slices.Sort(want)
	if err != nil || !slices.Equal(idsPB(res.GetClientes()), want) {
		t.Fatalf("obtener: %v %v", err, res)
	}
	for _, x := range res.GetClientes() {
		if x.GetId() == c1 && (x.GetCredito().GetDisponible() != "1179.50" || x.GetCredito().GetBloqueado() || !x.GetActivo()) {
			t.Errorf("cliente 1: %v", x)
		}
		if x.GetId() == c2 && x.GetActivo() {
			t.Errorf("cliente 2 activo: %v", x)
		}
	}
	for tid, want := range map[uuid.UUID][]string{tA: want, tB: {cB}, uuid.New(): {}} {
		if cs, err := listarGRPC(ctx, c, tid); err != nil || !slices.Equal(idsPB(cs), want) {
			t.Errorf("listar %s: %v %v, se esperaba %v", tid, err, idsPB(cs), want)
		}
	}
}

// Kit de seguridad (02 T5) en cada RPC: cuenta de servicio con permiso
// aceptada; sin él, o token de usuario (aun owner del tenant), rechazados.
func TestGRPC_Seguridad(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA := testkit.TenantA
	a.crearOK(t, tA, doc("6", rucA))
	snap := func(tenants ...string) func(context.Context) error {
		return func(ctx context.Context) error {
			_, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: tenants})
			return err
		}
	}
	for rpc, x := range map[string]struct {
		llamar             func(context.Context) error
		valido, sinPermiso string
	}{
		"ObtenerClientes": {func(ctx context.Context) error {
			_, err := c.ObtenerClientes(ctx, &pb.ObtenerClientesRequest{TenantId: tA.String(), Ids: []string{uuid.NewString()}})
			return err
		}, "svc-ventas", "svc-facturacion"},
		"ListarClientesTenant": {func(ctx context.Context) error { _, err := listarGRPC(ctx, c, tA); return err }, "svc-reportes", "svc-facturacion"},
		"SolicitarSnapshots":   {snap(tA.String()), "svc-reportes", "svc-organizacion"},
		// Sin tenants (= todos): solo svc-migracion.
		"SolicitarSnapshots_todos": {snap(), "svc-migracion", "svc-ventas"},
	} {
		t.Run(rpc, func(t *testing.T) {
			authkit.Suite{IdP: a.idp, Llamar: authkit.LlamadaGRPC(x.llamar), Valido: a.idp.Servicio(x.valido), SinPermiso: a.idp.Servicio(x.sinPermiso)}.Ejecutar(t)
			ctx := metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+a.idp.Firmar(a.idp.Usuario(tA, "empresa-owner")))
			if err := x.llamar(ctx); status.Code(err) != codes.PermissionDenied {
				t.Errorf("token de usuario: %v, se esperaba PermissionDenied", err)
			}
		})
	}
}

func TestGRPC_Snapshots(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	a.crearOK(t, tA, doc("6", rucA))
	a.accion(t, tA, a.crearOK(t, tA, doc("1", "12345678")), "desactivar").estado(204)
	a.sembrarSQL(t, tB, variosSQL)
	antes := len(a.eventos(t))
	ctx := a.comoServicio(t.Context(), "svc-migracion")

	if _, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String(), uuid.NewString()}}); status.Code(err) != codes.NotFound {
		t.Fatalf("desconocido: %v", err)
	}
	if n := len(a.eventos(t)); n != antes {
		t.Fatalf("un tenant desconocido encoló %d eventos", n-antes)
	}
	res, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{})
	if err != nil || res.GetEventosEncolados() != 2 {
		t.Fatalf("todos: %v %v", err, res)
	}
	clientes := map[uuid.UUID]int{}
	for _, e := range a.eventos(t)[antes:] {
		if e.tipo != aplicacion.TipoClientesSnapshot || e.agregado != e.data["snapshotId"] || e.version != 1 || e.data["totalPaginas"] != 1.0 {
			t.Fatalf("sobre: %s v%d", e.tipo, e.version)
		}
		clientes[e.tenant] = len(e.data["clientes"].([]any))
	}
	if !reflect.DeepEqual(clientes, map[uuid.UUID]int{tA: 2, tB: 1}) {
		t.Fatalf("clientes por tenant: %v", clientes)
	}

	// Solo _app ejecuta la función que ve todos los tenants.
	if _, err := a.relay.Exec(t.Context(), "SELECT clientes_tenants()"); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("relay ejecuta clientes_tenants(): %v", err)
	}
}

// Con clientes grandes la página se corta por tamaño: el mensaje tal como lo
// publica el relay (jsonb como texto) cabe en el máximo de NATS (1 MB, con
// margen para las cabeceras).
func TestGRPC_SnapshotCortaPorTamano(t *testing.T) {
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA := testkit.TenantA
	a.cargarSintetico(t, 1200, tA)
	a.sembrarSQL(t, tA, `UPDATE clientes SET direccion = repeat('ñ', 500), nombre_comercial = repeat('á', 200)`)
	res, err := c.SolicitarSnapshots(a.comoServicio(t.Context(), "svc-ventas"), &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String()}})
	if err != nil || res.GetEventosEncolados() < 3 { // por cantidad serían 2
		t.Fatalf("%v %v", err, res)
	}
	var mayor, clientes int
	if err := a.relay.QueryRow(t.Context(), `SELECT max(octet_length(payload::text)), sum(jsonb_array_length(payload->'data'->'clientes')) FROM outbox`).
		Scan(&mayor, &clientes); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d páginas; la mayor, %d bytes", res.GetEventosEncolados(), mayor)
	if clientes != 1200 || mayor < 750_000 || mayor > 1<<20-16<<10 {
		t.Fatalf("%d clientes; la página mayor tiene %d bytes", clientes, mayor)
	}
}

// Todas las páginas ven el mismo estado aunque los clientes cambien mientras
// se arma el snapshot.
func TestInstantanea_Consistente(t *testing.T) {
	a := nuevaAPI(t)
	tA := testkit.TenantA
	id := a.crearOK(t, tA, doc("6", rucA))
	cambiar := func() {
		a.crearOK(t, tA, doc("6", rucB))
		a.accion(t, tA, id, "desactivar").estado(204)
	}
	ctx := tenant.With(t.Context(), tA)
	if err := a.repo.EnInstantanea(ctx, func(tx aplicacion.TxInstantanea) error {
		antes, err := tx.ClientesDesde(ctx, uuid.Nil, 10)
		if err != nil {
			return err
		}
		cambiar()
		despues, err := tx.ClientesDesde(ctx, uuid.Nil, 10)
		if err == nil && (len(antes) != 1 || !reflect.DeepEqual(antes, despues)) {
			t.Errorf("la instantánea cambió: %d → %d clientes", len(antes), len(despues))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := a.repo.EnInstantanea(t.Context(), nil); !errors.Is(err, datos.ErrSinTenant) {
		t.Fatalf("sin tenant: %v", err)
	}
}

// --- Consumidor de prueba: réplica reconstruida solo con el snapshot ---

// replicaSQL: lo que tendría otro servicio (ADR-015): estado completo por id
// y su versión.
const replicaSQL = `-- +goose Up
CREATE TABLE replica (tenant_id uuid NOT NULL, id uuid NOT NULL, version int NOT NULL, data jsonb NOT NULL, PRIMARY KEY (tenant_id, id));
SELECT plataforma.habilitar_rls('replica');
-- +goose Down
DROP TABLE replica;
`

// aplicarSnapshot guarda una página; solo avanza de versión.
func aplicarSnapshot(ctx context.Context, tx pgx.Tx, e eventos.Event) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO replica (tenant_id, id, version, data)
		SELECT $1, (d->>'id')::uuid, (d->>'version')::int, d FROM jsonb_array_elements($2::jsonb->'clientes') d
		ON CONFLICT (tenant_id, id) DO UPDATE SET version = EXCLUDED.version, data = EXCLUDED.data
		 WHERE replica.version < EXCLUDED.version`, e.TenantID, string(e.Data))
	return err
}

// Terminado cuando (T7): un consumidor reconstruye la réplica de un tenant
// solo con el snapshot (outbox → relay → NATS → consumidor en otra BD), sin
// pisar lo que ya tenía más nuevo.
func TestGRPC_SnapshotReconstruyeReplica(t *testing.T) {
	const n, plazo = 10_000, 30 * time.Second
	a := nuevaAPI(t)
	c := clienteGRPC(t, a)
	tA, tB := testkit.TenantA, testkit.TenantB
	a.cargarSintetico(t, n, tA)
	a.cargarSintetico(t, 10, tB)
	a.sembrarSQL(t, tA, `UPDATE clientes SET credito_usado = 99.9, credito_bloqueado = true WHERE numero_documento LIKE '%7'`)
	a.sembrarSQL(t, tA, variosSQL)

	otra := testkit.Postgres(t).BD(t)
	otra.Migrar(t, fstest.MapFS{"00001_replica.sql": {Data: []byte(replicaSQL)}})
	replica := testkit.Pool(t, otra.App)
	enReplica := func(tid uuid.UUID, fn func(tx pgx.Tx) error) {
		t.Helper()
		if err := datos.InTenantTx(tenant.With(t.Context(), tid), replica, fn); err != nil {
			t.Fatal(err)
		}
	}
	// Un cliente que la réplica ya conoce con una versión mayor, por su evento.
	var nuevo string
	a.consultar(t, tA, "SELECT id::text FROM clientes LIMIT 1", nil, &nuevo)
	enReplica(tA, func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), `INSERT INTO replica VALUES ($1, $2, 9, '{"nuevo": true}')`, tA, nuevo)
		return err
	})

	nats := testkit.NATS(t)
	_, jsRelay := nats.Conectar(t)
	_, jsCons := nats.Conectar(t)
	testkit.CrearStreams(t, jsRelay, "clientes")
	ctx, cancel := context.WithCancel(t.Context())
	fin := make(chan error, 2)
	go func() { fin <- eventos.RunRelay(ctx, a.relay, jsRelay, eventos.RelayOpts{}) }()
	go func() {
		fin <- eventos.Consume(ctx, jsCons, eventos.ConsumerSpec{Pool: replica, Stream: "CLIENTES", Durable: "replica-prueba",
			Subjects: []string{"sv.clientes.clientes_snapshot.v1"}}, aplicarSnapshot)
	}()
	t.Cleanup(func() {
		cancel()
		for range 2 {
			if err := <-fin; err != nil {
				t.Error(err)
			}
		}
	})

	inicio := time.Now()
	res, err := c.SolicitarSnapshots(a.comoServicio(t.Context(), "svc-ventas"), &pb.SolicitarSnapshotsRequest{TenantIds: []string{tA.String()}})
	if err != nil {
		t.Fatal(err)
	}
	for paginas := int32(0); paginas != res.GetEventosEncolados(); time.Sleep(20 * time.Millisecond) {
		if time.Since(inicio) > plazo {
			t.Fatalf("%d de %d páginas en %s", paginas, res.GetEventosEncolados(), plazo)
		}
		enReplica(tA, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(), "SELECT count(*) FROM inbox").Scan(&paginas)
		})
	}
	t.Logf("%d clientes en %d páginas: réplica completa en %s", n+1, res.GetEventosEncolados(), time.Since(inicio).Round(time.Millisecond))

	// La réplica es igual a lo que devuelve el gRPC.
	cs, err := listarGRPC(a.comoServicio(t.Context(), "svc-ventas"), c, tA)
	if err != nil || len(cs) != n+1 {
		t.Fatalf("gRPC: %d clientes, %v", len(cs), err)
	}
	got := map[string]obj{}
	enReplica(tA, func(tx pgx.Tx) error {
		filas, err := tx.Query(t.Context(), "SELECT id::text, data FROM replica")
		if err != nil {
			return err
		}
		var id string
		var data []byte
		_, err = pgx.ForEachRow(filas, []any{&id, &data}, func() error {
			var m obj
			err := json.Unmarshal(data, &m)
			got[id] = m
			return err
		})
		return err
	})
	if len(got) != n+1 || js(got[nuevo]) != `{"nuevo":true}` {
		t.Fatalf("réplica: %d clientes; el más nuevo quedó %s", len(got), js(got[nuevo]))
	}
	for _, x := range cs {
		if want := comoJSON(x); x.GetId() != nuevo && js(got[x.GetId()]) != js(want) {
			t.Fatalf("cliente %s\nréplica %s\ngRPC    %s", x.GetId(), js(got[x.GetId()]), js(want))
		}
	}
	enReplica(tB, func(tx pgx.Tx) error {
		var hay int
		err := tx.QueryRow(t.Context(), "SELECT count(*) FROM replica").Scan(&hay)
		if hay != 0 {
			err = fmt.Errorf("B tiene %d filas y no se pidió su snapshot", hay)
		}
		return err
	})
}

// comoJSON: el cliente del gRPC con la forma del evento.
func comoJSON(c *pb.Cliente) obj {
	op := func(s *string) any {
		if s == nil {
			return nil
		}
		return *s
	}
	cr := c.GetCredito()
	var motivo, consultada any
	if m := cr.GetMotivoBloqueo(); m != pb.MotivoBloqueo_MOTIVO_BLOQUEO_UNSPECIFIED {
		motivo = strings.TrimPrefix(m.String(), "MOTIVO_BLOQUEO_")
	}
	if t := c.GetCondicionConsultadaEn(); t != nil {
		consultada = t.AsTime().Format(time.RFC3339Nano)
	}
	return obj{"id": c.GetId(), "tipoDocumento": c.GetTipoDocumento(), "numeroDocumento": c.GetNumeroDocumento(), "nombre": c.GetNombre(),
		"nombreComercial": op(c.NombreComercial), "direccion": op(c.Direccion), "ubigeo": op(c.Ubigeo), "correos": append([]string{}, c.GetCorreos()...),
		"telefono": op(c.Telefono), "esClientesVarios": c.GetEsClientesVarios(), "condicionSunat": strings.TrimPrefix(c.GetCondicionSunat().String(), "CONDICION_SUNAT_"),
		"estadoContribuyente": op(c.EstadoContribuyente), "condicionConsultadaEn": consultada, "activo": c.GetActivo(), "version": c.GetVersion(),
		"credito": obj{"linea": cr.GetLinea(), "usado": cr.GetUsado(), "disponible": cr.GetDisponible(), "bloqueado": cr.GetBloqueado(),
			"bloqueoManual": cr.GetBloqueoManual(), "motivoBloqueo": motivo}}
}
