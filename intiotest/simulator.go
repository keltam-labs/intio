// Package intiotest ofrece una SUNAT simulada para probar sin internet y sin
// validez tributaria. Produce a pedido las fallas que cuesta provocar en la
// real: servicio caído, cortes, rechazos o números repetidos.
package intiotest

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/keltam-labs/intio/internal/xmlw"
	"github.com/keltam-labs/intio/sunat"
)

// Kind es una falla que el simulador sabe producir.
type Kind string

const (
	Down           Kind = "down"            // HTTP 503, sin registrar
	DropBefore     Kind = "drop_before"     // corta la conexión sin registrar
	DropAfter      Kind = "drop_after"      // registra y corta sin responder
	Reject         Kind = "reject"          // CDR de rechazo
	RejectFault    Kind = "reject_fault"    // rechazo como SOAP Fault
	Observe        Kind = "observe"         // aceptado con una observación
	BadCredentials Kind = "bad_credentials" // usuario o clave incorrectos
	Duplicate      Kind = "duplicate"       // número ya registrado por otro sistema
	UnreadableCDR  Kind = "unreadable_cdr"  // registra y devuelve un CDR dañado
	Processing     Kind = "processing"      // la baja o la guía tarda: su ticket responde dos veces que sigue en proceso
	Slow           Kind = "slow"            // responde bien después de Delay
)

var kinds = []Kind{Down, DropBefore, DropAfter, Reject, RejectFault, Observe, BadCredentials, Duplicate, UnreadableCDR, Processing, Slow}

// Fault es una falla para la próxima llamada.
type Fault struct {
	Kind Kind `json:"kind"`
	// Code reemplaza el código de un rechazo o de una observación.
	Code int `json:"code,omitempty"`
	// Delay retrasa la respuesta, con cualquier Kind.
	Delay Duration `json:"delay,omitempty"`
}

// Duration es una duración que en JSON se escribe como «5s».
type Duration time.Duration

func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }

func (d *Duration) UnmarshalText(text []byte) error {
	parsed, err := time.ParseDuration(string(text))
	*d = Duration(parsed)
	return err
}

// Record es un comprobante que el simulador registró.
type Record struct {
	Name     string `json:"name"`
	Accepted bool   `json:"accepted"`
	Voided   bool   `json:"voided"`
	XML      []byte `json:"-"`
	cdr      []byte
}

// Simulator es la SUNAT simulada, como http.Handler. Atiende el envío y la
// consulta de CDR en cualquier ruta, la API de guías en las suyas y en /_sim/ su
// propio control.
type Simulator struct {
	mu      sync.Mutex
	faults  []Fault
	records map[string]Record
	tickets map[string]*ticket
	journal *os.File // nil: todo queda en memoria
	// denyToken rechaza el próximo pedido de token de la API de guías.
	denyToken bool
}

type ticket struct {
	cdr     []byte
	pending int
	code    int // error sin constancia, solo en una guía
}

// NewSimulator arma un simulador vacío.
func NewSimulator() *Simulator {
	return &Simulator{records: map[string]Record{}, tickets: map[string]*ticket{}}
}

// Next encola fallas: cada llamada siguiente consume una.
func (s *Simulator) Next(faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults = append(s.faults, faults...)
}

// Records son los comprobantes registrados, por nombre.
func (s *Simulator) Records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	records := make([]Record, 0, len(s.records))
	for _, record := range s.records {
		records = append(records, record)
	}
	slices.SortFunc(records, func(a, b Record) int { return strings.Compare(a.Name, b.Name) })
	return records
}

// Server es un simulador que escucha en 127.0.0.1.
type Server struct {
	*Simulator
	*httptest.Server
}

// NewServer levanta un simulador para una prueba. Hay que cerrarlo con Close.
func NewServer() *Server {
	simulator := NewSimulator()
	return &Server{simulator, httptest.NewServer(simulator)}
}

