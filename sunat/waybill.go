package sunat

import (
	"strconv"

	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/internal/xmlw"
)

var waybillForm = form{root: "DespatchAdvice"}

const shipmentPrefix = "SUNAT_Envio"

// waybillXML sigue el orden de elementos del XSD DespatchAdvice-2.
func waybillXML(w *cpe.Waybill, issuer cpe.Issuer) *xmlw.Node {
	root := head(waybillForm, w.ID(), cpe.DateOf(w.IssuedAt))
	root.Append(
		cbc("IssueTime", w.IssuedAt.In(cpe.Lima).Format("15:04:05")),
		cbc("DespatchAdviceTypeCode", string(w.Type)))
	for _, note := range w.Notes {
		root.Append(cbc("Note", note))
	}
	self := cpe.Customer{Identity: cpe.RUC, Number: issuer.RUC, Name: issuer.Name}
	for _, related := range w.Related {
		by := related.Issuer
		if by.Number == "" {
			by = self
		}
		root.Append(cac("AdditionalDocumentReference",
			cbc("ID", related.Number),
			cbc("DocumentTypeCode", string(related.Type), "listAgencyName", "PE:SUNAT", "listName", "Documento relacionado al transporte",
				"listURI", catalogURI+"61"),
			cbc("DocumentType", related.Name()),
			cac("IssuerParty", identification(by.Identity, by.Number))))
	}
	root.Append(
		signatureReference(w.ID().String(), issuer),
		cac("DespatchSupplierParty", party(self)),
		cac("DeliveryCustomerParty", party(w.Recipient)))
	if w.FreightPayer != nil {
		root.Append(cac("OriginatorCustomerParty", party(*w.FreightPayer)))
	}
	root.Append(shipment(w, issuer))
	for n, item := range w.Items {
		unit := item.Unit
		if unit == "" {
			unit = "NIU"
		}
		id := strconv.Itoa(n + 1)
		product := cac("Item", cbc("Description", item.Description))
		if item.Code != "" {
			product.Append(cac("SellersItemIdentification", cbc("ID", item.Code)))
		}
		if item.Customs != nil {
			product.Append(
				property("7021", "Numeración de la DAM o DS", cbc("Value", item.Customs.Declaration)),
				property("7023", "Número de serie en la DAM o DS", cbc("Value", strconv.Itoa(item.Customs.Series))))
		}
		root.Append(cac("DespatchLine",
			cbc("ID", id),
			cbc("DeliveredQuantity", item.Quantity.String(), "unitCode", unit),
			cac("OrderLineReference", cbc("LineID", id)),
			product))
	}
	return root
}

func shipment(w *cpe.Waybill, issuer cpe.Issuer) *xmlw.Node {
	node := cac("Shipment", cbc("ID", shipmentPrefix))
	if w.Reason != "" {
		text := w.ReasonText
		if text == "" {
			text = w.Reason.Name()
		}
		node.Append(cbc("HandlingCode", string(w.Reason)), cbc("HandlingInstructions", text))
	}
	unit := w.WeightUnit
	if unit == "" {
		unit = "KGM"
	}
	node.Append(cbc("GrossWeightMeasure", w.Weight.StringFixed(3), "unitCode", unit))
	if w.Packages > 0 {
		node.Append(cbc("TotalTransportHandlingUnitQuantity", strconv.Itoa(w.Packages)))
	}
	for _, flag := range []struct {
		on   bool
		name string
	}{
		{w.LightVehicle, "_IndicadorTrasladoVehiculoM1L"},
		{w.EmptyPackagingReturn, "_IndicadorRetornoVehiculoEnvaseVacio"},
		{w.EmptyVehicleReturn, "_IndicadorRetornoVehiculoVacio"},
		{w.CarrierCrew(), "_IndicadorVehiculoConductoresTransp"},
		{w.FullDeclaration, "_IndicadorTrasladoTotalDAMoDS"},
		{w.Subcontractor != nil, "_IndicadorTrasporteSubcontratado"}, // SUNAT lo escribe así
		{w.PaidBySubcontractor, "_IndicadorPagadorFlete_Subcontratador"},
		{w.Type == cpe.CarrierWaybill && w.FreightPayer == nil && !w.PaidBySubcontractor, "_IndicadorPagadorFlete_Remitente"},
		{w.FreightPayer != nil, "_IndicadorPagadorFlete_Tercero"},
	} {
		if flag.on {
			node.Append(cbc("SpecialInstructions", shipmentPrefix+flag.name))
		}
	}
	if w.Subcontractor != nil {
		node.Append(cac("Consignment", cbc("ID", shipmentPrefix), cac("LogisticsOperatorParty", partyData(*w.Subcontractor)...)))
	}
	despatch := cac("Despatch", stop("DespatchAddress", w.Origin, issuer.RUC))
	if w.Sender != nil {
		despatch.Append(cac("DespatchParty", partyData(*w.Sender)...))
	} else if w.Authorization != nil {
		despatch.Append(cac("DespatchParty", authorizedAgent(w.Authorization)))
	}
	node.Append(stage(w), cac("Delivery", stop("DeliveryAddress", w.Destination, issuer.RUC), despatch))
	if len(w.Vehicles) > 0 {
		main := w.Vehicles[0]
		equipment := cac("TransportEquipment", cbc("ID", main.Plate), card(main))
		for _, other := range w.Vehicles[1:] {
			equipment.Append(cac("AttachedTransportEquipment", cbc("ID", other.Plate), card(other), vehicleAuthorization(other)))
		}
		equipment.Append(vehicleAuthorization(main))
		node.Append(cac("TransportHandlingUnit", equipment))
	}
	return node
}

