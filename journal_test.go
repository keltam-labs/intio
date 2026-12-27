package intio_test

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/intiotest"
)

// Un simulador que se reinicia recuerda lo aceptado: su baja sigue valiendo y
// el número no se repite. Reiniciar a mitad de escritura no lo daña.
func TestSimulatorSurvivesRestart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sim.jsonl")
	w := newWorld(t)
	restart := func() {
		t.Helper()
		simulator, err := intiotest.OpenSimulator(path)
		if err != nil {
			t.Fatal(err)
		}
		server := httptest.NewServer(simulator)
		t.Cleanup(server.Close)
		w.sunat = &intiotest.Server{Simulator: simulator, Server: server}
	}

	restart()
	original := w.accepted(w.engine(nil), invoice(1))
	file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString(`{"record":{"na`); err != nil {
		t.Fatal(err)
	}
	_ = file.Close()

	restart()
	e := w.engine(nil)
	if record := w.settle(e, void(t, e, original.ID).ID); record.State != intio.Accepted {
		t.Fatalf("la baja quedó %s (%s)", record.State, record.Message)
	}

	restart()
	records := w.sunat.Records()
	if len(records) != 2 || !records[0].Accepted || !records[0].Voided {
		t.Fatalf("recordó %+v", records)
	}
	response, err := w.sunat.Client().Post(w.sunat.URL+"/_sim/reset", "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = response.Body.Close()
	restart()
	if records := w.sunat.Records(); len(records) != 0 {
		t.Fatalf("tras borrar recordó %+v", records)
	}

	if err := os.WriteFile(path, []byte("esto no es del simulador\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := intiotest.OpenSimulator(path); err == nil {
		t.Fatal("abrió un archivo ajeno")
	}
}
