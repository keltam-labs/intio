package sunat_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/sunat"
)

func prepare(t *testing.T) sunat.Signed {
	t.Helper()
	signed, err := sunat.Prepare(samples(0)[0].document, company(t))
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func simulated(t *testing.T, config sunat.Config) (*intiotest.Server, *sunat.Client) {
	t.Helper()
	server := intiotest.NewServer()
	t.Cleanup(server.Close)
	config.Environment, config.BillURL = sunat.Simulated, server.URL
	client, err := sunat.NewClient(config)
	if err != nil {
		t.Fatal(err)
	}
	return server, client
}

func TestEverySampleIsAccepted(t *testing.T) {
	server, client := simulated(t, sunat.Config{})
	for _, s := range slices.Concat(samples(0), withholdings(0)) {
		t.Run(s.name, func(t *testing.T) {
			signed, err := sunat.Prepare(s.document, company(t))
			if err != nil {
				t.Fatal(err)
			}
			cdr, err := client.SendBill(t.Context(), company(t), signed)
			if err != nil || !cdr.Accepted() {
				t.Fatalf("CDR = %+v, %v", cdr, err)
			}
		})
	}
	if got := len(server.Records()); got != len(samples(0))+len(withholdings(0)) {
		t.Errorf("registrados = %d", got)
	}
}

func TestFailures(t *testing.T) {
	for _, test := range []struct {
		fault      intiotest.Fault
		class      sunat.Class
		registered bool
	}{
		{intiotest.Fault{Kind: intiotest.Down}, sunat.Unknown, false},
		{intiotest.Fault{Kind: intiotest.DropBefore}, sunat.Unknown, false},
		{intiotest.Fault{Kind: intiotest.DropAfter}, sunat.Unknown, true},
		{intiotest.Fault{Kind: intiotest.RejectFault}, sunat.Refused, true},
		{intiotest.Fault{Kind: intiotest.BadCredentials}, sunat.Credentials, false},
		{intiotest.Fault{Kind: intiotest.Duplicate}, sunat.Duplicate, false},
		{intiotest.Fault{Kind: intiotest.UnreadableCDR}, sunat.Unknown, true},
		{intiotest.Fault{Kind: intiotest.Slow, Delay: intiotest.Duration(time.Minute)}, sunat.Unknown, false},
	} {
		t.Run(string(test.fault.Kind), func(t *testing.T) {
			t.Parallel()
			server, client := simulated(t, sunat.Config{Timeout: time.Second})
			server.Next(test.fault)
			_, err := client.SendBill(t.Context(), company(t), prepare(t))
			if err == nil || sunat.ClassOf(err) != test.class {
				t.Errorf("clase = %s (%v), se esperaba %s", sunat.ClassOf(err), err, test.class)
			}
			if got := len(server.Records()) == 1; got != test.registered {
				t.Errorf("registrado = %v", got)
			}
		})
	}
}

func TestNotSent(t *testing.T) {
	server, client := simulated(t, sunat.Config{})
	server.Close()
	if _, err := client.SendBill(t.Context(), company(t), prepare(t)); sunat.ClassOf(err) != sunat.NotSent {
		t.Errorf("sin conexión: %s, %v", sunat.ClassOf(err), err)
	}
}

func TestRejectedAndObserved(t *testing.T) {
	server, client := simulated(t, sunat.Config{})
	signed := prepare(t)
	server.Next(intiotest.Fault{Kind: intiotest.Reject, Code: 2017})
	cdr, err := client.SendBill(t.Context(), company(t), signed)
	if err != nil || !cdr.Rejected() || cdr.Code != 2017 || len(cdr.Raw) == 0 {
		t.Errorf("rechazo = %+v, %v", cdr, err)
	}
	if _, err := client.SendBill(t.Context(), company(t), signed); sunat.ClassOf(err) != sunat.Refused {
		t.Errorf("reenviar un rechazado: %v", err)
	}
	signed.ID.Number = 999
	server.Next(intiotest.Fault{Kind: intiotest.Observe, Code: 4252})
	other, err := sunat.Prepare(samples(50)[0].document, company(t))
	if err != nil {
		t.Fatal(err)
	}
	cdr, err = client.SendBill(t.Context(), company(t), other)
	if err != nil || !cdr.Accepted() || len(cdr.Observations) != 1 || !strings.HasPrefix(cdr.Observations[0], "4252") {
		t.Errorf("observado = %+v, %v", cdr, err)
	}
}

// Un corte después de registrar se resuelve con la consulta, sin reenviar.
func TestRecoverTheCDR(t *testing.T) {
	server, client := simulated(t, sunat.Config{})
	signed := prepare(t)
	status, err := client.GetStatusCDR(t.Context(), company(t), signed.ID)
	if err != nil || status.CDR != nil || status.Code == "" {
		t.Fatalf("antes de enviar: %+v, %v", status, err)
	}
	server.Next(intiotest.Fault{Kind: intiotest.DropAfter})
	if _, err := client.SendBill(t.Context(), company(t), signed); sunat.ClassOf(err) != sunat.Unknown {
		t.Fatalf("envío: %v", err)
	}
	if _, err := client.SendBill(t.Context(), company(t), signed); sunat.ClassOf(err) != sunat.Duplicate {
		t.Errorf("reenvío: %v", err)
	}
	status, err = client.GetStatusCDR(t.Context(), company(t), signed.ID)
	if err != nil || status.CDR == nil || !status.CDR.Accepted() {
		t.Errorf("consulta = %+v, %v", status, err)
	}
}

func TestSignature(t *testing.T) {
	signed := prepare(t)
	certificate, err := sunat.VerifySignature(signed.XML)
	if err != nil || !certificate.Equal(company(t).Certificate) {
		t.Fatalf("firma propia: %v", err)
	}
	if altered := bytes.Replace(signed.XML, []byte(">175.10<"), []byte(">175.11<"), 1); !bytes.Equal(altered, signed.XML) {
		if _, err := sunat.VerifySignature(altered); err == nil {
			t.Error("acepta un XML alterado")
		}
	}
	for _, cut := range []string{"</ds:SignatureValue>", "<cbc:UBLVersionID>"} {
		altered := bytes.Replace(signed.XML, []byte(cut), []byte("A"+cut), 1)
		if _, err := sunat.VerifySignature(altered); err == nil {
			t.Errorf("acepta un XML con algo antes de %s", cut)
		}
	}

	other, _, err := intiotest.NewCertificate(testRUC, "OTRA")
	if err != nil {
		t.Fatal(err)
	}
	c := company(t)
	c.Key = other
	if _, err := sunat.Prepare(samples(0)[0].document, c); err == nil {
		t.Error("firma con una clave que no es del certificado")
	}
}

func TestSecretsAreHidden(t *testing.T) {
	c := company(t)
	c.SOLPassword = "clave-secreta"
	encoded, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{string(encoded), fmt.Sprintf("%v %+v %#v %s", c, c, c, c), fmt.Sprintf("%v %+v %#v", &c, &c, []sunat.Company{c})} {
		if strings.Contains(text, "clave-secreta") || strings.Contains(text, "Precomputed") {
			t.Errorf("muestra un secreto: %.200s", text)
		}
	}
	server, client := simulated(t, sunat.Config{Timeout: time.Second})
	server.Next(intiotest.Fault{Kind: intiotest.DropBefore})
	if _, err := client.SendBill(t.Context(), c, prepare(t)); err == nil || strings.Contains(err.Error(), "clave-secreta") {
		t.Errorf("error = %v", err)
	}
}

func TestEnvironments(t *testing.T) {
	for _, test := range []struct {
		config sunat.Config
		ok     bool
	}{
		{sunat.Config{}, false},
		{sunat.Config{Environment: "uat"}, false},
		{sunat.Config{Environment: sunat.Simulated}, false},
		{sunat.Config{Environment: sunat.Simulated, BillURL: "http://sim:8090"}, true},
		{sunat.Config{Environment: sunat.Simulated, BillURL: "https://E-FACTURA.sunat.gob.pe./x"}, false},
		{sunat.Config{Environment: sunat.Beta}, true},
		{sunat.Config{Environment: sunat.Beta, BillURL: "https://e-factura.sunat.gob.pe/x"}, false},
		{sunat.Config{Environment: sunat.Beta, BillURL: "http://otro/x"}, false},
		{sunat.Config{Environment: sunat.Production}, true},
		{sunat.Config{Environment: sunat.Production, BillURL: "https://ose.example/x"}, true},
		{sunat.Config{Environment: sunat.Production, BillURL: "https://e-beta.sunat.gob.pe/x"}, false},
	} {
		if _, err := sunat.NewClient(test.config); (err == nil) != test.ok {
			t.Errorf("%+v: %v", test.config, err)
		}
	}
	beta, _ := sunat.NewClient(sunat.Config{Environment: sunat.Beta})
	if _, err := beta.GetStatusCDR(t.Context(), company(t), cpe.ID{}); !errors.Is(err, sunat.ErrNoConsult) {
		t.Errorf("beta no tiene consulta: %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	reached := false
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	defer other.Close()
	server := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	defer server.Close()
	client, err := sunat.NewClient(sunat.Config{Environment: sunat.Simulated, BillURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.SendBill(t.Context(), company(t), prepare(t)); sunat.ClassOf(err) != sunat.Unknown || reached {
		t.Errorf("redirección: %v, seguida = %v", err, reached)
	}
}

func TestReadCDR(t *testing.T) {
	latin := "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><r:ApplicationResponse xmlns:r=\"r\"><Note>4000 - Observaci\xf3n</Note>" +
		"<DocumentResponse><Response><ReferenceID>F001-1</ReferenceID><ResponseCode>0</ResponseCode></Response></DocumentResponse></r:ApplicationResponse>"
	cdr, err := sunat.ReadCDR([]byte(latin))
	if err != nil || len(cdr.Observations) != 1 || cdr.Observations[0] != "4000 - Observación" {
		t.Errorf("ISO-8859-1 = %+v, %v", cdr, err)
	}
	for _, bad := range []string{"", "PK", "<html/>", "<ApplicationResponse/>",
		strings.Replace(latin, "<ResponseCode>0<", "<ResponseCode>x<", 1)} {
		if cdr, err := sunat.ReadCDR([]byte(bad)); err == nil || cdr.Accepted() && string(cdr.Raw) != bad {
			t.Errorf("%q: %+v, %v", bad, cdr, err)
		}
	}
}

func FuzzReadCDR(f *testing.F) {
	f.Add([]byte("PK\x03\x04"))
	f.Add([]byte("<ApplicationResponse/>"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		if cdr, _ := sunat.ReadCDR(raw); !bytes.Equal(cdr.Raw, raw) {
			t.Error("no conserva el original")
		}
	})
}
