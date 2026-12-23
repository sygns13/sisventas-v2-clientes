package grpcapi

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/sygns13/sisventas-v2-libs-go/auth"
	authkit "github.com/sygns13/sisventas-v2-libs-go/auth/testkit"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"

	pb "github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/grpc/pb/sv/clientes/v1"
	"github.com/sygns13/sisventas-v2-clientes/internal/aplicacion"
	"github.com/sygns13/sisventas-v2-clientes/internal/dominio"
	"github.com/sygns13/sisventas-v2-clientes/internal/permisos"
)

// doble de los casos de uso.
type doble struct {
	err     error
	tenant  uuid.UUID
	ids     []uuid.UUID
	tenants []uuid.UUID
	vistas  []aplicacion.ClienteVista
}

func (d *doble) ObtenerClientes(ctx context.Context, ids []uuid.UUID) ([]aplicacion.ClienteVista, error) {
	d.tenant, _ = tenant.From(ctx)
	d.ids = ids
	return d.vistas, d.err
}

func (d *doble) ListarClientes(ctx context.Context, enviar func(aplicacion.ClienteVista) error) error {
	d.tenant, _ = tenant.From(ctx)
	for _, v := range d.vistas {
		if err := enviar(v); err != nil {
			return err
		}
	}
	return d.err
}

func (d *doble) SolicitarSnapshots(_ context.Context, ts []uuid.UUID) (int, error) {
	d.tenants = ts
	return 7, d.err
}

// cliente devuelve también un contexto con el token de svc-migracion.
func cliente(t *testing.T, r Replicas) (pb.ClientesServiceClient, context.Context) {
	t.Helper()
	idp := authkit.NuevoIdP(t)
	cfg := idp.Config()
	cfg.Politica = permisos.Politica()
	v, err := auth.NewVerifier(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	lis := bufconn.Listen(1 << 20)
	s := NuevoServidor(v, r)
	go func() { _ = s.Serve(lis) }()
	t.Cleanup(s.Stop)
	cc, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return lis.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cc.Close() })
	return pb.NewClientesServiceClient(cc),
		metadata.AppendToOutgoingContext(t.Context(), "authorization", "Bearer "+idp.Firmar(idp.Servicio("svc-migracion")))
}

