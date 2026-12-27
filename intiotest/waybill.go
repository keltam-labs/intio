package intiotest

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/keltam-labs/intio/sunat"
)

var waybillPattern = regexp.MustCompile(`^(\d{11})-(09|31)-([A-Z0-9]{4}-\d{1,8})$`)

const (
	tokenPath    = "/clientessol/"
	waybillsPath = "/contribuyente/gem/comprobantes/"
)

// rest atiende la API de guías. Pedir el token no consume fallas: el cliente lo
// guarda, así que no se sabría cuándo. BadCredentials deja sin valor el token en
// uso y rechaza el siguiente pedido.
func (s *Simulator) rest(w http.ResponseWriter, r *http.Request) {
	if strings.Contains(r.URL.Path, tokenPath) {
		s.token(w, r)
		return
	}
	ruc, authorized := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer SIM-")
	fault := s.pop()
	if !wait(r, fault) {
		return
	}
	_, name, _ := strings.Cut(r.URL.Path, waybillsPath)
	number, status := strings.CutPrefix(name, "envios/")
	switch {
	case fault.Kind == Down:
		reply(w, http.StatusServiceUnavailable, map[string]string{"msg": "Service Unavailable"})
	case fault.Kind == DropBefore:
		panic(http.ErrAbortHandler)
	case fault.Kind == BadCredentials:
		s.mu.Lock()
		s.denyToken = true
		s.mu.Unlock()
		reply(w, http.StatusUnauthorized, map[string]string{"msg": "Unauthorized"})
	case !authorized:
		reply(w, http.StatusUnauthorized, map[string]string{"msg": "Unauthorized"})
	case status && r.Method == http.MethodGet:
		s.waybillStatus(w, number, fault)
	case r.Method == http.MethodPost:
		s.waybill(w, r, name, ruc, fault)
	default:
		http.NotFound(w, r)
	}
}

func (s *Simulator) token(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	denied := s.denyToken
	s.denyToken = false
	s.mu.Unlock()
	user := r.PostFormValue("username")
	if denied || r.PostFormValue("grant_type") != "password" || len(user) <= 11 || r.PostFormValue("password") == "" ||
		r.PostFormValue("client_id") == "" || r.PostFormValue("client_secret") == "" {
		reply(w, http.StatusBadRequest, map[string]string{"error": "access_denied"})
		return
	}
	reply(w, http.StatusOK, map[string]any{"access_token": "SIM-" + user[:11], "token_type": "JWT", "expires_in": 3600})
}

func (s *Simulator) waybill(w http.ResponseWriter, r *http.Request, name, ruc string, fault Fault) {
	refuse := func(code int, message string) {
		reply(w, http.StatusUnprocessableEntity, map[string]any{"cod": "422", "msg": "Error de validación",
			"errors": []map[string]string{{"cod": fmt.Sprintf("%04d", code), "msg": message}}})
	}
	var call struct {
		File struct {
			Name string `json:"nomArchivo"`
			ZIP  string `json:"arcGreZip"`
			Hash string `json:"hashZip"`
		} `json:"archivo"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 20<<20)).Decode(&call); err != nil {
		refuse(306, "el cuerpo no se puede leer")
		return
	}
	raw, _ := base64.StdEncoding.DecodeString(call.File.ZIP)
	if hash := sha256.Sum256(raw); call.File.Name != name+".zip" || call.File.Hash != hex.EncodeToString(hash[:]) {
		refuse(306, "el nombre o el resumen no corresponden al archivo")
		return
	}
	id, content, err := open(name, ruc, call.File.ZIP, waybillPattern)
	if err != nil {
		refuse(306, err.Error())
		return
	}
	if _, err := sunat.VerifySignature(content); err != nil {
		refuse(2335, err.Error())
		return
	}
	if fault.Kind == RejectFault {
		refuse(or(fault.Code, 2800), "Rechazo del simulador")
		return
	}

	code, description, note := 0, "ha sido aceptada", ""
	switch fault.Kind {
	case Reject:
		code, description = or(fault.Code, 2800), "ha sido rechazada"
	case Observe:
		note = fmt.Sprintf("%d - Observación del simulador", or(fault.Code, 4000))
	}
	cdr, err := buildCDR(id, name, code, description, note)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.mu.Lock()
	result := &ticket{cdr: cdr}
	if _, exists := s.records[name]; exists || fault.Kind == Duplicate {
		result = &ticket{code: 1033}
	} else {
		s.put(Record{Name: name, Accepted: code == 0, XML: content, cdr: cdr})
	}
	if fault.Kind == Processing {
		result.pending = 2
	}
	number := s.issue(result)
	s.mu.Unlock()

	if fault.Kind == DropAfter {
		panic(http.ErrAbortHandler)
	}
	reply(w, http.StatusOK, map[string]string{"numTicket": number})
}

func (s *Simulator) waybillStatus(w http.ResponseWriter, number string, fault Fault) {
	s.mu.Lock()
	found := s.tickets[number]
	pending := found != nil && found.pending > 0
	if pending {
		found.pending--
	}
	s.mu.Unlock()
	switch {
	case fault.Kind == DropAfter:
		panic(http.ErrAbortHandler)
	case found == nil:
		reply(w, http.StatusNotFound, map[string]string{"cod": "404", "msg": "El ticket no existe"})
	case pending:
		reply(w, http.StatusOK, map[string]string{"codRespuesta": ticketPending})
	case fault.Kind == UnreadableCDR:
		reply(w, http.StatusOK, map[string]string{"codRespuesta": "0", "arcCdr": base64.StdEncoding.EncodeToString([]byte("PK dañado"))})
	case found.code != 0:
		reply(w, http.StatusOK, map[string]any{"codRespuesta": "99", "indCdrGenerado": "0",
			"error": map[string]string{"numError": fmt.Sprint(found.code), "desError": "La guía fue registrada previamente"}})
	default:
		code := "0"
		if cdr, err := sunat.ReadCDR(found.cdr); err != nil || !cdr.Accepted() {
			code = "99"
		}
		reply(w, http.StatusOK, map[string]string{"codRespuesta": code, "indCdrGenerado": "1", "arcCdr": base64.StdEncoding.EncodeToString(found.cdr)})
	}
}

func reply(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
