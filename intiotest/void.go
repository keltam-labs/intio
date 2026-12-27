package intiotest

import (
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"net/http"
	"strings"

	"github.com/keltam-labs/intio/sunat"
)

// alreadyPresented es el código con que el simulador rechaza una baja repetida.
const alreadyPresented = 2324

// summary recibe una baja y da un ticket. El resultado queda decidido aquí, y
// se entrega en ticket.
func (s *Simulator) summary(w http.ResponseWriter, call request, fault Fault) {
	name := strings.TrimSuffix(call.Summary.FileName, ".zip")
	id, content, err := open(name, call.Username, call.Summary.Content, voidPattern)
	if err != nil {
		soapFault(w, 306, err.Error())
		return
	}
	if _, err := sunat.VerifySignature(content); err != nil {
		soapFault(w, 2335, err.Error())
		return
	}
	var void struct {
		Facturas []struct {
			Type   string `xml:"DocumentTypeCode"`
			Series string `xml:"DocumentSerialID"`
			Number string `xml:"DocumentNumberID"`
		} `xml:"VoidedDocumentsLine"`
		Boletas []struct {
			Type string `xml:"DocumentTypeCode"`
			ID   string `xml:"ID"`
		} `xml:"SummaryDocumentsLine"`
	}
	if err := xml.Unmarshal(content, &void); err != nil {
		soapFault(w, 306, err.Error())
		return
	}
	var names []string
	for _, line := range void.Facturas {
		names = append(names, fmt.Sprintf("%s-%s-%s-%s", name[:11], line.Type, line.Series, line.Number))
	}
	for _, line := range void.Boletas {
		names = append(names, fmt.Sprintf("%s-%s-%s", name[:11], line.Type, line.ID))
	}
	switch fault.Kind {
	case Duplicate:
		soapFault(w, 1033, "La baja fue registrada previamente")
		return
	case RejectFault:
		soapFault(w, or(fault.Code, 2800), "Rechazo del simulador")
		return
	}

	s.mu.Lock()
	code, description := 0, "ha sido aceptada"
	if _, exists := s.records[name]; exists {
		code, description = alreadyPresented, "ya fue presentada"
	} else if fault.Kind == Reject {
		code, description = or(fault.Code, 2800), "ha sido rechazada"
	}
	for _, voided := range names {
		if record := s.records[voided]; code == 0 && (!record.Accepted || record.Voided) {
			code, description = 2800, "cita un comprobante que no está vigente: "+voided
		}
	}
	cdr, err := buildCDR(id, name, code, description, "")
	if err != nil {
		s.mu.Unlock()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if code != alreadyPresented {
		s.put(Record{Name: name, Accepted: code == 0, XML: content, cdr: cdr})
	}
	if code == 0 {
		for _, voided := range names {
			record := s.records[voided]
			record.Voided = true
			s.put(record)
		}
	}
	pending := 0
	if fault.Kind == Processing {
		pending = 2
	}
	number := s.issue(&ticket{cdr: cdr, pending: pending})
	s.mu.Unlock()

	if fault.Kind == DropAfter {
		panic(http.ErrAbortHandler)
	}
	respond(w, http.StatusOK, `<ns:sendSummaryResponse xmlns:ns="http://service.sunat.gob.pe"><ticket>`+number+`</ticket></ns:sendSummaryResponse>`)
}

// ticketPending es el código de un ticket en proceso.
const ticketPending = "98"

// issue guarda un ticket y devuelve su número. Se llama con mu tomado.
func (s *Simulator) issue(t *ticket) string {
	number := fmt.Sprintf("SIM-%d", len(s.tickets)+1)
	s.tickets[number] = t
	s.write(entry{Ticket: number, CDR: t.cdr, Code: t.code})
	return number
}

func (s *Simulator) ticket(w http.ResponseWriter, call request, fault Fault) {
	s.mu.Lock()
	found := s.tickets[strings.TrimSpace(call.Ticket.Number)]
	pending := found != nil && found.pending > 0
	if pending {
		found.pending--
	}
	s.mu.Unlock()
	status := `<statusCode>` + ticketPending + `</statusCode>`
	switch {
	case fault.Kind == DropAfter:
		panic(http.ErrAbortHandler)
	case found == nil:
		soapFault(w, 127, "El ticket no existe")
		return
	case fault.Kind == UnreadableCDR:
		status = `<content>` + base64.StdEncoding.EncodeToString([]byte("PK dañado")) + `</content><statusCode>0</statusCode>`
	case !pending:
		code := "0"
		if cdr, err := sunat.ReadCDR(found.cdr); err != nil || !cdr.Accepted() {
			code = "99"
		}
		status = `<content>` + base64.StdEncoding.EncodeToString(found.cdr) + `</content><statusCode>` + code + `</statusCode>`
	}
	respond(w, http.StatusOK, `<ns:getStatusResponse xmlns:ns="http://service.sunat.gob.pe"><status>`+status+`</status></ns:getStatusResponse>`)
}
