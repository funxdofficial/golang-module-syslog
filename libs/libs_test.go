package libs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	jaegercfg "github.com/funxdofficial/golang-module-jaeger/config"
	"github.com/funxdofficial/golang-module-jaeger/tracing"
	"github.com/funxdofficial/golang-module-syslog/logger"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// start menyalakan libs dengan logger file-only dan exporter span di memori.
// finish() mematikan libs lalu mengembalikan baris log dan span yang terekam.
func start(t *testing.T, cfg logger.LoggerConfig) (finish func() ([]string, tracetest.SpanStubs)) {
	t.Helper()
	cfg.Type = logger.LogTypeFile
	cfg.LogFile = filepath.Join(t.TempDir(), "app.log")
	cfg.ServiceName = "svc"
	if err := Init(Config{Logger: cfg}); err != nil {
		t.Fatal(err)
	}
	exp := tracetest.NewInMemoryExporter()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp)))
	return func() ([]string, tracetest.SpanStubs) {
		spans := exp.GetSpans()
		if err := Shutdown(context.Background()); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(cfg.LogFile)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Split(strings.TrimSpace(string(b)), "\n"), spans
	}
}

func eventAttrs(e sdktrace.Event) map[string]string {
	m := map[string]string{}
	for _, kv := range e.Attributes {
		m[string(kv.Key)] = kv.Value.AsString()
	}
	return m
}

func TestOperationAndCtxLogGoToFileAndSpan(t *testing.T) {
	finish := start(t, logger.LoggerConfig{})

	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("Clients ParamFactory Refresh"),
		tracing.NewInteractionTypeType("grpc"))
	ctx := op.Context()
	op.Info("Request", "refresh dimulai")
	GetTracing().ErrorCtx(ctx, "gagal: %v", errors.New("timeout"))
	op.Finish()

	lines, spans := finish()
	if len(spans) != 1 {
		t.Fatalf("jumlah span = %d, mau 1", len(spans))
	}
	traceID := spans[0].SpanContext.TraceID().String()

	if len(lines) != 2 {
		t.Fatalf("jumlah baris log = %d, mau 2:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, want := range []string{"[INFO]", "[ERROR]"} {
		if !strings.Contains(lines[i], want) {
			t.Errorf("baris %d tanpa %s: %s", i, want, lines[i])
		}
		if !strings.Contains(lines[i], "TraceID: "+traceID) {
			t.Errorf("baris %d tanpa trace id span: %s", i, lines[i])
		}
		// Caller harus kode pemanggil (tes ini), bukan libs.go.
		if !strings.Contains(lines[i], "Function: libs_test.go:") {
			t.Errorf("baris %d caller bukan pemanggil: %s", i, lines[i])
		}
	}
	txn := func(line string) string {
		_, rest, _ := strings.Cut(line, "TxnID: ")
		id, _, _ := strings.Cut(rest, " | ")
		return id
	}
	if txn(lines[0]) == "" || txn(lines[0]) != txn(lines[1]) {
		t.Errorf("TxnID tidak sama dalam satu operasi: %q vs %q", txn(lines[0]), txn(lines[1]))
	}
	if !strings.Contains(lines[0], "Message: Request: refresh dimulai") {
		t.Errorf("pesan op.Info salah: %s", lines[0])
	}
	if !strings.Contains(lines[1], "Message: gagal: timeout") {
		t.Errorf("pesan ErrorCtx salah: %s", lines[1])
	}

	if len(spans[0].Events) != 2 {
		t.Fatalf("jumlah event = %d, mau 2", len(spans[0].Events))
	}
	info, errEv := eventAttrs(spans[0].Events[0]), eventAttrs(spans[0].Events[1])
	if info["level_id"] != "Info" || info["scope"] != "Request" || info["message"] != "refresh dimulai" {
		t.Errorf("event info salah: %v", info)
	}
	if errEv["level_id"] != "Error" || errEv["message"] != "gagal: timeout" ||
		errEv["interaction_name"] != "Clients ParamFactory Refresh" {
		t.Errorf("event error salah: %v", errEv)
	}
	if spans[0].Status.Code.String() != "Error" {
		t.Errorf("status span = %s, mau Error", spans[0].Status.Code)
	}
}

func TestCtxLogWithoutSpanStillWritesFile(t *testing.T) {
	finish := start(t, logger.LoggerConfig{})
	GetTracing().InfoCtx(context.Background(), "tanpa span")
	lines, spans := finish()
	if len(spans) != 0 {
		t.Fatalf("ada %d span, mau 0", len(spans))
	}
	if len(lines) != 1 || !strings.Contains(lines[0], "Message: tanpa span") {
		t.Fatalf("log salah: %v", lines)
	}
	if strings.Contains(lines[0], "TraceID:") {
		t.Errorf("TraceID tercetak tanpa span: %s", lines[0])
	}
}

func TestMinLevelFiltersSpanEventsToo(t *testing.T) {
	finish := start(t, logger.LoggerConfig{MinLevel: "INFO"})
	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("op"), tracing.NewInteractionTypeType("t"))
	op.Debug("Payload", "detail")
	GetTracing().DebugCtx(op.Context(), "detail ctx")
	op.Info("Response", "ok")
	op.Finish()

	lines, spans := finish()
	if len(lines) != 1 {
		t.Fatalf("jumlah baris log = %d, mau 1: %v", len(lines), lines)
	}
	if len(spans) != 1 || len(spans[0].Events) != 1 {
		t.Fatalf("event span tidak ikut terfilter: %+v", spans)
	}
}

