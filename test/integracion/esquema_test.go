// Integración con PostgreSQL en Testcontainers (libs-go/testkit): esquema de
// Clientes, RLS entre tenants, privilegios por rol, catálogo SUNAT 06,
// restricciones y reversibilidad de las migraciones (05-clientes T3). Se
// omite con -short.
package integracion_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"

	"github.com/sygns13/sisventas-v2-libs-go/datos"
	"github.com/sygns13/sisventas-v2-libs-go/tenant"
	"github.com/sygns13/sisventas-v2-libs-go/testkit"

	"github.com/sygns13/sisventas-v2-clientes/internal/adaptadores/pg/sqlc"
	"github.com/sygns13/sisventas-v2-clientes/migrations"
)

const (
	codFK    = "23503"
	codCheck = "23514"
)

// tablaTenant: tabla de negocio con tenant_id, cómo sembrar una fila y cómo
// modificarla.
type tablaTenant struct {
	nombre     string
	sembrar    string // ver sql()
	actualizar string // SET … (sin WHERE)
	soloAlta   bool   // auditoría: la app no puede UPDATE ni DELETE
}

// En orden de FK. {T} = tenant; {CLI}, {VAR} = ids por tenant.
var tablasTenant = []tablaTenant{
	{nombre: "clientes", actualizar: "nombre = 'X'",
		sembrar: `INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre) VALUES ('{CLI}', '{T}', '6', '20131312955', 'Librería Ñandú')`},
	{nombre: "auditoria_credito", actualizar: "actor = 'X'", soloAlta: true,
		sembrar: `INSERT INTO auditoria_credito (id, tenant_id, cliente_id, actor, accion) VALUES (gen_random_uuid(), '{T}', '{CLI}', 'sub', 'LINEA')`},
}

// id determinista de una entidad ("CLI", "VAR") de un tenant.
func id(t uuid.UUID, entidad string) string { return uuid.NewSHA1(t, []byte(entidad)).String() }

// sql reemplaza los marcadores con los ids del tenant (constantes de prueba).
func sql(tid uuid.UUID, s string) string {
	r := []string{"{T}", tid.String()}
	for _, e := range []string{"CLI", "VAR"} {
		r = append(r, "{"+e+"}", id(tid, e))
	}
	return strings.NewReplacer(r...).Replace(s)
}

type entorno struct {
	bd  *testkit.BD
	app *pgxpool.Pool
}

func nuevoEntorno(t *testing.T) entorno {
	t.Helper()
	bd := testkit.Postgres(t).BD(t)
	bd.Migrar(t, migrations.FS)
	return entorno{bd: bd, app: testkit.Pool(t, bd.App)}
}

// enTenant ejecuta fn con la app (clientes_app) en una tx del tenant.
func (e entorno) enTenant(ctx context.Context, tid uuid.UUID, fn func(tx pgx.Tx) error) error {
	return datos.InTenantTx(tenant.With(ctx, tid), e.app, fn)
}

