// Package libs menggabungkan logger syslog (console/.log) dengan tracing Jaeger/OTel:
// setiap log ditulis ke console/file dan, bila ctx membawa span, juga menjadi event di span itu.
//
//	op := libs.GetTracing().Operation(ctx,
//	    tracing.NewInteractionName("Clients ParamFactory Refresh"),
//	    tracing.NewInteractionTypeType("grpc"))
//	defer op.Finish()
//	ctx = op.Context() // teruskan ke layer berikutnya
//
//	op.Info("Request", "refresh dimulai")
//	libs.GetTracing().ErrorCtx(ctx, "gagal: %v", err)
package libs

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	jaegercfg "github.com/funxdofficial/golang-module-jaeger/config"
	"github.com/funxdofficial/golang-module-jaeger/domain"
	"github.com/funxdofficial/golang-module-jaeger/tracing"
	"github.com/funxdofficial/golang-module-syslog/logger"
	"go.opentelemetry.io/otel/trace"
)

// Config menggabungkan config logger dan tracing.
type Config struct {
	// ServiceName dipakai logger dan tracer. Logger.ServiceName / Tracing.ServiceName
	// (atau Tracing.ServiceNames) yang diisi tetap menang untuk bagiannya masing-masing.
	ServiceName string
	// Logger: TraceIDFromContext otomatis diisi dari span OTel bila dibiarkan nil.
	Logger logger.LoggerConfig
	// Tracing: Endpoint kosong = span tetap dibuat (trace ID tetap ada di log) tetapi tidak
	// dikirim. Endpoint berawalan "http://" otomatis Insecure; "https://" memakai TLS.
	Tracing jaegercfg.Config
}

// normalize mengisi nilai turunan; dipisah dari Init supaya bisa dites tanpa efek samping.
func normalize(cfg Config) Config {
	if cfg.Logger.ServiceName == "" {
		cfg.Logger.ServiceName = cfg.ServiceName
	}
	if cfg.Tracing.ServiceName == "" && len(cfg.Tracing.ServiceNames) == 0 {
		cfg.Tracing.ServiceName = cfg.ServiceName
		if cfg.Tracing.ServiceName == "" {
			cfg.Tracing.ServiceName = cfg.Logger.ServiceName
		}
	}
	// Modul jaeger membuang skema dari Endpoint lalu memakai TLS kecuali Insecure=true;
	// tanpa ini endpoint http:// gagal mengirim span tanpa error saat Init.
	if strings.HasPrefix(cfg.Tracing.Endpoint, "http://") {
		cfg.Tracing.Insecure = true
	}
	if cfg.Logger.TraceIDFromContext == nil {
		cfg.Logger.TraceIDFromContext = tracing.TraceIDFromContext
	}
	return cfg
}

var (
	initMu    sync.Mutex
	activeLog atomic.Pointer[logger.Logger]
	facade    = &Tracing{}
)

// Init menyalakan logger dan tracer. Panggil sekali saat startup, dan Shutdown saat exit.
// Bila tracer gagal dibuat, error dikembalikan tetapi logger tetap aktif (tracing no-op).
func Init(cfg Config) error {
	initMu.Lock()
	defer initMu.Unlock()

	cfg = normalize(cfg)

	l, err := logger.StartLogger(&cfg.Logger)
	if err != nil {
		return err
	}
	if old := activeLog.Swap(l); old != nil {
		_ = old.Close()
	}
	return tracing.Init(cfg.Tracing)
}

// Shutdown mengirim span yang tersisa lalu menutup logger.
func Shutdown(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	initMu.Lock()
	defer initMu.Unlock()

	err := tracing.Shutdown(ctx)
	if l := activeLog.Swap(nil); l != nil {
		if cerr := l.Close(); err == nil {
			err = cerr
		}
	}
	return err
}

// GetLogger mengembalikan logger aktif untuk fitur yang tidak ada di facade (Start/Stop,
// middleware, masking). nil sebelum Init; method *logger.Logger aman dipanggil pada nil.
func GetLogger() *logger.Logger {
	return activeLog.Load()
}

// GetTracing mengembalikan facade log + tracing. Aman dipanggil sebelum Init (no-op).
func GetTracing() *Tracing {
	return facade
}

// Tracing adalah facade: membuka span (Operation) dan menulis log yang ikut tercatat
// di span aktif (InfoCtx, ErrorCtx, ...).
type Tracing struct{}

// Operation membuka span baru. Hasilnya WAJIB disimpan dan di-Finish (pakai defer);
// span yang tidak di-Finish tidak pernah terkirim ke Jaeger.
func (t *Tracing) Operation(ctx context.Context, name domain.InteractionName, typ domain.InteractionTypeName) *Operation {
	if ctx == nil {
		ctx = context.Background()
	}
	// Tanpa UUID di ctx, logger membuat TxnID baru per baris; satu UUID di sini membuat
	// semua log di operasi ini (dan child-nya lewat Context()) memakai TxnID yang sama.
	if id, _ := ctx.Value(logger.UUIDKey).(string); id == "" {
		ctx = logger.WithNewUUID(ctx)
	}
	span := tracing.GetTracing().Operation(ctx, name, typ)
	op := &Operation{span: span}
	sctx := span.Context()
	op.spanID = trace.SpanContextFromContext(sctx).SpanID()
	op.ctx = context.WithValue(sctx, opKey{}, op)
	return op
}

type opKey struct{}

