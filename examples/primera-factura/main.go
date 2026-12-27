// primera-factura emite una factura contra una SUNAT simulada: no necesita
// certificado, base de datos ni internet, y no tiene validez tributaria.
package main

import (
	"context"
	"fmt"
	"log"
	"time"

	"github.com/shopspring/decimal"

	"github.com/keltam-labs/intio"
	"github.com/keltam-labs/intio/cpe"
	"github.com/keltam-labs/intio/intiotest"
	"github.com/keltam-labs/intio/sunat"
)

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	simulador := intiotest.NewServer()
	defer simulador.Close()

	clave, certificado, err := intiotest.NewCertificate("20000000001", "MI EMPRESA S.A.C.")
	if err != nil {
		log.Fatal(err)
	}
	empresa := sunat.Company{
		Issuer:      cpe.Issuer{RUC: "20000000001", Name: "MI EMPRESA S.A.C.", Address: "AV. UNO 123"},
		Certificate: certificado, Key: clave,
		SOLUser: "MODDATOS", SOLPassword: "MODDATOS",
	}

	cliente, err := sunat.NewClient(sunat.Config{Environment: sunat.Simulated, BillURL: simulador.URL})
	if err != nil {
		log.Fatal(err)
	}
	motor, err := intio.New(intio.Config{
		Client: cliente,
		Store:  intiotest.NewStore(), // en memoria: solo para pruebas
		Companies: intio.CompaniesFunc(func(context.Context, string) (sunat.Company, error) {
			return empresa, nil
		}),
		OnEvent: func(_ context.Context, e intio.Event) error {
			fmt.Println("aviso:", e.Type, e.Number)
			cancel() // basta con el primero
			return nil
		},
	})
	if err != nil {
		log.Fatal(err)
	}

	registro, err := motor.Submit(ctx, "empresa-1", "venta-1", &cpe.Invoice{
		Type: cpe.Factura, Series: "F001", Number: 1, IssueDate: cpe.DateOf(time.Now()), Currency: cpe.PEN,
		Customer: cpe.Customer{Identity: cpe.RUC, Number: "20131312955", Name: "CLIENTE"},
		Lines: []cpe.Line{{
			Description: "Aceite 1 L", Quantity: decimal.NewFromInt(10), UnitPrice: decimal.NewFromInt(15), Affectation: cpe.Taxed,
		}},
	})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("firmada:", registro.Number, registro.State)

	if err := motor.Run(ctx); err != nil {
		log.Fatal(err)
	}
	registro, err = motor.Get(context.Background(), "empresa-1", registro.ID)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("SUNAT respondió:", registro.State, registro.Message)
}
