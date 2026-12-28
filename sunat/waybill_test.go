package sunat_test

import (
	"encoding/xml"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/sunat"
)

// waybills cubre cada variante del XML de una guía.
func waybills() []sample {
	at := time.Now()
	recipient := cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "DESTINO \"Ñandú\" & HIJOS"}
	sender := cpe.Customer{Identity: cpe.RUC, Number: "20100070970", Name: "REMITENTE DE PRUEBA S.A."}
	number := 0
	build := func(kind cpe.Type, series string, change func(*cpe.Waybill)) *cpe.Waybill {
		number++
		w := &cpe.Waybill{
			Type: kind, Series: series, Number: number, IssuedAt: at, StartDate: cpe.DateOf(at).AddDays(1), Recipient: recipient,
			Origin:      cpe.Stop{Place: cpe.Place{Ubigeo: "150101", Address: "AV. ORIGEN 1"}},
			Destination: cpe.Stop{Place: cpe.Place{Ubigeo: "130101", Address: "AV. DESTINO <2>"}},
			Weight:      dec("120.5"),
			Items: []cpe.Item{
				{Code: "P-1", Description: "Aceite 1 L <caja>", Quantity: dec("10")},
				{Description: "Azúcar a granel", Unit: "KGM", Quantity: dec("2.5")},
			},
			Vehicles: []cpe.Vehicle{{Plate: "ABC123"}},
			Drivers:  []cpe.Driver{{Identity: cpe.DNI, Number: "12345678", FirstName: "ANA", LastName: "PRUEBA DEMO", License: "Q12345678"}},
		}
		if change != nil {
			change(w)
		}
		return w
	}
	private := func(change func(*cpe.Waybill)) *cpe.Waybill {
		return build(cpe.SenderWaybill, "T001", func(w *cpe.Waybill) {
			w.Reason, w.Transport = cpe.Sale, cpe.PrivateTransport
			if change != nil {
				change(w)
			}
		})
	}
	carrier := func(change func(*cpe.Waybill)) *cpe.Waybill {
		return build(cpe.CarrierWaybill, "V001", func(w *cpe.Waybill) {
			w.Sender = &sender
			if change != nil {
				change(w)
			}
		})
	}
	return []sample{
		{"guía de remitente, transporte privado", private(func(w *cpe.Waybill) {
			w.Packages, w.Notes = 4, []string{"Frágil & <urgente>"}
			w.Related = []cpe.Related{{Reference: cpe.Reference{Type: cpe.Factura, Number: "F001-15"}}}
		})},
		{"guía de remitente, transporte público", private(func(w *cpe.Waybill) {
			w.Transport, w.Vehicles, w.Drivers = cpe.PublicTransport, nil, nil
			w.Carrier = &cpe.Carrier{RUC: sender.Number, Name: "TRANSPORTES DE PRUEBA", MTC: "1500001CNG"}
		})},
		{"guía de remitente, entre establecimientos", private(func(w *cpe.Waybill) {
			w.Reason, w.Recipient = cpe.BetweenEstablishments, cpe.Customer{Identity: cpe.RUC, Number: testRUC, Name: "EMPRESA DE PRUEBA"}
			w.Origin.Establishment, w.Destination.Establishment = "0000", "0002"
		})},
		{"guía de remitente, otros motivos", private(func(w *cpe.Waybill) { w.Reason, w.ReasonText = cpe.OtherReason, "Traslado de envases" })},
		{"guía de remitente, vehículo ligero", private(func(w *cpe.Waybill) { w.LightVehicle, w.Vehicles, w.Drivers = true, nil, nil })},
		{"guía de transportista", carrier(func(w *cpe.Waybill) {
			w.MTC, w.WeightUnit = "1500002CNG", "TNE"
			w.Related = []cpe.Related{{Reference: cpe.Reference{Type: cpe.SenderWaybill, Number: "T001-25"}, Issuer: sender}}
		})},
		{"guía de transportista, flete de un tercero", carrier(func(w *cpe.Waybill) {
			w.FreightPayer = &recipient
			w.Vehicles = append(w.Vehicles, cpe.Vehicle{Plate: "DEF456"})
			w.Drivers = append(w.Drivers, cpe.Driver{Identity: cpe.ForeignerCard, Number: "001234567", FirstName: "LUIS", LastName: "DEMO", License: "Q87654321"})
		})},
		{"guía de remitente, importación", private(func(w *cpe.Waybill) {
			w.Reason, w.Recipient = cpe.Import, cpe.Customer{Identity: cpe.RUC, Number: testRUC, Name: "EMPRESA DE PRUEBA"}
			w.Related = []cpe.Related{{Reference: cpe.Reference{Type: cpe.CustomsDeclaration, Number: "118-2026-10-123456"}}}
			for n := range w.Items {
				w.Items[n].Customs = &cpe.Customs{Declaration: "118-2026-10-123456", Series: n + 1}
			}
		})},
		{"guía de remitente, exportación completa", private(func(w *cpe.Waybill) {
			w.Reason, w.FullDeclaration = cpe.Exportation, true
			w.Related = []cpe.Related{{Reference: cpe.Reference{Type: cpe.SimplifiedDeclaration, Number: "118-2026-48-123456"}}}
		})},
		{"guía de remitente, vehículo del transportista", private(func(w *cpe.Waybill) {
			w.Transport, w.HandoverDate, w.EmptyPackagingReturn = cpe.PublicTransport, w.StartDate, true
			w.Authorization = &cpe.Authorization{Entity: "01", Number: "AUT-1"}
			w.Carrier = &cpe.Carrier{RUC: sender.Number, Name: "TRANSPORTES DE PRUEBA", Authorization: &cpe.Authorization{Entity: "06", Number: "AUT-2"}}
		})},
		{"guía de transportista, subcontratada", carrier(func(w *cpe.Waybill) {
			w.Subcontractor, w.PaidBySubcontractor = &sender, true
			w.Authorization = &cpe.Authorization{Entity: "06", Number: "AUT-3"}
			w.Vehicles = []cpe.Vehicle{
				{Plate: "ABC123", Card: "ABC321981R", Authorization: &cpe.Authorization{Entity: "06", Number: "AUT-4"}},
				{Plate: "DEF456", Card: "ABC321981S", Authorization: &cpe.Authorization{Entity: "06", Number: "AUT-5"}},
			}
			w.Related = []cpe.Related{{Reference: cpe.Reference{Type: "69", Number: "15-1234"}, Issuer: sender}}
		})},
		{"guía de transportista, retorno vacío", carrier(func(w *cpe.Waybill) { w.EmptyVehicleReturn = true })},
		{"guía de transportista, retorno con envases", carrier(func(w *cpe.Waybill) { w.EmptyPackagingReturn = true })},
	}
}

