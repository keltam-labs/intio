package cpe

import (
	"errors"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/shopspring/decimal"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func invoice(lines ...Line) *Invoice {
	return &Invoice{
		Type: Factura, Series: "F001", Number: 1, IssueDate: NewDate(2027, 1, 5), Currency: PEN,
		Customer: Customer{Identity: RUC, Number: "20000000001", Name: "CLIENTE DE PRUEBA S.A.C."},
		Lines:    lines,
	}
}

func item(quantity, price string, affectation Affectation) Line {
	return Line{Description: "Producto", Quantity: dec(quantity), UnitPrice: dec(price), Affectation: affectation}
}

func TestTotals(t *testing.T) {
	valued := Line{Description: "Servicio", Quantity: dec("1"), UnitValue: dec("1000"), Discount: dec("100"), Affectation: Taxed}
	discounted := item("2", "59", Taxed)
	discounted.Discount = dec("18")
	free := Line{Description: "Muestra", Quantity: dec("2"), UnitValue: dec("10"), Affectation: FreeBonus}

	for _, test := range []struct {
		name                         string
		lines                        []Line
		value, igv, total, free, fee string
	}{
		{"precio con IGV", []Line{item("10", "15", Taxed)}, "127.12", "22.88", "150.00", "0.00", "0.00"},
		{"céntimos", []Line{item("10", "15", Taxed), item("2.5", "10", Taxed), item("1", "0.10", Taxed)}, "148.39", "26.71", "175.10", "0.00", "0.00"},
		{"valor sin IGV y descuento", []Line{valued}, "900.00", "162.00", "1062.00", "0.00", "0.00"},
		{"descuento con IGV", []Line{discounted}, "84.75", "15.25", "100.00", "0.00", "0.00"},
		{"mixta", []Line{item("1", "118", Taxed), item("1", "50", Exempt), item("1", "30", Unaffected), free}, "180.00", "18.00", "198.00", "20.00", "3.60"},
		{"todo gratuito", []Line{free}, "0.00", "0.00", "0.00", "20.00", "3.60"},
	} {
		t.Run(test.name, func(t *testing.T) {
			totals, err := invoice(test.lines...).Calculate()
			if err != nil {
				t.Fatal(err)
			}
			got := []string{totals.Value().StringFixed(2), totals.IGV.StringFixed(2), totals.Total.StringFixed(2), totals.Free.StringFixed(2), totals.FreeIGV.StringFixed(2)}
			want := []string{test.value, test.igv, test.total, test.free, test.fee}
			if strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("importes = %v, se esperaba %v", got, want)
			}
		})
	}
}

