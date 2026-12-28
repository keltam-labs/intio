package cpe

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

// Waybill es una guía de remisión: la del remitente (SenderWaybill) o la del
// transportista (CarrierWaybill). No tiene importes.
type Waybill struct {
	Type     Type
	Series   string // empieza con T la del remitente y con V la del transportista
	Number   int
	IssuedAt time.Time
	// StartDate es cuándo empieza el traslado, o cuándo recibe los bienes el
	// transportista si el traslado es público.
	StartDate Date

	// Recipient es el destinatario. Sender es el remitente, solo en la guía del
	// transportista: en la otra es el emisor.
	Recipient Customer
	Sender    *Customer

	Origin, Destination Stop
	// Weight es el peso bruto total, y WeightUnit, KGM o TNE; vacío es KGM.
	Weight     decimal.Decimal
	WeightUnit string
	Items      []Item
	Related    []Related
	Notes      []string

	// Vehicles y Drivers van con el principal primero. Son obligatorios en la
	// guía del transportista y en el transporte privado. En el público son
	// opcionales: los del transportista.
	Vehicles []Vehicle
	Drivers  []Driver
	// Authorization es la autorización especial del emisor, opcional.
	Authorization *Authorization
	// EmptyVehicleReturn y EmptyPackagingReturn indican un retorno con el
	// vehículo vacío o con envases vacíos.
	EmptyVehicleReturn, EmptyPackagingReturn bool

	// Lo que sigue solo lo lleva la guía del remitente.

	Reason     TransferReason
	ReasonText string // obligatorio si Reason es OtherReason
	Transport  Transport
	// Carrier es el transportista de un traslado público.
	Carrier *Carrier
	// HandoverDate es cuándo se entregan los bienes al transportista, opcional.
	HandoverDate Date
	Packages     int // número de bultos, opcional
	// FullDeclaration indica, en Import o Exportation, que se traslada todo lo de
	// la DAM o DS: Items no necesita Customs.
	FullDeclaration bool
	// LightVehicle indica un vehículo de categoría M1 o L: no informa placa ni
	// conductor.
	LightVehicle bool

	// Lo que sigue solo lo lleva la guía del transportista.

	// MTC es el registro del emisor en el Ministerio de Transportes, opcional.
	MTC string
	// FreightPayer es quien paga el flete, si no es el remitente.
	FreightPayer *Customer
	// Subcontractor es la empresa de transporte que subcontrató al emisor.
	// PaidBySubcontractor indica que ella paga el flete.
	Subcontractor       *Customer
	PaidBySubcontractor bool
}

// Authorization es una autorización especial, como la de SUCAMEC.
type Authorization struct {
	Entity string // código de la entidad que la emite, de dos dígitos
	Number string
}

// Stop es el punto de partida o de llegada de un traslado.
type Stop struct {
	Place
	// Establishment es el código del establecimiento anexo. RUC es su dueño;
	// vacío es el emisor.
	Establishment, RUC string
}

// Item es un bien que se traslada.
type Item struct {
	Code        string // código propio, opcional
	Description string
	Unit        string // catálogo 03; vacío es NIU (unidad)
	Quantity    decimal.Decimal
	// Customs es obligatorio en Import y Exportation, salvo con FullDeclaration.
	Customs *Customs
}

// Customs ubica un bien en una declaración aduanera.
type Customs struct {
	Declaration string // número de la DAM o DS, como «118-2026-10-123456»
	Series      int    // número de serie dentro de ella
}

// Declaraciones aduaneras que sustentan una importación o exportación.
const (
	CustomsDeclaration    Type = "50" // DAM
	SimplifiedDeclaration Type = "52" // DS
)

// Related es un documento que sustenta el traslado.
type Related struct {
	Reference
	// Issuer es quien lo emitió; con Number vacío, el emisor de la guía.
	Issuer Customer
}

// Vehicle es un vehículo. La placa va sin guion.
type Vehicle struct {
	Plate string
	// Card es la Tarjeta Única de Circulación o el certificado de habilitación
	// vehicular, opcional.
	Card          string
	Authorization *Authorization // opcional
}

// Driver es un conductor.
type Driver struct {
	Identity            Identity
	Number              string
	FirstName, LastName string
	License             string
}

// Carrier es la empresa que traslada los bienes.
type Carrier struct {
	RUC, Name string
	MTC       string // opcional
	// Authorization es su autorización especial, opcional.
	Authorization *Authorization
}