func (s *Simulator) pop() Fault {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.faults) == 0 {
		return Fault{}
	}
	fault := s.faults[0]
	s.faults = s.faults[1:]
	return fault
}

type request struct {
	Username string `xml:"Header>Security>UsernameToken>Username"`
	Password string `xml:"Header>Security>UsernameToken>Password"`
	Send     *struct {
		FileName string `xml:"fileName"`
		Content  string `xml:"contentFile"`
	} `xml:"Body>sendBill"`
	Summary *struct {
		FileName string `xml:"fileName"`
		Content  string `xml:"contentFile"`
	} `xml:"Body>sendSummary"`
	Ticket *struct {
		Number string `xml:"ticket"`
	} `xml:"Body>getStatus"`
	Status *struct {
		RUC    string `xml:"rucComprobante"`
		Type   string `xml:"tipoComprobante"`
		Series string `xml:"serieComprobante"`
		Number int    `xml:"numeroComprobante"`
	} `xml:"Body>getStatusCdr"`
}

func (s *Simulator) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasPrefix(r.URL.Path, "/_sim/") {
		s.control(w, r)
		return
	}
	if strings.Contains(r.URL.Path, tokenPath) || strings.Contains(r.URL.Path, waybillsPath) {
		s.rest(w, r)
		return
	}
	var call request
	if err := xml.NewDecoder(io.LimitReader(r.Body, 20<<20)).Decode(&call); err != nil || call.Send == nil && call.Status == nil && call.Summary == nil && call.Ticket == nil {
		http.Error(w, "el simulador atiende sendBill, sendSummary, getStatus y getStatusCdr", http.StatusBadRequest)
		return
	}
	fault := s.pop()
	if !wait(r, fault) {
		return
	}
	switch {
	case fault.Kind == Down:
		http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
	case fault.Kind == DropBefore:
		panic(http.ErrAbortHandler)
	case fault.Kind == BadCredentials, len(call.Username) <= 11 || call.Password == "":
		soapFault(w, 102, "Usuario o contraseña incorrectos")
	case call.Summary != nil:
		s.summary(w, call, fault)
	case call.Ticket != nil:
		s.ticket(w, call, fault)
	case call.Status != nil:
		s.status(w, call)
	default:
		s.send(w, call, fault)
	}
}

// wait cumple la demora de la falla; es falso si el cliente se fue antes.
func wait(r *http.Request, fault Fault) bool {
	if fault.Delay <= 0 {
		return true
	}
	select {
	case <-time.After(time.Duration(fault.Delay)):
		return true
	case <-r.Context().Done():
		return false
	}
}

func (s *Simulator) send(w http.ResponseWriter, call request, fault Fault) {
	name := strings.TrimSuffix(call.Send.FileName, ".zip")
	id, content, err := open(name, call.Username, call.Send.Content, namePattern)
	if err != nil {
		soapFault(w, 306, err.Error())
		return
	}
	if _, err := sunat.VerifySignature(content); err != nil {
		soapFault(w, 2335, err.Error())
		return
	}
	code, description, note := 0, "ha sido aceptado", ""
	switch fault.Kind {
	case Duplicate:
		soapFault(w, 1033, "El comprobante fue registrado previamente con otros datos")
		return
	case Reject, RejectFault:
		code, description = or(fault.Code, 2800), "ha sido rechazado"
	case Observe:
		note = fmt.Sprintf("%d - Observación del simulador", or(fault.Code, 4000))
	}
	cdr, err := buildCDR(id, name, code, description, note)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	s.mu.Lock()
	previous, exists := s.records[name]
	if !exists {
		s.put(Record{Name: name, Accepted: code == 0, XML: content, cdr: cdr})
	}
	s.mu.Unlock()

	switch {
	case exists && previous.Accepted:
		soapFault(w, 1033, "El comprobante fue registrado previamente")
	case exists:
		soapFault(w, 1032, "El comprobante ya está informado y se encuentra anulado o rechazado")
	case fault.Kind == DropAfter:
		panic(http.ErrAbortHandler)
	case fault.Kind == RejectFault:
		soapFault(w, code, "Rechazo del simulador")
	case fault.Kind == UnreadableCDR:
		respond(w, http.StatusOK, sendResponse([]byte("PK dañado")))
	default:
		respond(w, http.StatusOK, sendResponse(cdr))
	}
}