// activeSpan mencari span untuk log lewat ctx. Operation dari libs ditemukan lewat satu
// ctx.Value tanpa alokasi; span lain (instrumentasi OTel) lewat tracing.SpanFromContext.
// Span ID dibandingkan supaya span OTel yang dibuka di bawah sebuah Operation tidak
// tertukar dengan Operation induknya.
func activeSpan(ctx context.Context) (domain.Span, bool) {
	if ctx == nil {
		return nil, false
	}
	if op, _ := ctx.Value(opKey{}).(*Operation); op != nil &&
		op.spanID == trace.SpanContextFromContext(ctx).SpanID() {
		return op.span, true
	}
	return tracing.SpanFromContext(ctx)
}

// maxSpanMessageBytes membatasi teks yang dikirim ke span: pesan besar (dump body, dsb.)
// tetap utuh di log, tetapi tidak membengkakkan memori exporter dan payload ke Jaeger.
const maxSpanMessageBytes = 4096

func truncateForSpan(s string) string {
	if len(s) <= maxSpanMessageBytes {
		return s
	}
	cut := maxSpanMessageBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "...(truncated)"
}

// spanLog adalah method log milik domain.Span (domain.Span.Info, .Error, ...). Span hanya
// punya empat level; level logger dipetakan ke yang terdekat oleh pemanggil.
type spanLog func(s domain.Span, scope, message string)

// filtered: MinLevel logger berlaku juga untuk event span. Tanpa logger, span tetap diisi.
func filtered(l *logger.Logger, level string) bool {
	return l != nil && !l.Enabled(level)
}

// logCtx dipanggil langsung oleh method XCtx, jadi skip=2 menunjuk ke pemanggil XCtx.
func (t *Tracing) logCtx(ctx context.Context, level string, emit spanLog, format string, args []interface{}) {
	l := GetLogger()
	if filtered(l, level) {
		return
	}
	// Diformat sekali (termasuk masking sysmask) supaya log dan span memuat teks yang sama.
	msg := logger.Format(format, args...)
	// Event ditulis di goroutine pemanggil: lewat antrean async bisa tiba setelah Finish.
	if span, ok := activeSpan(ctx); ok {
		emit(span, "", truncateForSpan(msg))
	}
	l.LogDepth(ctx, 2, level, msg)
}

// TraceCtx menulis log TRACE; di span tercatat sebagai Debug.
func (t *Tracing) TraceCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "TRACE", domain.Span.Debug, format, args)
}

// DebugCtx menulis log DEBUG.
func (t *Tracing) DebugCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "DEBUG", domain.Span.Debug, format, args)
}

// InfoCtx menulis log INFO.
func (t *Tracing) InfoCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "INFO", domain.Span.Info, format, args)
}

// SuccessCtx menulis log SUCCESS; di span tercatat sebagai Info.
func (t *Tracing) SuccessCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "SUCCESS", domain.Span.Info, format, args)
}

// WarningCtx menulis log WARNING dan menandai span aktif span.status=Warning.
func (t *Tracing) WarningCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "WARNING", domain.Span.Warning, format, args)
}

// ErrorCtx menulis log ERROR dan menandai span aktif sebagai ERROR di Jaeger.
func (t *Tracing) ErrorCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "ERROR", domain.Span.Error, format, args)
}

// FatalCtx menulis log FATAL (tidak memanggil os.Exit); di span tercatat sebagai Error.
func (t *Tracing) FatalCtx(ctx context.Context, format string, args ...interface{}) {
	t.logCtx(ctx, "FATAL", domain.Span.Error, format, args)
}

// Operation adalah satu span yang method log-nya juga menulis ke console/file.
type Operation struct {
	span   domain.Span
	ctx    context.Context // span.Context() + penanda Operation ini (lihat activeSpan)
	spanID trace.SpanID
}

var _ domain.Span = (*Operation)(nil)

// log dipanggil langsung oleh Info/Error/..., jadi skip=2 menunjuk ke pemanggil method itu.
func (o *Operation) log(level string, emit spanLog, scope, message string) {
	if o == nil || o.span == nil {
		return
	}
	l := GetLogger()
	if filtered(l, level) {
		return
	}
	emit(o.span, scope, truncateForSpan(message))
	body := message
	if scope != "" {
		body = scope + ": " + message
	}
	l.LogDepth(o.ctx, 2, level, body)
}

// Info mencatat log INFO di span dan di console/file. scope: label singkat, mis. "Request".
func (o *Operation) Info(scope, message string) { o.log("INFO", domain.Span.Info, scope, message) }

// Error mencatat log ERROR dan menandai span sebagai ERROR di Jaeger.
func (o *Operation) Error(scope, message string) { o.log("ERROR", domain.Span.Error, scope, message) }

// Warning mencatat log WARNING dan menandai span span.status=Warning.
func (o *Operation) Warning(scope, message string) {
	o.log("WARNING", domain.Span.Warning, scope, message)
}

// Debug mencatat log DEBUG.
func (o *Operation) Debug(scope, message string) { o.log("DEBUG", domain.Span.Debug, scope, message) }

// Tag menambah tag pada span (tidak ditulis ke log).
func (o *Operation) Tag(key, value string) {
	if o == nil || o.span == nil {
		return
	}
	o.span.Tag(key, value)
}

// Context mengembalikan ctx yang membawa span ini. Teruskan ke layer berikutnya supaya
// Operation berikutnya menjadi child span dan XCtx menulis ke span ini.
func (o *Operation) Context() context.Context {
	if o == nil || o.ctx == nil {
		return context.Background()
	}
	return o.ctx
}

// Finish mengakhiri span; aman dipanggil lebih dari sekali dan dari goroutine mana pun.
// Log setelah Finish tetap ditulis ke console/file, tanpa event.
func (o *Operation) Finish() {
	if o == nil || o.span == nil {
		return
	}
	o.span.Finish()
}