// exec ejecuta una sentencia (con marcadores del tenant) y devuelve las filas afectadas.
func (e entorno) exec(ctx context.Context, tid uuid.UUID, s string, args ...any) (n int64, err error) {
	err = e.enTenant(ctx, tid, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql(tid, s), args...)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

// sembrar crea una fila por tabla para cada tenant, con el rol de la app.
func (e entorno) sembrar(t *testing.T, tenants ...uuid.UUID) {
	t.Helper()
	for _, tid := range tenants {
		for _, tb := range tablasTenant {
			if _, err := e.exec(t.Context(), tid, tb.sembrar); err != nil {
				t.Fatalf("sembrar %s (%s): %v", tb.nombre, tid, err)
			}
		}
	}
}

func esRLS(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == datos.CodigoSinPrivilegio && strings.Contains(pg.Message, "row-level security")
}

// RLS: el tenant A no ve ni modifica filas del tenant B en ninguna tabla.
func TestRLS_AislamientoEntreTenants(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB, tC := testkit.TenantA, testkit.TenantB, uuid.Must(uuid.NewV7())
	e.sembrar(t, tA, tB)
	ctx := t.Context()

	// contar devuelve el total visible para tid y cuántas no son suyas.
	contar := func(t *testing.T, tid uuid.UUID, tabla string) (total, ajenas int) {
		t.Helper()
		err := e.enTenant(ctx, tid, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*), count(*) FILTER (WHERE tenant_id <> $1) FROM "+tabla, tid).Scan(&total, &ajenas)
		})
		if err != nil {
			t.Fatal(err)
		}
		return total, ajenas
	}

	for _, tb := range tablasTenant {
		t.Run(tb.nombre, func(t *testing.T) {
			if total, ajenas := contar(t, tA, tb.nombre); total != 1 || ajenas != 0 {
				t.Fatalf("A ve %d filas (%d ajenas)", total, ajenas)
			}
			// Sin tenant en la sesión: cero filas.
			var n int
			if err := e.app.QueryRow(ctx, "SELECT count(*) FROM "+tb.nombre).Scan(&n); err != nil || n != 0 {
				t.Fatalf("sin tenant ve %d filas, err=%v", n, err)
			}
			// UPDATE y DELETE sobre las de B: 0 filas (o sin privilegio en la auditoría).
			for _, s := range []string{
				fmt.Sprintf("UPDATE %s SET %s WHERE tenant_id = $1", tb.nombre, tb.actualizar),
				fmt.Sprintf("DELETE FROM %s WHERE tenant_id = $1", tb.nombre),
			} {
				n, err := e.exec(ctx, tA, s, tB)
				if tb.soloAlta {
					if !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
						t.Fatalf("%s: se esperaba sin privilegio, fue %v", s, err)
					}
				} else if err != nil || n != 0 {
					t.Fatalf("%s: A modificó %d filas de B, err=%v", s, n, err)
				}
			}
			// INSERT con otro tenant_id: lo rechaza la política (WITH CHECK). Tenant C, sin
			// filas, para que no choque antes con un índice único.
			err := e.enTenant(ctx, tA, func(tx pgx.Tx) error {
				_, err := tx.Exec(ctx, sql(tC, tb.sembrar))
				return err
			})
			if !esRLS(err) {
				t.Fatalf("INSERT con otro tenant: se esperaba violación de RLS, fue %v", err)
			}
			// La fila de B sigue ahí.
			if total, _ := contar(t, tB, tb.nombre); total != 1 {
				t.Fatalf("B tiene %d filas", total)
			}
		})
	}
}