func TestSpecialTotals(t *testing.T) {
	service := Line{Description: "Servicio", Quantity: dec("1"), UnitValue: dec("1000"), Affectation: Taxed}
	with := func(change func(*Line)) *Invoice {
		line := service
		change(&line)
		return invoice(line)
	}
	and := func(change func(*Invoice)) *Invoice {
		i := invoice(service)
		change(i)
		return i
	}
	prepaid := func(amount string) *Invoice {
		return and(func(i *Invoice) {
			i.Prepayments = []Prepayment{{Document: ID{Factura, "F001", 9}, Amount: dec(amount), Affectation: Taxed}}
		})
	}
	for _, test := range []struct {
		name    string
		invoice *Invoice
		get     func(Totals) decimal.Decimal
		want    string
		total   string
	}{
		{"descuento global", and(func(i *Invoice) { i.Discount = dec("100") }), func(t Totals) decimal.Decimal { return t.IGV }, "162", "1062"},
		{"descuento final y cargo", and(func(i *Invoice) { i.FinalDiscount, i.Charge = dec("10"), dec("5.5") }), func(t Totals) decimal.Decimal { return t.IGV }, "180", "1175.5"},
		{"anticipo", prepaid("236"), func(t Totals) decimal.Decimal { return t.IGV }, "144", "944"},
		{"anticipo total", prepaid("1180"), func(t Totals) decimal.Decimal { return t.IGV }, "0", "0"},
		{"percepción", and(func(i *Invoice) { i.Perception = &Perception{Regime: InternalSalePerception} }), func(t Totals) decimal.Decimal { return t.Perception }, "23.6", "1180"},
		{"retención", and(func(i *Invoice) { i.RetentionRate = dec("3") }), func(t Totals) decimal.Decimal { return t.Retention }, "35.4", "1180"},
		{"ISC al valor", with(func(l *Line) { l.ISC = &ISC{System: ISCByValue, Rate: dec("20")} }), func(t Totals) decimal.Decimal { return t.ISC }, "200", "1416"},
		{"ISC fijo", with(func(l *Line) {
			l.Quantity, l.UnitValue, l.ISC = dec("10"), dec("100"), &ISC{System: ISCFixed, Amount: dec("2.5")}
		}), func(t Totals) decimal.Decimal { return t.ISC }, "25", "1209.5"},
		{"ISC al público", with(func(l *Line) {
			l.UnitValue, l.ISC = dec("20"), &ISC{System: ISCByRetailPrice, Rate: dec("27.8"), RetailBase: dec("40")}
		}), func(t Totals) decimal.Decimal { return t.ISC }, "11.12", "36.72"},
		{"bolsas", with(func(l *Line) { l.Quantity, l.UnitValue, l.BagTax = dec("10"), dec("100"), dec("0.5") }), func(t Totals) decimal.Decimal { return t.ICBPER }, "5", "1185"},
		{"IVAP", with(func(l *Line) { l.Affectation = IVAP }), func(t Totals) decimal.Decimal { return t.IVAP }, "40", "1040"},
	} {
		totals, err := test.invoice.Calculate()
		if err != nil {
			t.Errorf("%s: %v", test.name, err)
		} else if !test.get(totals).Equal(dec(test.want)) || !totals.Total.Equal(dec(test.total)) {
			t.Errorf("%s: %s de %s, se esperaba %s de %s", test.name, test.get(totals), totals.Total, test.want, test.total)
		}
	}
	if _, err := prepaid("1180.01").Calculate(); err == nil {
		t.Error("acepta un anticipo mayor que la venta")
	}
}

