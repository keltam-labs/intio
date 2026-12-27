package intiotest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
)

// entry es una línea del archivo del simulador: un comprobante o un ticket.
type entry struct {
	Record *Record `json:"record,omitempty"`
	Ticket string  `json:"ticket,omitempty"`
	CDR    []byte  `json:"cdr"`
	Code   int     `json:"code,omitempty"`
}

// OpenSimulator arma un simulador que recuerda en un archivo lo que registró:
// al reiniciarse conserva comprobantes, constancias y tickets. No guarda los
// XML recibidos ni las fallas pendientes. Un archivo es de un solo proceso.
func OpenSimulator(path string) (*Simulator, error) {
	file, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, fmt.Errorf("abrir el archivo del simulador: %w", err)
	}
	s := NewSimulator()
	decoder := json.NewDecoder(file)
	var complete int64
	for {
		var e entry
		err := decoder.Decode(&e)
		// Un corte a mitad de escritura deja la última línea incompleta.
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			break
		}
		if err != nil {
			_ = file.Close()
			return nil, fmt.Errorf("el archivo del simulador %s no se puede leer: %w", path, err)
		}
		if e.Record != nil {
			e.Record.cdr = e.CDR
			s.records[e.Record.Name] = *e.Record
		} else {
			s.tickets[e.Ticket] = &ticket{cdr: e.CDR, code: e.Code}
		}
		complete = decoder.InputOffset()
	}
	s.journal = file
	if err := s.truncate(complete); err != nil {
		_ = file.Close()
		return nil, err
	}
	return s, nil
}

// put guarda un comprobante. Se llama con mu tomado, como write y truncate.
func (s *Simulator) put(record Record) {
	s.records[record.Name] = record
	s.write(entry{Record: &record, CDR: record.cdr})
}

func (s *Simulator) write(e entry) {
	if s.journal == nil {
		return
	}
	if err := json.NewEncoder(s.journal).Encode(e); err != nil {
		log.Printf("el simulador no pudo guardar lo registrado: %v", err)
	}
}

func (s *Simulator) truncate(size int64) error {
	if s.journal == nil {
		return nil
	}
	if err := s.journal.Truncate(size); err != nil {
		return fmt.Errorf("recortar el archivo del simulador: %w", err)
	}
	_, err := s.journal.Seek(size, io.SeekStart)
	return err
}
