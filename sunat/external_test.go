package sunat_test

import (
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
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
	for i, s := range slices.Concat(samples(0), waybills(), withholdings(0)) {
		signed, err := sunat.Prepare(s.document, company(t))
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		file := filepath.Join(dir, fmt.Sprintf("%02d-%s.xml", i, signed.Name()))
		if err := os.WriteFile(file, signed.XML, 0o600); err != nil {
			t.Fatal(err)
		}
		root := map[string]string{"01": "Invoice", "03": "Invoice", "07": "CreditNote", "08": "DebitNote", "09": "DespatchAdvice", "31": "DespatchAdvice"}[string(signed.ID.Type)]
		if root != "" { // el de retenciones y percepciones no es de UBL
			byRoot[root] = append(byRoot[root], file)
		}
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
	base := int(time.Now().Unix() % 10_000_000)
	voids := map[cpe.Type]*cpe.Void{}
	for _, s := range slices.Concat(samples(base), withholdings(base)) {
		t.Run(s.name, func(t *testing.T) {
			// Sin pausa, beta responde HTTP 401 a parte de los envíos.
			time.Sleep(3 * time.Second)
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
				return
			}
			void, err := sunat.VoidOf(signed.XML, signed.ID, cpe.DateOf(time.Now()), 1+base%90_000, "PRUEBA")
			if err != nil {
				t.Fatal(err)
			}
			if group := voids[void.Type]; group != nil {
				group.Items = append(group.Items, void.Items...)
			} else {
				voids[void.Type] = void
			}
		})
	}
	// Al final se da de baja todo lo aceptado, con un envío por servicio.
	for kind, void := range voids {
		t.Run("baja "+string(kind), func(t *testing.T) {
			signed, err := sunat.Prepare(void, company(t))
			if err != nil {
				t.Fatal(err)
			}
			time.Sleep(3 * time.Second)
			ticket, err := client.SendSummary(t.Context(), company(t), signed)
			if err != nil {
				t.Fatalf("clase %s: %v", sunat.ClassOf(err), err)
			}
			for range 20 {
				time.Sleep(3 * time.Second)
				cdr, err := client.GetStatus(t.Context(), company(t), ticket, signed.ID)
				if err != nil {
					t.Fatalf("clase %s: %v", sunat.ClassOf(err), err)
				}
				if cdr != nil {
					t.Logf("%s: %d comprobantes: %d %s %q", signed.Name(), len(void.Items), cdr.Code, cdr.Description, cdr.Observations)
					if !cdr.Accepted() {
						t.Error("rechazada")
					}
					return
				}
			}
			t.Error("sigue en proceso")
		})
	}
}