// Transport es la modalidad del traslado, del catálogo 18.
type Transport string

const (
	PublicTransport  Transport = "01" // lo hace un tercero
	PrivateTransport Transport = "02" // lo hace el emisor
)

// TransferReason es el motivo del traslado, del catálogo 20.
type TransferReason string

const (
	Sale                  TransferReason = "01"
	Purchase              TransferReason = "02"
	SaleToThirdParty      TransferReason = "03" // venta con entrega a terceros
	BetweenEstablishments TransferReason = "04" // de la misma empresa
	Consignment           TransferReason = "05"
	Return                TransferReason = "06"
	PickupTransformed     TransferReason = "07" // recojo de bienes transformados
	Import                TransferReason = "08"
	Exportation           TransferReason = "09"
	OtherReason           TransferReason = "13"
	SaleToConfirm         TransferReason = "14" // venta sujeta a confirmación del comprador
	ForTransformation     TransferReason = "17"
	ItinerantIssuer       TransferReason = "18"
)

var reasonNames = map[TransferReason]string{
	Sale: "Venta", Purchase: "Compra", SaleToThirdParty: "Venta con entrega a terceros",
	BetweenEstablishments: "Traslado entre establecimientos de la misma empresa", Consignment: "Consignación",
	Return: "Devolución", PickupTransformed: "Recojo de bienes transformados",
	Import: "Importación", Exportation: "Exportación", OtherReason: "Otros",
	SaleToConfirm: "Venta sujeta a confirmación del comprador", ForTransformation: "Traslado de bienes para transformación",
	ItinerantIssuer: "Traslado emisor itinerante de comprobantes de pago",
}

// Name es el motivo en palabras.
func (r TransferReason) Name() string { return reasonNames[r] }

// relatedNames son los documentos del catálogo 61 que admite Intio.
var relatedNames = map[Type]string{
	Factura: "Factura", Boleta: "Boleta de Venta", "04": "Liquidación de Compra", SenderWaybill: "Guía de Remisión Remitente",
	"12": "Ticket o cinta emitido por máquina registradora", CarrierWaybill: "Guía de Remisión Transportista",
	"48": "Comprobante de Operaciones - Ley N° 29972", "49": "Constancia de Depósito - IVAP",
	CustomsDeclaration: "Declaración Aduanera de Mercancías", SimplifiedDeclaration: "Declaración Simplificada",
	"65": "Autorización de Circulación para transportar MATPEL - Callao",
	"66": "Autorización de Circulación para transporte de carga y mercancías en Lima Metropolitana",
	"67": "Permiso de Operación Especial para el servicio de transporte de MATPEL - MTC",
	"68": "Habilitación Sanitaria de Transporte Terrestre de Productos Pesqueros y Acuícolas",
	"69": "Permiso / Autorización de operación de transporte de mercancías",
	"71": "Resolución de Adjudicación de bienes - SUNAT", "72": "Resolución de Comiso de bienes - SUNAT",
	"73": "Guía de Transporte Forestal o de Fauna - SERFOR", "74": "Guía de Tránsito - SUCAMEC",
	"75": "Autorización para operar como empresa de Saneamiento Ambiental - MINSA",
	"76": "Autorización para manejo y recojo de residuos sólidos peligrosos y no peligrosos",
	"77": "Certificado fitosanitario la movilización de plantas, productos vegetales, y otros artículos reglamentados",
	"78": "Registro Único de Usuarios y Transportistas de Alcohol Etílico", "80": "Constancia de Depósito - Detracción",
	"81": "Código de autorización emitida por el SCOP", "82": "Declaración jurada de mudanza", "91": "Manifiesto de carga",
	"92": "Cita / Orden de Entrega de Mercancías del Terminal Portuario", "93": "Documento ZOFRATACNA", "94": "Solicitud de traslado - ZED",
	"95": "Solicitud de traslado - ZOFRATACNA",
}

// Los demás documentos sirven en las dos guías.
var (
	senderRelated  = []Type{CustomsDeclaration, SimplifiedDeclaration, "71", "72", "73", "74", "75", "76", "77", "78", "81", "91", "92"}
	carrierRelated = []Type{CarrierWaybill, "65", "66", "67", "68", "69", "82", "93", "94", "95"}
)

