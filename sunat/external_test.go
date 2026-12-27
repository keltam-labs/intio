package sunat_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/sunat"
)

// TestExternal contrasta el XML con herramientas ajenas a Intio: los XSD de UBL
// 2.1 con xmllint y la firma con el JDK. Necesita INTIO_UBL_XSD, la carpeta xsd
// de https://docs.oasis-open.org/ubl/os-UBL-2.1/UBL-2.1.zip.
func TestExternal(t *testing.T) {
	schemas := os.Getenv("INTIO_UBL_XSD")
	if schemas == "" {
		t.Skip("sin INTIO_UBL_XSD")
	}
	dir := t.TempDir()
	byRoot := map[string][]string{}
	var all []string
	for i, s := range append(samples(0), waybills()...) {
		signed, err := sunat.Prepare(s.document, company(t))
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		file := filepath.Join(dir, fmt.Sprintf("%02d-%s.xml", i, signed.Name()))
		if err := os.WriteFile(file, signed.XML, 0o600); err != nil {
			t.Fatal(err)
		}
		root := map[string]string{"01": "Invoice", "03": "Invoice", "07": "CreditNote", "08": "DebitNote", "09": "DespatchAdvice", "31": "DespatchAdvice"}[string(signed.ID.Type)]
		byRoot[root] = append(byRoot[root], file)
		all = append(all, file)

		if signed.ID.Type.IsWaybill() {
			continue
		}

		// De las bajas solo se contrasta la firma: sus XSD no son los de UBL.
		void, err := sunat.VoidOf(signed.XML, signed.ID, cpe.DateOf(time.Now()), i+1, "Motivo <de> prueba")
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if signed, err = sunat.Prepare(void, company(t)); err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		file = filepath.Join(dir, signed.Name()+".xml")
		if err := os.WriteFile(file, signed.XML, 0o600); err != nil {
			t.Fatal(err)
		}
		all = append(all, file)
	}
	run := func(name string, args ...string) {
		if output, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Errorf("%s: %v\n%s", name, err, output)
		}
	}
	var wait sync.WaitGroup
	for root, files := range byRoot {
		schema := filepath.Join(schemas, "maindoc", "UBL-"+root+"-2.1.xsd")
		wait.Go(func() { run("xmllint", append([]string{"--nonet", "--noout", "--schema", schema}, files...)...) })
	}
	wait.Go(func() { run("java", append([]string{"../internal/tools/VerifySignature.java"}, all...)...) })
	wait.Wait()
}

// TestBeta envía la batería al ambiente de pruebas de SUNAT, sin validez
// tributaria. Solo corre con INTIO_BETA=1.
func TestBeta(t *testing.T) {
	if os.Getenv("INTIO_BETA") == "" {
		t.Skip("sin INTIO_BETA")
	}
	client, err := sunat.NewClient(sunat.Config{Environment: sunat.Beta, Timeout: 40 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range samples(int(time.Now().Unix() % 10_000_000)) {
		if i > 0 {
			// Sin pausa, beta responde HTTP 401 a parte de los envíos.
			time.Sleep(3 * time.Second)
		}
		t.Run(s.name, func(t *testing.T) {
			signed, err := sunat.Prepare(s.document, company(t))
			if err != nil {
				t.Fatal(err)
			}
			cdr, err := client.SendBill(t.Context(), company(t), signed)
			if err != nil {
				t.Fatalf("clase %s: %v", sunat.ClassOf(err), err)
			}
			t.Logf("%s: %d %s %q", signed.Name(), cdr.Code, cdr.Description, cdr.Observations)
			if !cdr.Accepted() {
				t.Errorf("rechazado; CDR %.60s…", base64.StdEncoding.EncodeToString(cdr.Raw))
			}
		})
	}
}
