// intio-sim es una SUNAT simulada para ambientes de prueba. No tiene validez
// tributaria y olvida todo al terminar, salvo con -data.
package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/keltam-labs/intio/intiotest"
)

func main() {
	address := flag.String("addr", "127.0.0.1:8090", "dirección donde escucha")
	data := flag.String("data", "", "archivo donde recuerda lo registrado; vacío, solo en memoria")
	flag.Parse()

	simulator := intiotest.NewSimulator()
	if *data != "" {
		var err error
		if simulator, err = intiotest.OpenSimulator(*data); err != nil {
			log.Fatal(err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	server := &http.Server{Addr: *address, Handler: simulator, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("SUNAT simulada en http://%s, sin validez tributaria", *address)
	if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