func card(v cpe.Vehicle) *xmlw.Node {
	if v.Card == "" {
		return nil
	}
	return cac("ApplicableTransportMeans", cbc("RegistrationNationalityID", v.Card))
}

func vehicleAuthorization(v cpe.Vehicle) *xmlw.Node {
	if v.Authorization == nil {
		return nil
	}
	return cac("ShipmentDocumentReference", authorizationNumber("ID", v.Authorization))
}

func authorizedAgent(a *cpe.Authorization) *xmlw.Node {
	if a == nil {
		return nil
	}
	return cac("AgentParty", cac("PartyLegalEntity", authorizationNumber("CompanyID", a)))
}

func authorizationNumber(name string, a *cpe.Authorization) *xmlw.Node {
	return cbc(name, a.Number, "schemeID", a.Entity, "schemeName", "Entidad Autorizadora", "schemeAgencyName", "PE:SUNAT")
}

func stage(w *cpe.Waybill) *xmlw.Node {
	node := cac("ShipmentStage")
	if w.Transport != "" {
		node.Append(cbc("TransportModeCode", string(w.Transport)))
	}
	node.Append(cac("TransitPeriod", cbc("StartDate", w.StartDate.String())))
	switch {
	case w.Carrier != nil:
		entity := cac("PartyLegalEntity", cbc("RegistrationName", w.Carrier.Name))
		if w.Carrier.MTC != "" {
			entity.Append(cbc("CompanyID", w.Carrier.MTC))
		}
		node.Append(cac("CarrierParty", identification(cpe.RUC, w.Carrier.RUC), entity, authorizedAgent(w.Carrier.Authorization)))
	case w.Type == cpe.CarrierWaybill && (w.MTC != "" || w.Authorization != nil):
		node.Append(cac("CarrierParty"))
		self := node.Children[len(node.Children)-1]
		if w.MTC != "" {
			self.Append(cac("PartyLegalEntity", cbc("CompanyID", w.MTC)))
		}
		self.Append(authorizedAgent(w.Authorization))
	}
	if !w.HandoverDate.IsZero() {
		node.Append(cac("LoadingTransportEvent", cbc("OccurrenceDate", w.HandoverDate.String())))
	}
	for n, driver := range w.Drivers {
		title := "Principal"
		if n > 0 {
			title = "Secundario"
		}
		node.Append(cac("DriverPerson",
			identityNode(driver.Identity, driver.Number),
			cbc("FirstName", driver.FirstName),
			cbc("FamilyName", driver.LastName),
			cbc("JobTitle", title),
			cac("IdentityDocumentReference", cbc("ID", driver.License))))
	}
	return node
}

func stop(name string, s cpe.Stop, issuerRUC string) *xmlw.Node {
	node := cac(name, cbc("ID", s.Ubigeo, "schemeAgencyName", "PE:INEI", "schemeName", "Ubigeos"))
	if s.Establishment != "" {
		owner := s.RUC
		if owner == "" {
			owner = issuerRUC
		}
		node.Append(cbc("AddressTypeCode", s.Establishment,
			"listAgencyName", "PE:SUNAT", "listID", owner, "listName", "Establecimientos anexos"))
	}
	node.Append(addressLine(s.Address))
	return node
}

const catalogURI = "urn:pe:gob:sunat:cpe:see:gem:catalogos:catalogo"

func identityNode(kind cpe.Identity, number string) *xmlw.Node {
	return cbc("ID", number, "schemeID", string(kind), "schemeName", "Documento de Identidad",
		"schemeAgencyName", "PE:SUNAT", "schemeURI", catalogURI+"06")
}

func identification(kind cpe.Identity, number string) *xmlw.Node {
	return cac("PartyIdentification", identityNode(kind, number))
}

func partyData(p cpe.Customer) []*xmlw.Node {
	return []*xmlw.Node{identification(p.Identity, p.Number), cac("PartyLegalEntity", cbc("RegistrationName", p.Name))}
}

func party(p cpe.Customer) *xmlw.Node { return cac("Party", partyData(p)...) }