// Name es el tipo de documento en palabras.
func (r Related) Name() string { return relatedNames[r.Type] }

// IsWaybill dice si es una guía de remisión.
func (t Type) IsWaybill() bool { return t == SenderWaybill || t == CarrierWaybill }

var (
	platePattern   = regexp.MustCompile(`^[A-Z0-9]{6,8}$`)
	licensePattern = regexp.MustCompile(`^[A-Z0-9]{9,10}$`)
	mtcPattern     = regexp.MustCompile(`^[A-Z0-9]{1,20}$`)
	relatedPattern = regexp.MustCompile(`^[A-Za-z0-9-]{1,20}$`)
	// customsPattern es aduana, año, régimen y número.
	customsPattern       = regexp.MustCompile(`^\d{3}-\d{4}-\d{2}-\d{6}$`)
	cardPattern          = regexp.MustCompile(`^[A-Z0-9]{10,15}$`)
	twoDigits            = regexp.MustCompile(`^\d{2}$`)
	authorizationPattern = regexp.MustCompile(`^[A-Za-z0-9/.-]{1,50}$`)
)

const (
	maxSecondary = 2 // vehículos y conductores además del principal
	maxItems     = 2000
	maxRelated   = 100
)

// ID identifica la guía.
func (w *Waybill) ID() ID { return ID{w.Type, w.Series, w.Number} }

// Calculate valida la guía. No tiene importes.
func (w *Waybill) Calculate() (Totals, error) {
	var c checker
	carrier := w.Type == CarrierWaybill
	if c.check(w.Type.IsWaybill(), "Type", "debe ser SenderWaybill o CarrierWaybill") {
		prefix := map[Type]string{SenderWaybill: "T", CarrierWaybill: "V"}[w.Type]
		c.check(seriesPattern.MatchString(w.Series) && strings.HasPrefix(w.Series, prefix), "Series", "son 4 letras o números y empieza con %s", prefix)
	}
	c.check(w.Number > 0 && w.Number <= maxNumber, "Number", "va de 1 a %d", maxNumber)
	issued := c.check(!w.IssuedAt.IsZero(), "IssuedAt", "es obligatorio")
	if c.check(w.StartDate.Valid(), "StartDate", "no es una fecha") && issued {
		c.check(!DateOf(w.IssuedAt).After(w.StartDate), "StartDate", "es anterior a la emisión")
	}
	c.party(w.Recipient, "Recipient")
	c.stop(w.Origin, "Origin")
	c.stop(w.Destination, "Destination")
	c.check(w.Weight.IsPositive() && w.Weight.Equal(w.Weight.Round(3)), "Weight", "es mayor que cero, con hasta 3 decimales")
	c.check(slices.Contains([]string{"", "KGM", "TNE"}, w.WeightUnit), "WeightUnit", "debe ser KGM o TNE")
	c.check(len(w.Items) > 0 && len(w.Items) <= maxItems, "Items", "va de 1 a %d bienes", maxItems)
	for n, item := range w.Items {
		field := fmt.Sprintf("Items[%d]", n)
		c.text(item.Description, field+".Description", true, 500)
		c.text(item.Code, field+".Code", false, 30)
		c.check(item.Unit == "" || unitPattern.MatchString(item.Unit), field+".Unit", "no es una unidad del catálogo 03")
		c.check(item.Quantity.IsPositive() && item.Quantity.Equal(item.Quantity.Round(10)), field+".Quantity", "es mayor que cero, con hasta 10 decimales")
	}
	c.check(len(w.Related) <= maxRelated, "Related", "admite hasta %d documentos", maxRelated)
	for n, related := range w.Related {
		field := fmt.Sprintf("Related[%d]", n)
		wrong := senderRelated
		if !carrier {
			wrong = carrierRelated
		}
		c.check(related.Name() != "" && !slices.Contains(wrong, related.Type), field+".Type", "tipo %q no admitido en esta guía", related.Type)
		if related.Type == CustomsDeclaration || related.Type == SimplifiedDeclaration {
			c.check(customsPattern.MatchString(related.Number), field+".Number", "se escribe como 118-2026-10-123456")
		} else {
			c.check(relatedPattern.MatchString(related.Number), field+".Number", "no es un número de documento")
		}
		if related.Issuer.Number != "" {
			c.identity(related.Issuer.Identity, related.Issuer.Number, field+".Issuer")
		}
	}
	for n, note := range w.Notes {
		c.text(note, fmt.Sprintf("Notes[%d]", n), true, 250)
	}
	c.authorization(w.Authorization, "Authorization")
	c.check(!w.EmptyVehicleReturn || !w.EmptyPackagingReturn, "EmptyVehicleReturn", "no va junto con EmptyPackagingReturn")
	if carrier {
		c.carrierWaybill(w)
	} else {
		c.senderWaybill(w)
	}
	return Totals{}, c.result()
}

