// Package pb contiene los stubs Go generados del gRPC interno (task
// proto:gen; no editar a mano).
package pb

import (
	"bytes"
	"os"
	"testing"
)

// Los stubs se generaron desde la copia vigente del proto: proto:gen guarda
// el manifiesto de contratos/proto en PROTO.sha256.
func TestStubsAlDia(t *testing.T) {
	a, err := os.ReadFile("PROTO.sha256")
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile("../../../../contratos/proto/MANIFIESTO.sha256")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("stubs gRPC desactualizados respecto de contratos/proto: ejecutar `task proto:gen`")
	}
}