func listar(ctx context.Context, c pb.ClientesServiceClient, tid string) (out []*pb.Cliente, err error) {
	s, err := c.ListarClientesTenant(ctx, &pb.ListarClientesTenantRequest{TenantId: tid})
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

func TestClientes(t *testing.T) {
	tid := uuid.New()
	en := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	d := &doble{vistas: []aplicacion.ClienteVista{
		{ID: uuid.New(), TipoDocumento: "6", NumeroDocumento: "20131312955", Nombre: "Los Andes", NombreComercial: new("Andes"), Ubigeo: new("150101"),
			Correos: []string{"a@b.example"}, CondicionSunat: "NO_HABIDO", EstadoContribuyente: new("BAJA"), CondicionConsultadaEn: &en, Activo: true, Version: 3,
			Credito: aplicacion.CreditoVista{Linea: "1500.00", Usado: "320.50", Disponible: "0", Bloqueado: true, BloqueoManual: true, MotivoBloqueo: new("NO_HABIDO")}},
		{ID: uuid.New(), TipoDocumento: "0", NumeroDocumento: "-", EsClientesVarios: true, CondicionSunat: "NO_APLICA"},
	}}
	c, ctx := cliente(t, d)
	res, err := c.ObtenerClientes(ctx, &pb.ObtenerClientesRequest{TenantId: tid.String(), Ids: []string{d.vistas[0].ID.String()}})
	if err != nil || d.tenant != tid || len(d.ids) != 1 || d.ids[0] != d.vistas[0].ID {
		t.Fatalf("%v tenant %s ids %v", err, d.tenant, d.ids)
	}
	d.tenant = uuid.Nil
	lista, err := listar(ctx, c, tid.String())
	if err != nil || d.tenant != tid || len(lista) != 2 {
		t.Fatalf("listar: %v tenant %s, %d", err, d.tenant, len(lista))
	}
	want := []*pb.Cliente{
		{Id: d.vistas[0].ID.String(), TipoDocumento: "6", NumeroDocumento: "20131312955", Nombre: "Los Andes", NombreComercial: new("Andes"), Ubigeo: new("150101"),
			Correos: []string{"a@b.example"}, CondicionSunat: pb.CondicionSunat_CONDICION_SUNAT_NO_HABIDO, EstadoContribuyente: new("BAJA"),
			CondicionConsultadaEn: timestamppb.New(en), Activo: true, Version: 3,
			Credito: &pb.Credito{Linea: "1500.00", Usado: "320.50", Disponible: "0", Bloqueado: true, BloqueoManual: true, MotivoBloqueo: pb.MotivoBloqueo_MOTIVO_BLOQUEO_NO_HABIDO}},
		{Id: d.vistas[1].ID.String(), TipoDocumento: "0", NumeroDocumento: "-", EsClientesVarios: true,
			CondicionSunat: pb.CondicionSunat_CONDICION_SUNAT_NO_APLICA, Credito: &pb.Credito{}},
	}
	for _, cs := range [][]*pb.Cliente{res.GetClientes(), lista} {
		for i := range want {
			if !proto.Equal(cs[i], want[i]) {
				t.Errorf("%v\nse esperaba\n%v", cs[i], want[i])
			}
		}
	}
}

// Cada valor del dominio tiene el suyo en el proto: ninguno cae en UNSPECIFIED.
func TestEnums(t *testing.T) {
	for _, x := range []dominio.CondicionSunat{dominio.Habido, dominio.NoHabido, dominio.NoAplica, dominio.Desconocido} {
		if aProto(aplicacion.ClienteVista{CondicionSunat: string(x)}).GetCondicionSunat() == 0 {
			t.Errorf("condición %s sin valor en el proto", x)
		}
	}
	for _, m := range []dominio.MotivoBloqueo{dominio.BloqueoNoHabido, dominio.BloqueoManual, dominio.BloqueoSinLinea} {
		v := aplicacion.ClienteVista{Credito: aplicacion.CreditoVista{MotivoBloqueo: new(string(m))}}
		if aProto(v).GetCredito().GetMotivoBloqueo() == 0 {
			t.Errorf("motivo %s sin valor en el proto", m)
		}
	}
}

func TestSolicitarSnapshots(t *testing.T) {
	d := &doble{}
	c, ctx := cliente(t, d)
	a, b := uuid.New(), uuid.New()
	res, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{a.String(), b.String()}})
	if err != nil || res.GetEventosEncolados() != 7 || len(d.tenants) != 2 || d.tenants[0] != a || d.tenants[1] != b {
		t.Fatalf("%v %v %v", err, res, d.tenants)
	}
}

func TestArgumentosInvalidos(t *testing.T) {
	c, ctx := cliente(t, &doble{})
	tid, id := uuid.NewString(), uuid.NewString()
	muchos := make([]string, 501)
	for i := range muchos {
		muchos[i] = id
	}
	obtener := func(tid string, ids ...string) error {
		_, err := c.ObtenerClientes(ctx, &pb.ObtenerClientesRequest{TenantId: tid, Ids: ids})
		return err
	}
	snap := func(ids ...string) error {
		_, err := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: ids})
		return err
	}
	_, errListar := listar(ctx, c, "x")
	for nombre, err := range map[string]error{
		"tenant vacío": obtener("", id), "tenant nulo": obtener(uuid.Nil.String(), id), "sin ids": obtener(tid), "501 ids": obtener(tid, muchos...),
		"id inválido": obtener(tid, id, "x"), "listar": errListar, "snapshot": snap("x"), "snapshot nulo": snap(tid, uuid.Nil.String()),
	} {
		if status.Code(err) != codes.InvalidArgument {
			t.Errorf("%s: %v", nombre, err)
		}
	}
	if err := obtener(tid, muchos[:500]...); err != nil {
		t.Errorf("500 ids: %v", err)
	}
}

func TestErrores(t *testing.T) {
	d := &doble{}
	c, ctx := cliente(t, d)
	tid := uuid.NewString()
	for err, code := range map[error]codes.Code{
		dominio.ErrNoEncontrado:  codes.NotFound,
		context.DeadlineExceeded: codes.DeadlineExceeded,
		context.Canceled:         codes.Canceled,
		errors.New("BD caída"):   codes.Internal,
	} {
		d.err = err
		_, e1 := c.ObtenerClientes(ctx, &pb.ObtenerClientesRequest{TenantId: tid, Ids: []string{tid}})
		_, e2 := listar(ctx, c, tid)
		_, e3 := c.SolicitarSnapshots(ctx, &pb.SolicitarSnapshotsRequest{TenantIds: []string{tid}})
		for _, got := range []error{e1, e2, e3} {
			if status.Code(got) != code {
				t.Errorf("%v → %v, se esperaba %v", err, got, code)
			}
		}
	}
}