// status responde la consulta de CDR. Los códigos son los del simulador: no
// sirven como referencia de los de SUNAT.
func (s *Simulator) status(w http.ResponseWriter, call request) {
	name := fmt.Sprintf("%s-%s-%s-%d", call.Status.RUC, call.Status.Type, call.Status.Series, call.Status.Number)
	s.mu.Lock()
	record, found := s.records[name]
	s.mu.Unlock()
	code, message, content := "SIM-404", "El simulador no tiene ese comprobante", ""
	if found {
		code, message = "SIM-200", "El simulador tiene la constancia"
		content = "<content>" + base64.StdEncoding.EncodeToString(record.cdr) + "</content>"
	}
	respond(w, http.StatusOK, `<ns:getStatusCdrResponse xmlns:ns="http://service.sunat.gob.pe"><statusCdr>`+content+
		"<statusCode>"+code+"</statusCode><statusMessage>"+message+"</statusMessage></statusCdr></ns:getStatusCdrResponse>")
}

// control permite manejar el simulador desde fuera:
//
//	GET  /_sim/health    responde 200
//	POST /_sim/faults    encola una falla, como {"kind":"drop_after"}
//	GET  /_sim/records   lista los comprobantes registrados
//	POST /_sim/reset     borra los comprobantes y las fallas
func (s *Simulator) control(w http.ResponseWriter, r *http.Request) {
	switch r.Method + " " + r.URL.Path {
	case "GET /_sim/health":
		_, _ = io.WriteString(w, "ok\n")
	case "POST /_sim/faults":
		var fault Fault
		decoder := json.NewDecoder(io.LimitReader(r.Body, 1<<16))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&fault); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if !slices.Contains(kinds, fault.Kind) {
			http.Error(w, fmt.Sprintf("kind %q desconocido; hay %v", fault.Kind, kinds), http.StatusBadRequest)
			return
		}
		s.Next(fault)
		w.WriteHeader(http.StatusNoContent)
	case "GET /_sim/records":
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(s.Records())
	case "POST /_sim/reset":
		s.mu.Lock()
		s.faults, s.records, s.tickets, s.denyToken = nil, map[string]Record{}, map[string]*ticket{}, false
		err := s.truncate(0)
		s.mu.Unlock()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

var (
	namePattern = regexp.MustCompile(`^(\d{11})-(01|03|07|08|20|40)-([A-Z0-9]{4}-\d{1,8})$`)
	voidPattern = regexp.MustCompile(`^(\d{11})-(RA|RC|RR)-(\d{8}-\d{1,5})$`)
)

// open comprueba el nombre, el ZIP y que el XML sea del comprobante anunciado.
func open(name, username, encoded string, pattern *regexp.Regexp) (id string, content []byte, err error) {
	parts := pattern.FindStringSubmatch(name)
	if parts == nil {
		return "", nil, fmt.Errorf("el nombre %q no es válido", name)
	}
	if username[:11] != parts[1] {
		return "", nil, errors.New("el usuario es de otro RUC")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return "", nil, errors.New("el contenido no está en base64")
	}
	archive, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", nil, errors.New("el ZIP no se puede leer")
	}
	if len(archive.File) != 1 || archive.File[0].Name != name+".xml" {
		return "", nil, fmt.Errorf("el ZIP debe tener solo %s.xml", name)
	}
	reader, err := archive.File[0].Open()
	if err != nil {
		return "", nil, errors.New("el ZIP no se puede leer")
	}
	defer reader.Close()
	if content, err = io.ReadAll(io.LimitReader(reader, 20<<20)); err != nil {
		return "", nil, errors.New("el ZIP no se puede leer")
	}
	var document struct {
		XMLName xml.Name
		ID      string `xml:"ID"`
		RUC     string `xml:"AccountingSupplierParty>Party>PartyIdentification>ID"`
		VoidRUC string `xml:"AccountingSupplierParty>CustomerAssignedAccountID"`
		Sender  string `xml:"DespatchSupplierParty>Party>PartyIdentification>ID"`
		Agent   string `xml:"AgentParty>PartyIdentification>ID"`
	}
	if err := xml.Unmarshal(content, &document); err != nil {
		return "", nil, errors.New("el XML no se puede leer")
	}
	root := map[string]string{"01": "Invoice", "03": "Invoice", "07": "CreditNote", "08": "DebitNote", "RA": "VoidedDocuments", "RC": "SummaryDocuments",
		"20": "Retention", "40": "Perception", "RR": "VoidedDocuments",
		"09": "DespatchAdvice", "31": "DespatchAdvice"}[parts[2]]
	id = parts[3]
	if voidPattern.MatchString(name) {
		id = parts[2] + "-" + id
	}
	if document.XMLName.Local != root || document.ID != id || document.RUC+document.VoidRUC+document.Sender+document.Agent != parts[1] {
		return "", nil, errors.New("el XML no corresponde al nombre del archivo")
	}
	return id, content, nil
}

