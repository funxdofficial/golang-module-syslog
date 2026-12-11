// Contoh libs: satu request melewati handler -> service -> repository.
// Setiap log muncul di console dan menjadi event di span Jaeger yang sedang aktif.
//
// Jalankan dari folder libs:
//
//	go run ./examples/demo
//	JAEGER_ENDPOINT=http://localhost:4318 go run ./examples/demo   // kirim ke Jaeger (OTLP HTTP)
package main

import (
	"context"
	"errors"
	"log"
	"os"
	"time"

	jaegercfg "github.com/funxdofficial/golang-module-jaeger/config"
	"github.com/funxdofficial/golang-module-jaeger/tracing"
	"github.com/funxdofficial/golang-module-syslog/libs"
	"github.com/funxdofficial/golang-module-syslog/logger"
)

// Account: field bertag sysmask di-mask di log maupun di span.
type Account struct {
	Name   string
	Number string `sysmask:"2,2"`
}

func main() {
	err := libs.Init(libs.Config{
		ServiceName: "param-service", // dipakai logger dan tracer
		Logger: logger.LoggerConfig{
			Type: logger.LogTypeConsole, // pakai LogTypeAll + LogFile untuk menulis ke .log juga
		},
		Tracing: jaegercfg.Config{
			// Kosong = span tidak dikirim, trace ID tetap ada di log.
			// "http://..." otomatis tanpa TLS; "https://..." memakai TLS.
			Endpoint: os.Getenv("JAEGER_ENDPOINT"),
			// SampleRatio: 0.1, // produksi: trace ~10% request (kosong = semua request)
		},
	})
	if err != nil {
		log.Printf("libs init: %v", err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = libs.Shutdown(ctx) // mengirim span yang tersisa dan mem-flush log
	}()

	// Log tanpa span: hanya ke console/file.
	libs.GetTracing().InfoCtx(context.Background(), "service mulai")

	handleRefresh(context.Background())
}

func handleRefresh(ctx context.Context) {
	op := libs.GetTracing().Operation(ctx,
		tracing.NewInteractionName("Clients ParamFactory Refresh"),
		tracing.NewInteractionTypeType("grpc"))
	defer op.Finish()

	op.Tag("client_id", "c-001")
	op.Info("Request", "refresh dimulai")

	// Teruskan op.Context(), bukan ctx lama, supaya span berikutnya menjadi child.
	if err := refreshParams(op.Context()); err != nil {
		op.Error("Response", err.Error())
		return
	}
	op.Info("Response", "refresh selesai")
}

func refreshParams(ctx context.Context) error {
	op := libs.GetTracing().Operation(ctx,
		tracing.NewInteractionName("Service RefreshParams"),
		tracing.NewInteractionTypeType("services"))
	defer op.Finish()

	acc, err := findAccount(op.Context())
	if err != nil {
		return err
	}
	libs.GetTracing().InfoCtx(op.Context(), "akun ditemukan: %+v", acc)
	return errors.New("param store timeout")
}

// findAccount hanya menerima ctx: log-nya masuk ke span milik pemanggil (Service RefreshParams).
func findAccount(ctx context.Context) (Account, error) {
	libs.GetTracing().DebugCtx(ctx, "query akun %s", "c-001")
	libs.GetTracing().WarningCtx(ctx, "cache miss, baca dari database")
	return Account{Name: "Budi", Number: "1234567890"}, nil
}