func (c *checker) carrierWaybill(w *Waybill) {
	if c.check(w.Sender != nil, "Sender", "es obligatorio en la guía del transportista") {
		c.party(*w.Sender, "Sender")
	}
	c.crew(w)
	c.check(w.MTC == "" || mtcPattern.MatchString(w.MTC), "MTC", "son hasta 20 letras o números")
	if w.FreightPayer != nil {
		c.party(*w.FreightPayer, "FreightPayer")
	}
	if w.Subcontractor != nil {
		c.party(*w.Subcontractor, "Subcontractor")
		c.check(w.Subcontractor.Identity == RUC, "Subcontractor.Identity", "se identifica con RUC")
	}
	if w.PaidBySubcontractor {
		c.check(w.Subcontractor != nil && w.FreightPayer == nil, "PaidBySubcontractor", "necesita Subcontractor y no va con FreightPayer")
	}
	c.check(w.Reason == "" && w.ReasonText == "" && w.Transport == "" && w.Carrier == nil && w.HandoverDate.IsZero() && w.Packages == 0 && !w.FullDeclaration && !w.LightVehicle,
		"Type", "el motivo, la modalidad, el transportista, los bultos, la DAM y LightVehicle son de la guía del remitente")
	for n, item := range w.Items {
		c.check(item.Customs == nil, fmt.Sprintf("Items[%d].Customs", n), "es de la guía del remitente")
	}
}

func (c *checker) senderWaybill(w *Waybill) {
	c.check(w.Reason.Name() != "", "Reason", "motivo %q no admitido", w.Reason)
	c.text(w.ReasonText, "ReasonText", w.Reason == OtherReason, 100)
	c.check(w.Packages >= 0 && w.Packages <= 999999, "Packages", "va de 0 a 999999")
	switch w.Transport {
	case PublicTransport:
		if c.check(w.Carrier != nil, "Carrier", "es obligatorio en el transporte público") {
			c.check(ValidRUC(w.Carrier.RUC), "Carrier.RUC", "no es un RUC válido")
			c.name(w.Carrier.Name, "Carrier.Name")
			c.check(w.Carrier.MTC == "" || mtcPattern.MatchString(w.Carrier.MTC), "Carrier.MTC", "son hasta 20 letras o números")
			c.authorization(w.Carrier.Authorization, "Carrier.Authorization")
		}
		if !w.HandoverDate.IsZero() && c.check(w.HandoverDate.Valid(), "HandoverDate", "no es una fecha") {
			c.check(!DateOf(w.IssuedAt).After(w.HandoverDate), "HandoverDate", "es anterior a la emisión")
		}
		if w.CarrierCrew() {
			c.crew(w)
		}
	case PrivateTransport:
		c.check(w.Carrier == nil, "Carrier", "solo va en el transporte público")
		c.check(w.HandoverDate.IsZero(), "HandoverDate", "solo va en el transporte público")
		if w.LightVehicle {
			c.check(len(w.Vehicles) <= 1 && len(w.Drivers) == 0, "LightVehicle", "no lleva conductores ni más de un vehículo")
			for n, vehicle := range w.Vehicles {
				c.check(platePattern.MatchString(vehicle.Plate), fmt.Sprintf("Vehicles[%d].Plate", n), "son de 6 a 8 letras o números, sin guion")
			}
		} else {
			c.crew(w)
		}
	default:
		c.check(false, "Transport", "debe ser PublicTransport o PrivateTransport")
	}
	if w.Reason == BetweenEstablishments {
		c.check(w.Origin.Establishment != "" && w.Destination.Establishment != "", "Origin.Establishment",
			"entre establecimientos de la misma empresa, la partida y la llegada llevan su código")
	}
	c.customs(w)
	c.check(w.Sender == nil && w.MTC == "" && w.FreightPayer == nil && w.Subcontractor == nil && !w.PaidBySubcontractor,
		"Type", "el remitente, el MTC, quien paga el flete y el subcontratador son de la guía del transportista")
}