func buildCDR(id, name string, code int, description, note string) ([]byte, error) {
	if note != "" {
		note = "<cbc:Note>" + note + "</cbc:Note>"
	}
	qr := ""
	if waybillPattern.MatchString(name) && code == 0 {
		qr = "<cac:DocumentReference><cbc:ID>" + id + "</cbc:ID><cbc:DocumentDescription>https://simulado.invalid/" + name +
			"</cbc:DocumentDescription></cac:DocumentReference>"
	}
	content := `<?xml version="1.0" encoding="UTF-8"?>` +
		`<ar:ApplicationResponse xmlns:ar="urn:oasis:names:specification:ubl:schema:xsd:ApplicationResponse-2" ` +
		`xmlns:cac="urn:oasis:names:specification:ubl:schema:xsd:CommonAggregateComponents-2" ` +
		`xmlns:cbc="urn:oasis:names:specification:ubl:schema:xsd:CommonBasicComponents-2">` +
		`<cbc:ID>SIMULADO</cbc:ID>` + note +
		`<cac:DocumentResponse><cac:Response><cbc:ReferenceID>` + id + `</cbc:ReferenceID>` +
		fmt.Sprintf(`<cbc:ResponseCode>%d</cbc:ResponseCode>`, code) +
		`<cbc:Description>SIMULADO, sin validez tributaria: el comprobante ` + id + ` ` + description + `</cbc:Description>` +
		`</cac:Response>` + qr + `</cac:DocumentResponse></ar:ApplicationResponse>`
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	entry, err := w.Create("R-" + name + ".xml")
	if err == nil {
		_, err = entry.Write([]byte(content))
	}
	if err = errors.Join(err, w.Close()); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

func sendResponse(cdr []byte) string {
	return `<ns:sendBillResponse xmlns:ns="http://service.sunat.gob.pe"><applicationResponse>` +
		base64.StdEncoding.EncodeToString(cdr) + `</applicationResponse></ns:sendBillResponse>`
}

func soapFault(w http.ResponseWriter, code int, message string) {
	respond(w, http.StatusInternalServerError, fmt.Sprintf(
		`<soap-env:Fault><faultcode>soap-env:Client.%04d</faultcode><faultstring>%s</faultstring></soap-env:Fault>`,
		code, xmlw.EscapeText(message)))
}

func respond(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "text/xml; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, `<?xml version="1.0" encoding="UTF-8"?>`+
		`<soap-env:Envelope xmlns:soap-env="http://schemas.xmlsoap.org/soap/envelope/"><soap-env:Body>`+body+
		`</soap-env:Body></soap-env:Envelope>`)
}

func or(value, fallback int) int {
	if value != 0 {
		return value
	}
	return fallback
}