func TestWithholding(t *testing.T) {
	day := NewDate(2027, 1, 5)
	base := func(kind Type, series, regime string) *Withholding {
		pay := func(currency Currency, amount, rate string) WithheldDocument {
			return WithheldDocument{Reference: Reference{Factura, "F001-1"}, IssueDate: day, Currency: currency, Total: dec("5000"), Payment: dec(amount), PaymentDate: day, ExchangeRate: dec(rate)}
		}
		return &Withholding{
			Type: kind, Series: series, Number: 1, IssueDate: day, Regime: regime,
			Party:     Customer{Identity: RUC, Number: "20000000001", Name: "PROVEEDOR"},
			Documents: []WithheldDocument{pay(PEN, "1000", "0"), pay(USD, "100", "3.755")},
		}
	}
	retention, err := base(RetentionVoucher, "R001", RetentionThree).Calculate()
	if err != nil || retention.Retention.String() != "41.27" || retention.Total.String() != "1334.23" {
		t.Errorf("retención = %s de %s, %v", retention.Retention, retention.Total, err)
	}
	perception, err := base(PerceptionVoucher, "P001", string(FuelPerception)).Calculate()
	if err != nil || perception.Perception.String() != "13.76" || perception.Total.String() != "1389.26" {
		t.Errorf("percepción = %s de %s, %v", perception.Perception, perception.Total, err)
	}
	for field, change := range map[string]func(*Withholding){
		"Type":                      func(w *Withholding) { w.Type = Factura },
		"Series":                    func(w *Withholding) { w.Series = "P001" },
		"Regime":                    func(w *Withholding) { w.Regime = "03" },
		"Party.Identity":            func(w *Withholding) { w.Party.Identity, w.Party.Number = DNI, "12345678" },
		"Documents":                 func(w *Withholding) { w.Documents = nil },
		"Documents[1].ExchangeRate": func(w *Withholding) { w.Documents[1].ExchangeRate = decimal.Zero },
		"Documents[0].Payment":      func(w *Withholding) { w.Documents[0].Type = CreditNote },
		"Documents[0].PaymentDate":  func(w *Withholding) { w.Documents[0].PaymentDate = day.AddDays(1) },
	} {
		w := base(RetentionVoucher, "R001", RetentionThree)
		change(w)
		_, err := w.Calculate()
		var problems Errors
		if !errors.As(err, &problems) || problems[0].Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}

// El cliente paga siempre cantidad por precio, menos el descuento, y las partes
// suman el total.
func TestTotalsKeepThePrice(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	for range 20_000 {
		var lines []Line
		want := decimal.Zero
		for range 1 + random.IntN(5) {
			line := item("1", "1", []Affectation{Taxed, Exempt, Unaffected}[random.IntN(3)])
			line.Quantity = decimal.New(1+random.Int64N(100_000), -3)
			line.UnitPrice = decimal.New(100+random.Int64N(1_000_000), -2)
			total := line.Quantity.Mul(line.UnitPrice)
			if total.LessThan(dec("1")) {
				continue
			}
			if random.IntN(2) == 0 {
				line.Discount = total.Mul(dec("0.1")).Round(2)
			}
			want = want.Add(total.Sub(line.Discount).Round(2))
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			continue
		}
		totals, err := invoice(lines...).Calculate()
		if err != nil {
			t.Fatalf("%+v: %v", lines, err)
		}
		if !totals.Total.Equal(want) {
			t.Fatalf("%+v: total %s, se esperaba %s", lines, totals.Total, want)
		}
		for i, line := range totals.Lines {
			if line.Discount.IsNegative() || !line.Gross.Sub(line.Discount).Equal(line.Value) {
				t.Fatalf("línea %+v: %+v", lines[i], line)
			}
		}
	}
}

func TestDetraction(t *testing.T) {
	i := invoice(item("1", "1180", Taxed))
	i.Detraction = &Detraction{Code: "022", Percent: dec("12"), Account: "00-000-123456"}
	totals, err := i.Calculate()
	if err != nil || totals.Detraction.String() != "142" {
		t.Errorf("detracción = %s, %v", totals.Detraction, err)
	}
	i.Currency = USD
	if _, err := i.Calculate(); err == nil {
		t.Error("en dólares hace falta el tipo de cambio")
	}
	i.Detraction.ExchangeRate = dec("3.75")
	if totals, err = i.Calculate(); err != nil || totals.Detraction.String() != "531" {
		t.Errorf("detracción en dólares = %s, %v", totals.Detraction, err)
	}
}

func TestValidation(t *testing.T) {
	for _, test := range []struct {
		field  string
		change func(*Invoice)
	}{
		{"Type", func(i *Invoice) { i.Type = CreditNote }},
		{"Series", func(i *Invoice) { i.Series = "B001" }},
		{"Series", func(i *Invoice) { i.Series = "F1" }},
		{"Number", func(i *Invoice) { i.Number = 0 }},
		{"IssueDate", func(i *Invoice) { i.IssueDate = NewDate(2027, 2, 30) }},
		{"DueDate", func(i *Invoice) { i.DueDate = NewDate(2027, 1, 4) }},
		{"Currency", func(i *Invoice) { i.Currency = "XXX" }},
		{"Customer.Number", func(i *Invoice) { i.Customer.Number = "20000000002" }},
		{"Customer.Identity", func(i *Invoice) { i.Customer = Customer{Identity: DNI, Number: "12345678", Name: "X"} }},
		{"Customer.Name", func(i *Invoice) { i.Customer.Name = "AB" }},
		{"Lines", func(i *Invoice) { i.Lines = nil }},
		{"Lines[0].Quantity", func(i *Invoice) { i.Lines[0].Quantity = dec("0") }},
		{"Lines[0]", func(i *Invoice) { i.Lines[0].UnitValue = dec("1") }},
		{"Lines[0].Affectation", func(i *Invoice) { i.Lines[0].Affectation = "40" }},
		{"Lines[0].Affectation", func(i *Invoice) { i.Lines[0].Affectation = "" }},
		{"Lines[0].Discount", func(i *Invoice) { i.Lines[0].Discount = dec("118") }},
		{"Lines[0].Description", func(i *Invoice) { i.Lines[0].Description = "a\x00b" }},
		{"Lines[0].SUNATCode", func(i *Invoice) { i.Lines[0].SUNATCode = "123" }},
		{"ExpectedTotal", func(i *Invoice) { i.ExpectedTotal = dec("117.99") }},
		{"Installments", func(i *Invoice) { i.Installments = []Installment{{NewDate(2027, 2, 5), dec("118.01")}} }},
		{"Installments[0].Due", func(i *Invoice) { i.Installments = []Installment{{i.IssueDate, dec("118")}} }},
		{"Waybills[0].Number", func(i *Invoice) { i.Waybills = []Reference{{SenderWaybill, "T001"}} }},
		{"Lines[0].Cargo", func(i *Invoice) {
			i.Detraction = &Detraction{Code: CargoDetraction, Percent: dec("4"), Account: "1"}
		}},
	} {
		i := invoice(item("1", "118", Taxed))
		test.change(i)
		_, err := i.Calculate()
		var problems Errors
		if !errors.As(err, &problems) {
			t.Errorf("%s: se esperaba un error, salió %v", test.field, err)
			continue
		}
		found := false
		for _, problem := range problems {
			found = found || problem.Field == test.field
		}
		if !found {
			t.Errorf("%s: el error es de otro campo: %v", test.field, err)
		}
	}
}

func TestAnonymousReceipt(t *testing.T) {
	i := invoice(item("1", "700", Taxed))
	i.Type, i.Series = Boleta, "B001"
	i.Customer = Customer{Identity: WithoutDocument, Number: "-", Name: "CLIENTES VARIOS"}
	if _, err := i.Calculate(); err != nil {
		t.Errorf("hasta S/ 700: %v", err)
	}
	i.Lines[0].UnitPrice = dec("700.01")
	if _, err := i.Calculate(); err == nil {
		t.Error("más de S/ 700 debe identificar al cliente")
	}
}

// SUNAT acepta 170 de estas líneas y rechaza 190 (comprobado en beta).
func TestIGVDrift(t *testing.T) {
	for count, ok := range map[int]bool{170: true, 190: false} {
		lines := make([]Line, count)
		for i := range lines {
			lines[i] = item("1", "0.10", Taxed)
		}
		if _, err := invoice(lines...).Calculate(); (err == nil) != ok {
			t.Errorf("%d líneas: %v", count, err)
		}
	}
}

func TestNote(t *testing.T) {
	note := &Note{
		Type: CreditNote, Series: "FC01", Number: 1, IssueDate: NewDate(2027, 1, 6), Currency: PEN,
		Customer: Customer{Identity: RUC, Number: "20000000001", Name: "CLIENTE"}, Lines: []Line{item("1", "118", Taxed)},
		Affected: ID{Factura, "F001", 1}, ReasonCode: "01", Reason: "Anulación de la operación",
	}
	if _, err := note.Calculate(); err != nil {
		t.Fatal(err)
	}
	note.Series = "BC01"
	if _, err := note.Calculate(); err == nil {
		t.Error("la serie debe seguir al comprobante que modifica")
	}
	note.Series, note.Type, note.ReasonCode = "FD01", DebitNote, "07"
	if _, err := note.Calculate(); err == nil {
		t.Error("el motivo 07 no es de una nota de débito")
	}
}

func TestRUC(t *testing.T) {
	for ruc, valid := range map[string]bool{
		"20000000001": true, "20131312955": true, "20131312956": false, "2000000000": false, "2000000000a": false, "": false,
	} {
		if ValidRUC(ruc) != valid {
			t.Errorf("ValidRUC(%q) = %v", ruc, !valid)
		}
	}
}

func TestWords(t *testing.T) {
	for amount, want := range map[string]string{
		"0":          "CERO CON 00/100 SOLES",
		"1.05":       "UNO CON 05/100 SOLES",
		"21":         "VEINTIUNO CON 00/100 SOLES",
		"100":        "CIEN CON 00/100 SOLES",
		"118.50":     "CIENTO DIECIOCHO CON 50/100 SOLES",
		"1000":       "MIL CON 00/100 SOLES",
		"21031":      "VEINTIÚN MIL TREINTA Y UNO CON 00/100 SOLES",
		"1000000":    "UN MILLÓN CON 00/100 SOLES",
		"31000001.1": "TREINTA Y UN MILLONES UNO CON 10/100 SOLES",
	} {
		if got := inWords(dec(amount), PEN); got != want {
			t.Errorf("%s = %q, se esperaba %q", amount, got, want)
		}
	}
}