// CarrierCrew dice si una guía de transporte público informa el vehículo y los
// conductores del transportista.
func (w *Waybill) CarrierCrew() bool {
	return w.Transport == PublicTransport && (len(w.Vehicles) > 0 || len(w.Drivers) > 0)
}

func (c *checker) customs(w *Waybill) {
	foreign := w.Reason == Import || w.Reason == Exportation
	declared := slices.ContainsFunc(w.Related, func(r Related) bool { return r.Type == CustomsDeclaration || r.Type == SimplifiedDeclaration })
	c.check(foreign == declared, "Related", "la importación y la exportación citan la DAM o DS, y solo ellas")
	c.check(foreign || !w.FullDeclaration, "FullDeclaration", "solo va en una importación o exportación")
	for n, item := range w.Items {
		field := fmt.Sprintf("Items[%d].Customs", n)
		if item.Customs == nil {
			c.check(!foreign || w.FullDeclaration, field, "es obligatorio en una importación o exportación")
			continue
		}
		c.check(foreign, field, "solo va en una importación o exportación")
		c.check(customsPattern.MatchString(item.Customs.Declaration), field+".Declaration", "se escribe como 118-2026-10-123456")
		c.check(item.Customs.Series > 0 && item.Customs.Series <= 9999, field+".Series", "va de 1 a 9999")
	}
}

func (c *checker) authorization(a *Authorization, field string) {
	if a != nil {
		c.check(twoDigits.MatchString(a.Entity), field+".Entity", "son 2 dígitos")
		c.check(authorizationPattern.MatchString(a.Number), field+".Number", "son hasta 50 letras o números")
	}
}

func (c *checker) crew(w *Waybill) {
	c.check(len(w.Vehicles) > 0 && len(w.Vehicles) <= 1+maxSecondary, "Vehicles", "va de 1 a %d vehículos", 1+maxSecondary)
	for n, vehicle := range w.Vehicles {
		field := fmt.Sprintf("Vehicles[%d]", n)
		c.check(platePattern.MatchString(vehicle.Plate), field+".Plate", "son de 6 a 8 letras o números, sin guion")
		c.check(vehicle.Card == "" || cardPattern.MatchString(vehicle.Card), field+".Card", "son de 10 a 15 letras mayúsculas o números")
		c.authorization(vehicle.Authorization, field+".Authorization")
	}
	c.check(len(w.Drivers) > 0 && len(w.Drivers) <= 1+maxSecondary, "Drivers", "va de 1 a %d conductores", 1+maxSecondary)
	for n, driver := range w.Drivers {
		field := fmt.Sprintf("Drivers[%d]", n)
		c.identity(driver.Identity, driver.Number, field)
		c.check(driver.Identity != RUC, field+".Identity", "un conductor no se identifica con RUC")
		c.text(driver.FirstName, field+".FirstName", true, 250)
		c.text(driver.LastName, field+".LastName", true, 250)
		c.check(licensePattern.MatchString(driver.License), field+".License", "son 9 o 10 letras o números")
	}
}

func (c *checker) stop(s Stop, field string) {
	c.check(ubigeoPattern.MatchString(s.Ubigeo), field+".Ubigeo", "son 6 dígitos")
	c.text(s.Address, field+".Address", true, 500)
	c.check(s.Establishment == "" || fourDigits.MatchString(s.Establishment), field+".Establishment", "son 4 dígitos")
	c.check(s.RUC == "" || ValidRUC(s.RUC), field+".RUC", "no es un RUC válido")
}

func (c *checker) party(p Customer, field string) {
	c.identity(p.Identity, p.Number, field)
	c.name(p.Name, field+".Name")
}

func (c *checker) identity(kind Identity, number, field string) {
	if !c.check(slices.Contains(identities, kind) && kind != WithoutDocument, field+".Identity", "tipo %q no admitido", kind) {
		return
	}
	switch kind {
	case RUC:
		c.check(ValidRUC(number), field+".Number", "no es un RUC válido")
	case DNI:
		c.check(dniPattern.MatchString(number), field+".Number", "un DNI son 8 dígitos")
	default:
		c.check(identityPattern.MatchString(number), field+".Number", "son hasta 15 letras o números")
	}
}
