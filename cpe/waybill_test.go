package cpe_test

import (
	"errors"
	"testing"
	"time"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio/cpe"
)

func TestWaybillValidation(t *testing.T) {
	party := cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "CLIENTE"}
	at := time.Date(2027, 1, 5, 3, 0, 0, 0, time.UTC) // en Lima todavía es 4 de enero
	carrier := func() *cpe.Waybill {
		return &cpe.Waybill{
			Type: cpe.CarrierWaybill, Series: "V001", Number: 1, IssuedAt: at, StartDate: cpe.NewDate(2027, 1, 4), Recipient: party, Sender: &party,
			Origin:      cpe.Stop{Place: cpe.Place{Ubigeo: "150101", Address: "UNO"}},
			Destination: cpe.Stop{Place: cpe.Place{Ubigeo: "150102", Address: "DOS"}},
			Weight:      decimal.NewFromInt(1), Items: []cpe.Item{{Description: "Caja", Quantity: decimal.NewFromInt(1)}},
			Vehicles: []cpe.Vehicle{{Plate: "ABC123"}},
			Drivers:  []cpe.Driver{{Identity: cpe.DNI, Number: "12345678", FirstName: "ANA", LastName: "DEMO", License: "Q12345678"}},
		}
	}
	sender := func() *cpe.Waybill {
		w := carrier()
		w.Type, w.Series, w.Sender, w.Reason, w.Transport = cpe.SenderWaybill, "T001", nil, cpe.Sale, cpe.PrivateTransport
		return w
	}
	for _, w := range []*cpe.Waybill{carrier(), sender()} {
		if _, err := w.Calculate(); err != nil {
			t.Fatalf("%s: %v", w.Type, err)
		}
	}
	for _, test := range []struct {
		field  string
		base   func() *cpe.Waybill
		change func(*cpe.Waybill)
	}{
		{"Type", carrier, func(w *cpe.Waybill) { w.Type = cpe.Factura }},
		{"Series", carrier, func(w *cpe.Waybill) { w.Series = "T001" }},
		{"Number", carrier, func(w *cpe.Waybill) { w.Number = 0 }},
		{"IssuedAt", carrier, func(w *cpe.Waybill) { w.IssuedAt = time.Time{} }},
		{"StartDate", carrier, func(w *cpe.Waybill) { w.StartDate = cpe.NewDate(2027, 1, 3) }},
		{"Recipient.Number", carrier, func(w *cpe.Waybill) { w.Recipient.Number = "20131312956" }},
		{"Origin.Ubigeo", carrier, func(w *cpe.Waybill) { w.Origin.Ubigeo = "" }},
		{"Weight", carrier, func(w *cpe.Waybill) { w.Weight = decimal.Zero }},
		{"Items", carrier, func(w *cpe.Waybill) { w.Items = nil }},
		{"Items[0].Quantity", carrier, func(w *cpe.Waybill) { w.Items[0].Quantity = decimal.Zero }},
		{"Related[0].Type", carrier, func(w *cpe.Waybill) { w.Related = []cpe.Related{{Reference: cpe.Reference{Type: "99", Number: "1"}}} }},
		{"Sender", carrier, func(w *cpe.Waybill) { w.Sender = nil }},
		{"Vehicles", carrier, func(w *cpe.Waybill) { w.Vehicles = nil }},
		{"Vehicles[0].Plate", carrier, func(w *cpe.Waybill) { w.Vehicles[0].Plate = "ABC-123" }},
		{"Drivers[0].License", carrier, func(w *cpe.Waybill) { w.Drivers[0].License = "" }},
		{"EmptyVehicleReturn", carrier, func(w *cpe.Waybill) { w.EmptyVehicleReturn, w.EmptyPackagingReturn = true, true }},
		{"Type", carrier, func(w *cpe.Waybill) { w.Reason = cpe.Sale }},
		{"Type", sender, func(w *cpe.Waybill) { w.MTC = "1" }},
		{"Reason", sender, func(w *cpe.Waybill) { w.Reason = "10" }},
		{"Related", sender, func(w *cpe.Waybill) { w.Reason = cpe.Import }},
		{"Items[0].Customs", sender, func(w *cpe.Waybill) {
			w.Reason = cpe.Import
			w.Related = []cpe.Related{{Reference: cpe.Reference{Type: cpe.CustomsDeclaration, Number: "118-2026-10-123456"}}}
		}},
		{"Related[0].Type", sender, func(w *cpe.Waybill) { w.Related = []cpe.Related{{Reference: cpe.Reference{Type: "69", Number: "1"}}} }},
		{"Vehicles[0].Card", carrier, func(w *cpe.Waybill) { w.Vehicles[0].Card = "abc" }},
		{"PaidBySubcontractor", carrier, func(w *cpe.Waybill) { w.PaidBySubcontractor = true }},
		{"Authorization.Entity", sender, func(w *cpe.Waybill) { w.Authorization = &cpe.Authorization{Number: "1"} }},
		{"ReasonText", sender, func(w *cpe.Waybill) { w.Reason = cpe.OtherReason }},
		{"Transport", sender, func(w *cpe.Waybill) { w.Transport = "" }},
		{"Carrier", sender, func(w *cpe.Waybill) { w.Transport, w.Vehicles, w.Drivers = cpe.PublicTransport, nil, nil }},
		{"LightVehicle", sender, func(w *cpe.Waybill) { w.LightVehicle = true }},
		{"Origin.Establishment", sender, func(w *cpe.Waybill) { w.Reason = cpe.BetweenEstablishments }},
	} {
		w := test.base()
		test.change(w)
		_, err := w.Calculate()
		var problems cpe.Errors
		if !errors.As(err, &problems) || problems[0].Field != test.field {
			t.Errorf("%s: %v", test.field, err)
		}
	}
}