type secret struct {
	Card string `sysmask:"2,2"`
}

func TestMaskedArgsAreMaskedInSpanToo(t *testing.T) {
	finish := start(t, logger.LoggerConfig{})
	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("op"), tracing.NewInteractionTypeType("t"))
	GetTracing().InfoCtx(op.Context(), "data: %+v", secret{Card: "1234567890"})
	op.Finish()

	lines, spans := finish()
	msg := eventAttrs(spans[0].Events[0])["message"]
	if strings.Contains(msg, "1234567890") || strings.Contains(lines[0], "1234567890") {
		t.Fatalf("data sensitif bocor: span=%q log=%q", msg, lines[0])
	}
	if !strings.Contains(lines[0], "Message: "+msg) {
		t.Errorf("teks span %q tidak sama dengan log %q", msg, lines[0])
	}
}

func TestBeforeInitIsNoop(t *testing.T) {
	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("op"), tracing.NewInteractionTypeType("t"))
	op.Info("s", "m")
	GetTracing().ErrorCtx(op.Context(), "x")
	op.Finish()
}

func TestLongMessageTruncatedInSpanOnly(t *testing.T) {
	finish := start(t, logger.LoggerConfig{})
	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("op"), tracing.NewInteractionTypeType("t"))
	long := strings.Repeat("é", maxSpanMessageBytes) // 2 byte per rune: potongan harus di batas rune
	GetTracing().InfoCtx(op.Context(), long)
	op.Finish()

	lines, spans := finish()
	msg := eventAttrs(spans[0].Events[0])["message"]
	if len(msg) > maxSpanMessageBytes+len("...(truncated)") || !strings.HasSuffix(msg, "...(truncated)") {
		t.Errorf("pesan span tidak dipotong: %d byte", len(msg))
	}
	if !utf8.ValidString(msg) {
		t.Error("potongan merusak UTF-8")
	}
	if !strings.Contains(lines[0], long) {
		t.Error("pesan di log ikut terpotong")
	}
}

// Span OTel mentah yang dibuka di bawah sebuah Operation: log lewat ctx-nya harus masuk
// ke span mentah itu, bukan ke Operation induk.
func TestCtxLogGoesToInnermostSpan(t *testing.T) {
	finish := start(t, logger.LoggerConfig{})
	op := GetTracing().Operation(context.Background(),
		tracing.NewInteractionName("parent"), tracing.NewInteractionTypeType("t"))
	innerCtx, inner := otel.Tracer("raw").Start(op.Context(), "inner")
	GetTracing().InfoCtx(innerCtx, "di dalam")
	inner.End()
	op.Finish()

	_, spans := finish()
	for _, sp := range spans {
		want := 0
		if sp.Name == "inner" {
			want = 1
		}
		if len(sp.Events) != want {
			t.Errorf("span %q punya %d event, mau %d", sp.Name, len(sp.Events), want)
		}
	}
}

func TestNormalizeConfig(t *testing.T) {
	c := normalize(Config{ServiceName: "svc", Tracing: jaegercfg.Config{Endpoint: "http://jaeger:4318"}})
	if c.Logger.ServiceName != "svc" || c.Tracing.ServiceName != "svc" {
		t.Errorf("ServiceName level atas tidak dipakai: %q %q", c.Logger.ServiceName, c.Tracing.ServiceName)
	}
	if !c.Tracing.Insecure {
		t.Error("endpoint http:// tidak otomatis Insecure")
	}
	if c.Logger.TraceIDFromContext == nil {
		t.Error("TraceIDFromContext tidak diisi")
	}

	c = normalize(Config{
		ServiceName: "svc",
		Logger:      logger.LoggerConfig{ServiceName: "log-svc"},
		Tracing:     jaegercfg.Config{ServiceName: "trace-svc", Endpoint: "https://jaeger:4318"},
	})
	if c.Logger.ServiceName != "log-svc" || c.Tracing.ServiceName != "trace-svc" {
		t.Errorf("sub-config tidak menang: %q %q", c.Logger.ServiceName, c.Tracing.ServiceName)
	}
	if c.Tracing.Insecure {
		t.Error("endpoint https:// jadi Insecure")
	}

	// Bentuk lama: nama hanya di Logger; ServiceNames di Tracing tidak ditimpa.
	if c = normalize(Config{Logger: logger.LoggerConfig{ServiceName: "old"}}); c.Tracing.ServiceName != "old" {
		t.Errorf("fallback ke Logger.ServiceName hilang: %q", c.Tracing.ServiceName)
	}
	c = normalize(Config{ServiceName: "svc", Tracing: jaegercfg.Config{ServiceNames: []string{"a", "b"}}})
	if c.Tracing.ServiceName != "" {
		t.Errorf("ServiceNames ditimpa: %q", c.Tracing.ServiceName)
	}
	// Endpoint tanpa skema: pilihan Insecure pemakai dibiarkan.
	if normalize(Config{Tracing: jaegercfg.Config{Endpoint: "jaeger:4318"}}).Tracing.Insecure {
		t.Error("endpoint tanpa skema jadi Insecure")
	}
}