func TestWaybills(t *testing.T) {
	server := intiotest.NewServer()
	defer server.Close()
	client, err := sunat.NewClient(sunat.Config{Environment: sunat.Simulated, BillURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range waybills() {
		t.Run(s.name, func(t *testing.T) {
			signed, err := sunat.Prepare(s.document, company(t))
			if err != nil {
				t.Fatal(err)
			}
			if signed.QR != "" {
				t.Errorf("QR antes de la constancia: %s", signed.QR)
			}
			ticket, err := client.SendWaybill(t.Context(), company(t), signed)
			if err != nil {
				t.Fatal(err)
			}
			cdr, err := client.WaybillStatus(t.Context(), company(t), ticket, signed.ID)
			if err != nil || cdr == nil || !cdr.Accepted() || !strings.HasPrefix(cdr.QR, "https://") {
				t.Errorf("constancia = %+v, %v", cdr, err)
			}
		})
	}
}

func TestWaybillXML(t *testing.T) {
	read := func(n int) (d struct {
		Time         string   `xml:"IssueTime"`
		Payer        string   `xml:"OriginatorCustomerParty>Party>PartyIdentification>ID"`
		Reason       string   `xml:"Shipment>HandlingInstructions"`
		Instructions []string `xml:"Shipment>SpecialInstructions"`
		Sender       string   `xml:"Shipment>Delivery>Despatch>DespatchParty>PartyIdentification>ID"`
		Owner        struct {
			RUC string `xml:"listID,attr"`
		} `xml:"Shipment>Delivery>DeliveryAddress>AddressTypeCode"`
		Second string   `xml:"Shipment>TransportHandlingUnit>TransportEquipment>AttachedTransportEquipment>ID"`
		Titles []string `xml:"Shipment>ShipmentStage>DriverPerson>JobTitle"`
	}) {
		signed, err := sunat.Prepare(waybills()[n].document, company(t))
		if err != nil {
			t.Fatal(err)
		}
		if err := xml.Unmarshal(signed.XML, &d); err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := read(0); d.Reason != "Venta" || len(d.Time) != 8 {
		t.Errorf("privado = %+v", d)
	}
	if d := read(2); d.Owner.RUC != testRUC {
		t.Errorf("establecimiento de %q", d.Owner.RUC)
	}
	if d := read(6); d.Payer != "20131312955" || d.Sender != "20100070970" || d.Second != "DEF456" ||
		strings.Join(d.Titles, ",") != "Principal,Secundario" || strings.Join(d.Instructions, ",") != "SUNAT_Envio_IndicadorPagadorFlete_Tercero" {
		t.Errorf("transportista = %+v", d)
	}
}

// api es una API de guías que responde lo que se le pida.
func api(t *testing.T, tokenStatus, status int, body string) (*sunat.Client, *int) {
	tokens := new(int)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/oauth2/token/") {
			*tokens++
			w.WriteHeader(tokenStatus)
			_, _ = w.Write([]byte(`{"access_token":"t","expires_in":3600}`))
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(server.Close)
	client, err := sunat.NewClient(sunat.Config{Environment: sunat.Simulated, BillURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return client, tokens
}

func TestWaybillErrors(t *testing.T) {
	signed, err := sunat.Prepare(waybills()[0].document, company(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name          string
		token, status int
		body          string
		send, poll    sunat.Class
		tokens        int
	}{
		{"token negado", 400, 200, ``, sunat.Credentials, sunat.Credentials, 2},
		{"token caído", 503, 200, ``, sunat.NotSent, sunat.NotSent, 2},
		{"sin permiso", 200, 401, ``, sunat.Credentials, sunat.Credentials, 3},
		{"muy rápido", 200, 429, ``, sunat.NotSent, sunat.NotSent, 1},
		{"caída", 200, 502, `<html>`, sunat.Unknown, sunat.Unknown, 1},
		{"contenido", 200, 422, `{"cod":"422","msg":"x","errors":[{"cod":"2335","msg":"firma"}]}`, sunat.Refused, sunat.Refused, 1},
		{"código ajeno", 200, 422, `{"cod":422,"msg":"x"}`, sunat.Unknown, sunat.Unknown, 1},
		{"vacía", 200, 200, `{}`, sunat.Unknown, sunat.Unknown, 1},
		{"ticket con error", 200, 200, `{"codRespuesta":"99","error":{"numError":"0306","desError":"no se lee"}}`, sunat.Unknown, sunat.Refused, 1},
		{"ticket duplicado", 200, 200, `{"codRespuesta":99,"error":{"numError":1033,"desError":"ya existe"}}`, sunat.Unknown, sunat.Duplicate, 1},
		{"ticket con falla del servicio", 200, 200, `{"codRespuesta":"99","error":{"numError":"0100","desError":"sistema"}}`, sunat.Unknown, sunat.Unknown, 1},
		{"en proceso", 200, 200, `{"numTicket":"a","codRespuesta":"98"}`, "", "", 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			client, tokens := api(t, test.token, test.status, test.body)
			_, sendErr := client.SendWaybill(t.Context(), company(t), signed)
			_, pollErr := client.WaybillStatus(t.Context(), company(t), "a", signed.ID)
			if sunat.ClassOf(sendErr) != test.send || sunat.ClassOf(pollErr) != test.poll {
				t.Errorf("envío = %v, consulta = %v", sendErr, pollErr)
			}
			if *tokens != test.tokens {
				t.Errorf("pidió %d tokens, se esperaban %d", *tokens, test.tokens)
			}
			for _, err := range []error{sendErr, pollErr} {
				if err != nil && (strings.Contains(err.Error(), "secreto-1") || strings.Contains(err.Error(), "MODDATOS")) {
					t.Errorf("el error muestra un secreto: %v", err)
				}
			}
		})
	}
}

func TestWaybillEnvironments(t *testing.T) {
	beta, err := sunat.NewClient(sunat.Config{Environment: sunat.Beta})
	if err != nil {
		t.Fatal(err)
	}
	if beta.CanSendWaybills() || !errors.Is(beta.CheckWaybills(t.Context(), company(t)), sunat.ErrNoWaybills) {
		t.Error("beta no tiene API de guías")
	}
	production, err := sunat.NewClient(sunat.Config{Environment: sunat.Production})
	if err != nil || !production.CanSendWaybills() {
		t.Errorf("producción: %v", err)
	}
	for name, config := range map[string]sunat.Config{
		"una sola dirección": {Environment: sunat.Beta, WaybillURL: "https://example.com"},
		"beta a producción":  {Environment: sunat.Beta, WaybillURL: "https://api-cpe.sunat.gob.pe/v1", TokenURL: "https://example.com"},
		"simulado a SUNAT":   {Environment: sunat.Simulated, BillURL: "http://localhost", WaybillURL: "http://localhost", TokenURL: "https://api-seguridad.sunat.gob.pe/v1"},
		"producción sin TLS": {Environment: sunat.Production, WaybillURL: "http://example.com", TokenURL: "https://example.com"},
	} {
		if _, err := sunat.NewClient(config); err == nil {
			t.Errorf("%s: se admitió", name)
		}
	}
}