// Toda tabla de public con tenant_id tiene RLS habilitada y forzada, y está
// en tablasTenant (o es de plataforma): una tabla nueva obliga a probarla.
func TestRLS_TodasLasTablasConTenant(t *testing.T) {
	e := nuevoEntorno(t)
	rows, err := e.app.Query(t.Context(), `
		SELECT c.relname::text, c.relrowsecurity AND c.relforcerowsecurity
		  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		 WHERE n.nspname = 'public' AND c.relkind = 'r'
		   AND EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped)`)
	if err != nil {
		t.Fatal(err)
	}
	pendientes := map[string]bool{"outbox": true, "inbox": true, "idempotencia": true}
	for _, tb := range tablasTenant {
		pendientes[tb.nombre] = true
	}
	var nombre string
	var rls bool
	if _, err := pgx.ForEachRow(rows, []any{&nombre, &rls}, func() error {
		if !rls {
			t.Errorf("%s: sin RLS forzada", nombre)
		}
		if !pendientes[nombre] {
			t.Errorf("%s: tiene tenant_id y no está en tablasTenant", nombre)
		}
		delete(pendientes, nombre)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for n := range pendientes {
		t.Errorf("%s no aparece como tabla con tenant_id", n)
	}
}

// Catálogo 06: contenido esperado; la app lo lee pero no lo escribe, y no tiene DDL.
func TestCatalogoDocumentos(t *testing.T) {
	e := nuevoEntorno(t)
	ctx := t.Context()
	q := sqlc.New(e.app)
	tipos, err := q.ListarTiposDocumentoIdentidad(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var codigos []string
	for _, x := range tipos {
		codigos = append(codigos, x.Codigo)
	}
	if want := strings.Fields("0 1 4 6 7 A B C D E F G H"); !slices.Equal(codigos, want) {
		t.Errorf("catálogo 06 = %v", codigos)
	}
	if ruc, err := q.ObtenerTipoDocumentoIdentidad(ctx, "6"); err != nil || !ruc.SoloDigitos || ruc.LongitudMin.Int16 != 11 || ruc.LongitudMax.Int16 != 11 {
		t.Errorf("RUC = %+v, err=%v", ruc, err)
	}
	if _, err := q.ObtenerTipoDocumentoIdentidad(ctx, "Z"); !errors.Is(err, pgx.ErrNoRows) {
		t.Errorf("tipo Z: %v", err)
	}
	for _, s := range []string{
		"INSERT INTO tipos_documento_identidad SELECT * FROM tipos_documento_identidad LIMIT 1",
		"UPDATE tipos_documento_identidad SET descripcion = descripcion",
		"DELETE FROM tipos_documento_identidad",
		"TRUNCATE tipos_documento_identidad CASCADE",
		"ALTER TABLE clientes ADD COLUMN x int",
	} {
		if _, err := e.app.Exec(ctx, s); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
			t.Errorf("%s: se esperaba sin privilegio, fue %v", s, err)
		}
	}
}

// cache_contribuyente es global: la app la lee y escribe sin tenant (design §2).
func TestCacheContribuyente_Global(t *testing.T) {
	e := nuevoEntorno(t)
	ctx := t.Context()
	if _, err := e.app.Exec(ctx, `INSERT INTO cache_contribuyente VALUES ('20131312955', '{}', now())`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.enTenant(ctx, testkit.TenantB, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM cache_contribuyente").Scan(&n)
	}); err != nil || n != 1 {
		t.Fatalf("filas = %d, err=%v", n, err)
	}
	if _, err := e.app.Exec(ctx, `INSERT INTO cache_contribuyente VALUES ('2013131295', '{}', now())`); !datos.EsCodigo(err, codCheck) {
		t.Fatalf("RUC de 10 dígitos: %v", err)
	}
}

// Restricciones del modelo (segunda barrera de CLI-R1, CLI-R4 y H-CLI-03) y FK
// que no cruzan de empresa.
func TestRestricciones(t *testing.T) {
	e := nuevoEntorno(t)
	tA, tB := testkit.TenantA, testkit.TenantB
	e.sembrar(t, tA, tB) // el mismo RUC en las dos empresas: permitido
	ctx := t.Context()
	varios := `INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, condicion_sunat, es_clientes_varios) VALUES (%s, '{T}', '0', '-', 'Clientes varios', 'NO_APLICA', true)`
	if _, err := e.exec(ctx, tA, fmt.Sprintf(varios, "'{VAR}'")); err != nil {
		t.Fatal(err)
	}

	cliente := `INSERT INTO clientes (id, tenant_id, tipo_documento, numero_documento, nombre, condicion_sunat) VALUES (gen_random_uuid(), '{T}', %s)`
	enVarios := `UPDATE clientes SET %s WHERE id = '{VAR}'`
	enCliente := `UPDATE clientes SET %s WHERE id = '{CLI}'`
	for _, c := range []struct{ nombre, sql, codigo string }{
		{"CLI-R1 documento repetido", fmt.Sprintf(cliente, `'6', '20131312955', 'Otro', 'HABIDO'`), datos.CodigoUnico},
		{"CLI-R4 segundo clientes varios", fmt.Sprintf(varios, "gen_random_uuid()"), datos.CodigoUnico},
		{"CLI-R4 marcar otro cliente", fmt.Sprintf(enCliente, "es_clientes_varios = true"), codCheck},
		{"CLI-R4 desactivar", fmt.Sprintf(enVarios, "activo = false"), codCheck},
		{"CLI-R4 con línea", fmt.Sprintf(enVarios, "linea_credito = 1"), codCheck},
		{"CLI-R4 bloquear", fmt.Sprintf(enVarios, "credito_bloqueado = true"), codCheck},
		{"CLI-R4 cambiar el documento", fmt.Sprintf(enVarios, "numero_documento = 'X1'"), codCheck},
		{"tipo fuera del catálogo 06", fmt.Sprintf(cliente, `'Z', '1', 'Otro', 'NO_APLICA'`), codFK},
		{"H-CLI-03 DNI con condición", fmt.Sprintf(cliente, `'1', '12345678', 'Otro', 'DESCONOCIDO'`), codCheck},
		{"condición desconocida", fmt.Sprintf(enCliente, "condicion_sunat = 'OTRA'"), codCheck},
		{"fuente desconocida", fmt.Sprintf(enCliente, "condicion_fuente = 'PADRON'"), codCheck},
		{"línea negativa", fmt.Sprintf(enCliente, "linea_credito = -0.01"), codCheck},
		{"cuatro correos", fmt.Sprintf(enCliente, "correos = '{a,b,c,d}'"), codCheck},
		{"ubigeo mal formado", fmt.Sprintf(enCliente, "ubigeo = '15010'"), codCheck},
		{"auditoría de un cliente de otra empresa", `INSERT INTO auditoria_credito (id, tenant_id, cliente_id, actor, accion) VALUES (gen_random_uuid(), '{T}', '` + id(tB, "CLI") + `', 'sub', 'LINEA')`, codFK},
	} {
		t.Run(c.nombre, func(t *testing.T) {
			if _, err := e.exec(ctx, tA, c.sql); !datos.EsCodigo(err, c.codigo) {
				t.Fatalf("se esperaba %s, fue %v", c.codigo, err)
			}
		})
	}

	// Lo que sí se permite: el mismo número con otro tipo, y un número inválido (migración, design §7).
	for _, s := range []string{
		fmt.Sprintf(cliente, `'0', '20131312955', 'Otro', 'NO_APLICA'`),
		fmt.Sprintf(cliente, `'1', '1234567', 'DNI de 7 dígitos', 'NO_APLICA'`),
	} {
		if _, err := e.exec(ctx, tA, s); err != nil {
			t.Errorf("%s: %v", s, err)
		}
	}
}

// La columna de búsqueda ignora tildes y mayúsculas, e incluye el documento (L5).
func TestBusqueda_ColumnaGenerada(t *testing.T) {
	e := nuevoEntorno(t)
	e.sembrar(t, testkit.TenantA)
	for consulta, want := range map[string]int{"libreria": 1, "ÑANDÚ": 1, "20131312955": 1, "ferreteria": 0} {
		var n int
		err := e.enTenant(t.Context(), testkit.TenantA, func(tx pgx.Tx) error {
			return tx.QueryRow(t.Context(),
				"SELECT count(*) FROM clientes WHERE busqueda @@ plainto_tsquery('simple', unaccent_inmutable($1))", consulta).Scan(&n)
		})
		if err != nil || n != want {
			t.Errorf("%q: %d clientes (se esperan %d), err=%v", consulta, n, want, err)
		}
	}
}

// Las migraciones del servicio bajan hasta 0 y vuelven a subir (desarrollo),
// sin tocar las de plataforma.
func TestMigraciones_Reversibles(t *testing.T) {
	e := nuevoEntorno(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	if _, err := proveedor(t, e.bd.Owner).DownTo(ctx, 0); err != nil {
		t.Fatal(err)
	}
	var propias, plataforma int
	if err := e.app.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tablename NOT IN ('outbox', 'inbox', 'idempotencia')),
		count(*) FILTER (WHERE tablename = 'outbox') FROM pg_tables WHERE schemaname = 'public'`).Scan(&propias, &plataforma); err != nil ||
		propias != 0 || plataforma != 1 {
		t.Fatalf("tras bajar: %d tablas propias, outbox=%d, err=%v", propias, plataforma, err)
	}
	if err := datos.Migrate(ctx, e.bd.Owner, migrations.FS); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := e.app.QueryRow(ctx, "SELECT count(*) FROM tipos_documento_identidad").Scan(&n); err != nil || n != 13 {
		t.Fatalf("tras subir: %d tipos, err=%v", n, err)
	}
	// Los privilegios se restablecen al subir.
	if _, err := e.app.Exec(ctx, "DELETE FROM tipos_documento_identidad"); !datos.EsCodigo(err, datos.CodigoSinPrivilegio) {
		t.Fatalf("app borra el catálogo tras re-migrar: %v", err)
	}
}

func proveedor(t *testing.T, dsn string) *goose.Provider {
	t.Helper()
	cc, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	db := stdlib.OpenDB(*cc)
	t.Cleanup(func() { _ = db.Close() })
	p, err := goose.NewProvider(goose.DialectPostgres, db, migrations.FS,
		goose.WithTableName(datos.Esquema+".goose_db_version"), goose.WithDisableGlobalRegistry(true))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
