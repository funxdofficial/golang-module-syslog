package logger

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/google/uuid"
)

// jakartaTZ memuat lokasi Asia/Jakarta sekali (thread-safe). Jika gagal, dipakai UTC+7 (WIB).
func convertWIBToJakarta() *time.Location {
	convertWIBToJakartaLocOnce.Do(func() {
		loc, err := time.LoadLocation("Asia/Jakarta")
		if err != nil {
			convertWIBToJakartaLoc = time.FixedZone("WIB", 7*3600)
			return
		}
		convertWIBToJakartaLoc = loc
	})
	return convertWIBToJakartaLoc
}

var (
	convertWIBToJakartaLocOnce sync.Once
	convertWIBToJakartaLoc     *time.Location
)

// TimestampWIB mengembalikan waktu sekarang dalam zona Asia/Jakarta (cocok untuk timestamp log).
// Instan waktu sama dengan time.Now(); Sub/Add tetap konsisten untuk durasi.
func TimestampWIB() time.Time {
	return time.Now().In(convertWIBToJakarta())
}

// ContextKey is a type for context keys
type ContextKey string

const (
	// UUIDKey is the key for storing UUID in context
	UUIDKey ContextKey = "logger_uuid"
	// ServiceNameKey is the key for storing service name in context
	ServiceNameKey ContextKey = "logger_service_name"
	// EndpointKey is the key for storing endpoint in context
	EndpointKey ContextKey = "logger_endpoint"
	// MethodKey is the key for storing HTTP method in context
	MethodKey ContextKey = "logger_method"
	// TraceIDKey is the key for storing trace ID in context
	TraceIDKey ContextKey = "logger_trace_id"
	// TransactionIDKey is the key for storing transaction ID in context
	TransactionIDKey ContextKey = "logger_transaction_id"
	// StartTimeKey is the key for storing start time in context
	StartTimeKey ContextKey = "logger_start_time"
)

// LogFlag represents Start or Stop flag
type LogFlag string

const (
	FlagStart LogFlag = "START"
	FlagStop  LogFlag = "STOP"
)

// logEntry represents a log entry with all mandatory fields
type logEntry struct {
	Timestamp     string
	LogLevel      string
	TransactionID string
	ServiceName   string
	Endpoint      string
	MethodType    string
	ExecutionTime string
	ServerIP      string
	TraceID       string
	Body          string
	Flag          LogFlag
	Message       string
}

// StartConfig represents configuration for starting a log entry
type StartConfig struct {
	ServiceName    string
	Endpoint       string
	Method         string
	TransactionID  string
	TraceID        string
	Body           string
	Message        string
	Level          string
	LogRequestBody bool
}

// LogType represents the type of logging output
type LogType string

const (
	LogTypeConsole LogType = "console" // Hanya console (dengan warna)
	LogTypeFile    LogType = "file"    // Hanya file (tanpa warna, plain text)
	LogTypeAll     LogType = "all"     // Console + File (console dengan warna, file tanpa warna)
)

// LoggerConfig represents configuration for creating a logger instance
type LoggerConfig struct {
	ServiceName string  // Nama service (dipakai sebagai default untuk StartConfig)
	LogFile     string  // Path to log file (required jika Type = "file" atau "all")
	Type        LogType // Type of logging: "console", "file", atau "all"
	BufferSize  int     // Buffer size untuk async logging channel (default: 1000)
	MinLevel    string  // MinLevel: level terendah yang dicetak. Urutan: TRACE < DEBUG < INFO < SUCCESS < WARNING < ERROR < FATAL.
	// MaskJSONKeys: nama key JSON (tanpa beda huruf besar/kecil, di level mana pun) -> aturan
	// "depan,belakang" seperti tag sysmask. Dipakai untuk body HTTP mentah (LogRequestBody,
	// LogResponseBody) dan Logger.MaskJSON. Contoh: {"phone": "2,2", "password": "0,0"}.
	MaskJSONKeys map[string]string
	// TraceIDFromContext (opsional): mengambil trace ID dari ctx, mis. dari span OpenTelemetry.
	// Bila mengembalikan non-kosong, nilainya dipakai sebagai TraceID di log mandatory
	// (mengalahkan WithTraceID) dan ditambahkan sebagai field "TraceID" di log standar.
	// Dipanggil di goroutine pemanggil log, jadi harus cepat dan aman dipanggil paralel.
	TraceIDFromContext func(ctx context.Context) string
}

var levelRank = map[string]int{"TRACE": 0, "DEBUG": 1, "INFO": 2, "SUCCESS": 3, "WARNING": 4, "ERROR": 5, "FATAL": 6}

// logMessage represents a log message to be written asynchronously
type logMessage struct {
	level     string
	uuid      string
	traceID   string    // dari LoggerConfig.TraceIDFromContext; kosong = field tidak dicetak
	body      string    // pesan yang sudah diformat di goroutine pemanggil (args tidak boleh dibaca worker: data race)
	time      time.Time // waktu saat log dipanggil, bukan saat worker menulis
	entry     *logEntry // For mandatory fields logging
	formatted string    // Pre-formatted message (optional)
	// Caller info (diambil saat log dipanggil, bukan di worker)
	file     string
	line     int
	function string
}

// Logger is the main logging structure
type Logger struct {
	fileMu             sync.Mutex // melindungi file+fileBuf: ditukar oleh Reopen, ditulis oleh worker
	file               *os.File
	fileBuf            *bufio.Writer // buffer ke file; di-flush saat antrean kosong, Reopen, Close
	stdout, stderr     *bufio.Writer // buffer console; hanya dipakai worker (dan Close setelah worker selesai)
	logFile            string        // path, untuk Reopen
	lastFileErr        string        // error tulis file terakhir; hanya dipakai worker (cetak sekali, bukan per baris)
	useFile            bool
	enableConsole      bool
	defaultServiceName string                           // default dari LoggerConfig.ServiceName
	minRank            int                              // dari LoggerConfig.MinLevel; level di bawahnya dibuang
	maskJSONKeys       map[string]maskRule              // dari LoggerConfig.MaskJSONKeys, key huruf kecil
	traceIDFromContext func(ctx context.Context) string // dari LoggerConfig.TraceIDFromContext; boleh nil
	hostname           string
	ipAddress          string

	// Async logging
	logChan    chan *logMessage
	wg         sync.WaitGroup
	closeOnce  sync.Once
	closed     chan struct{}
	shutdownMu sync.Mutex   // serializes enqueue vs shutdown
	isShutdown bool         // once true, no new messages enter logChan
	dropped    atomic.Int64 // pesan dibuang karena channel penuh; dilaporkan worker ke stderr
}

// getLocalIP returns the local IP address
func getLocalIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "unknown"
	}
	defer conn.Close()

	addr := conn.LocalAddr()
	if addr == nil {
		return "unknown"
	}
	udpAddr, ok := addr.(*net.UDPAddr)
	if !ok {
		return addr.String()
	}
	return udpAddr.IP.String()
}

// getHostname returns the hostname of the system
func getHostname() string {
	hostname, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return hostname
}

// generateUUID generates a new UUID v7 (time-based) using google/uuid library
func generateUUID() string {
	u, err := uuid.NewV7()
	if err != nil {
		return "unknown"
	}
	return u.String()
}

// getUUIDFromContext extracts UUID from context or generates a new one
func getUUIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return generateUUID()
	}
	if uuid, ok := ctx.Value(UUIDKey).(string); ok && uuid != "" {
		return uuid
	}
	return generateUUID()
}

// WithUUID adds UUID to context
func WithUUID(ctx context.Context, uuid string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, UUIDKey, uuid)
}

// WithNewUUID generates a new UUID and adds it to context
func WithNewUUID(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return WithUUID(ctx, generateUUID())
}

// WithServiceName adds service name to context
func WithServiceName(ctx context.Context, serviceName string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ServiceNameKey, serviceName)
}

// WithEndpoint adds endpoint to context
func WithEndpoint(ctx context.Context, endpoint string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, EndpointKey, endpoint)
}

// WithMethod adds HTTP method to context
func WithMethod(ctx context.Context, method string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, MethodKey, method)
}

// WithTraceID adds trace ID to context
func WithTraceID(ctx context.Context, traceID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, TraceIDKey, traceID)
}

// WithTransactionID adds transaction ID to context
func WithTransactionID(ctx context.Context, transactionID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, TransactionIDKey, transactionID)
}

// WithStartTime adds start time to context for execution time tracking
func WithStartTime(ctx context.Context, startTime time.Time) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, StartTimeKey, startTime)
}

// WithHTTPRequest extracts method and endpoint from HTTP request and adds to context
// Ini membuat logger bisa otomatis melihat method dan routing dari HTTP request
func WithHTTPRequest(ctx context.Context, r *http.Request) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if r == nil {
		return ctx
	}

	// Extract method
	method := r.Method
	if method != "" {
		ctx = WithMethod(ctx, method)
	}

	// Extract endpoint/route (r.URL bisa nil pada edge case)
	if r.URL != nil {
		if endpoint := r.URL.Path; endpoint != "" {
			ctx = WithEndpoint(ctx, endpoint)
		}
	}

	return ctx
}

// maxLoggedBodyBytes membatasi body request/response yang dibaca dan dicatat ke log.
const maxLoggedBodyBytes = 4096

// StartFromRequest creates context from HTTP request and logs START event
// Ini adalah helper untuk otomatis extract method dan routing dari HTTP request
func (l *Logger) StartFromRequest(r *http.Request, config StartConfig) context.Context {
	if l == nil {
		return context.Background()
	}
	// Turunkan dari context request supaya pembatalan (client putus) dan nilai dari middleware lain ikut.
	ctx := context.Background()
	if r != nil {
		ctx = r.Context()
	}
	ctx = WithHTTPRequest(ctx, r)

	// Baca maksimal maxLoggedBodyBytes, lalu kembalikan body utuh untuk handler.
	if config.LogRequestBody && config.Body == "" && r != nil && r.Body != nil {
		head, err := io.ReadAll(io.LimitReader(r.Body, int64(l.bodyCaptureLimit())+1))
		// Body kosong: r.Body tidak disentuh, supaya http.NoBody tetap (kalau diganti, request keluar jadi chunked).
		if len(head) > 0 {
			if err == nil {
				config.Body = l.bodyForLog(head)
			}
			r.Body = struct {
				io.Reader
				io.Closer
			}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
		}
	}

	return l.Start(ctx, config)
}

// truncateBody memotong body ke maxLoggedBodyBytes dengan penanda.
func truncateBody(b []byte) string {
	if len(b) > maxLoggedBodyBytes {
		// Sisa karakter multi-byte yang terpotong dibuang oleh escapeControl saat ditulis.
		return string(b[:maxLoggedBodyBytes]) + "...(truncated)"
	}
	return string(b)
}

// getValueFromContext extracts a string value from context
func getValueFromContext(ctx context.Context, key ContextKey, defaultValue string) string {
	if ctx == nil {
		return defaultValue
	}
	if value, ok := ctx.Value(key).(string); ok && value != "" {
		return value
	}
	return defaultValue
}

// getStartTimeFromContext extracts start time from context
func getStartTimeFromContext(ctx context.Context) (time.Time, bool) {
	if ctx == nil {
		return time.Time{}, false
	}
	if startTime, ok := ctx.Value(StartTimeKey).(time.Time); ok {
		return startTime, true
	}
	return time.Time{}, false
}

// StartLogger creates a new logger instance with config
// If config is nil, uses default config (console only)
func StartLogger(config *LoggerConfig) (*Logger, error) {
	// Default config
	if config == nil {
		config = &LoggerConfig{
			Type: LogTypeConsole,
		}
	}

	// Type tidak peka huruf besar/kecil; nilai tak dikenal ditolak (dulu diam-diam mematikan semua output).
	config.Type = LogType(strings.ToLower(string(config.Type)))
	switch config.Type {
	case "", LogTypeConsole, LogTypeFile, LogTypeAll:
	default:
		return nil, fmt.Errorf("unknown Type %q (want \"console\", \"file\" or \"all\")", config.Type)
	}

	// Set default type if empty
	if config.Type == "" {
		if config.LogFile != "" {
			config.Type = LogTypeAll // Auto-set to "all" if logFile is provided
		} else {
			config.Type = LogTypeConsole // Default to console
		}
	}

	if (config.Type == LogTypeFile || config.Type == LogTypeAll) && config.LogFile == "" {
		return nil, fmt.Errorf("LogFile is required when Type is 'file' or 'all'")
	}

	// Determine enable flags based on type
	enableConsole := config.Type == LogTypeConsole || config.Type == LogTypeAll
	enableFile := config.Type == LogTypeFile || config.Type == LogTypeAll

	minRank := 0
	if config.MinLevel != "" {
		rank, ok := levelRank[strings.ToUpper(config.MinLevel)]
		if !ok {
			return nil, fmt.Errorf("unknown MinLevel %q", config.MinLevel)
		}
		minRank = rank
	}

	// Set buffer size (default: 1000)
	bufferSize := config.BufferSize
	if bufferSize <= 0 {
		bufferSize = 1000 // Default buffer size
	}

	logger := &Logger{
		useFile:            false,
		enableConsole:      enableConsole,
		defaultServiceName: config.ServiceName,
		minRank:            minRank,
		maskJSONKeys:       parseMaskJSONKeys(config.MaskJSONKeys),
		traceIDFromContext: config.TraceIDFromContext,
		hostname:           getHostname(),
		ipAddress:          getLocalIP(),
		logChan:            make(chan *logMessage, bufferSize), // Buffered channel with configurable capacity
		closed:             make(chan struct{}),
		stdout:             bufio.NewWriter(os.Stdout),
		stderr:             bufio.NewWriter(os.Stderr),
	}

	// Setup file logging if enabled
	// File akan ditulis tanpa warna (plain text)
	if enableFile && config.LogFile != "" {
		file, err := os.OpenFile(config.LogFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
		if err != nil {
			return nil, fmt.Errorf("failed to open log file: %w", err)
		}
		logger.file = file
		logger.fileBuf = bufio.NewWriter(file)
		logger.logFile = config.LogFile
		logger.useFile = true
		// File akan ditulis tanpa ANSI color codes (plain text)
	}

	// Start async worker goroutine
	logger.wg.Add(1)
	go logger.worker()

	return logger, nil
}

// NewLoggerSimple creates a logger with just a file path (backward compatibility)
func NewLoggerSimple(logFile string) (*Logger, error) {
	// StartLogger otomatis: LogFile diisi -> console + file, kosong -> console saja.
	return StartLogger(&LoggerConfig{LogFile: logFile})
}

// enabled: false bila level di bawah MinLevel. Level custom (tak dikenal) selalu dicetak.
// Dicek sebelum runtime.Caller/UUID supaya log yang dibuang tidak memakan CPU.
// level sudah huruf besar (konstanta, atau dinormalisasi di LogWithMandatoryFields).
func (l *Logger) enabled(level string) bool {
	rank, ok := levelRank[level]
	return !ok || rank >= l.minRank
}

// Enabled melaporkan apakah level lolos MinLevel (tidak peka huruf besar/kecil).
// Untuk wrapper yang meneruskan log ke tujuan lain dan ingin satu filter yang sama.
func (l *Logger) Enabled(level string) bool {
	return l != nil && l.enabled(strings.ToUpper(level))
}

// tryEnqueue sends msg to the async worker. Returns false if the logger is
// shutting down, the channel is full (message dropped and counted), or l/msg is nil.
// shutdownMu prevents enqueue after isShutdown while Close drains the worker;
// tidak ada I/O di dalam kunci supaya pemanggil tidak antre saat overload.
func (l *Logger) tryEnqueue(msg *logMessage) bool {
	if l == nil || msg == nil {
		return false
	}
	l.shutdownMu.Lock()
	defer l.shutdownMu.Unlock()
	if l.isShutdown {
		return false
	}
	select {
	case l.logChan <- msg:
		return true
	default:
		l.dropped.Add(1)
		return false
	}
}

// reportDropped mencetak jumlah pesan yang dibuang sejak laporan terakhir (satu baris, bukan per pesan).
func (l *Logger) reportDropped() {
	if n := l.dropped.Swap(0); n > 0 {
		fmt.Fprintf(os.Stderr, "[LOGGER ERROR] log channel full, dropped %d messages\n", n)
	}
}

// worker is the async worker goroutine that processes log messages
func (l *Logger) worker() {
	if l == nil {
		return
	}
	defer l.wg.Done()

	for {
		select {
		case msg := <-l.logChan:
			l.writeLog(msg)
			// Tulis ke disk/console hanya saat antrean kosong: satu syscall untuk banyak baris saat ramai,
			// tetap langsung terlihat saat sepi.
			if len(l.logChan) == 0 {
				l.flush()
			}
		case <-l.closed:
			// Flush remaining messages
			for {
				select {
				case msg := <-l.logChan:
					l.writeLog(msg)
				default:
					l.flush()
					return
				}
			}
		}
	}
}

// ANSI: palet mirip log svc (timestamp magenta, level bervariasi, caller cyan, dll.).
const (
	ansiReset         = "\033[0m"
	ansiMagenta       = "\033[35m"       // timestamp [15:49:19] style
	ansiCyan          = "\033[36m"       // caller [file:line:fn]
	ansiBrightWhite   = "\033[97m"       // uuid / host / metadata
	ansiTrace         = "\033[32m"       // Green
	ansiDebug         = "\033[34m"       // Blue (seperti [DBUG] di referensi)
	ansiInfo          = "\033[34m"       // Blue
	ansiSuccess       = "\033[32m"       // Green (seperti [SUCS])
	ansiWarning       = "\033[38;5;208m" // Orange (256-color)
	ansiError         = "\033[31m"       // Red
	ansiFatal         = "\033[38;5;88m"  // Dark red (256-color)
	ansiFlagStartStop = "\033[33m"       // START / STOP agar sedikit menonjol
)

func levelColorCode(level string) string {
	switch level {
	case "TRACE":
		return ansiTrace
	case "DEBUG":
		return ansiDebug
	case "INFO":
		return ansiInfo
	case "SUCCESS":
		return ansiSuccess
	case "WARNING":
		return ansiWarning
	case "ERROR":
		return ansiError
	case "FATAL":
		return ansiFatal
	default:
		return ""
	}
}

// colorizeLevel mewarnai token [LEVEL] saja (fallback bila format tidak dikenal).
func colorizeLevel(formatted, level string) string {
	code := levelColorCode(level)
	if code == "" {
		return formatted
	}
	token := "[" + level + "]"
	return strings.Replace(formatted, token, code+token+ansiReset, 1)
}

const mandatoryFieldSep = " | "

// colorizeMandatoryConsole mewarnai baris mandatory "a | b | c | ...":
// [timestamp] magenta, [level] warna level, [START]/[STOP] kuning,
// token [...] berisi titik (mirip package.Func) cyan, tail hijau untuk SUCCESS.
func colorizeMandatoryConsole(line, level string) string {
	parts := strings.Split(line, mandatoryFieldSep)
	if len(parts) < 2 {
		return colorizeLevel(line, level)
	}

	var b strings.Builder
	b.Grow(len(line) + 64)

	b.WriteString(ansiMagenta)
	b.WriteString(parts[0])
	b.WriteString(ansiReset)

	for i := 1; i < len(parts); i++ {
		b.WriteString(mandatoryFieldSep)
		seg := parts[i]
		switch i {
		case 1:
			// [LEVEL]
			if c := levelColorCode(level); c != "" {
				b.WriteString(c)
				b.WriteString(seg)
				b.WriteString(ansiReset)
			} else {
				b.WriteString(seg)
			}
		default:
			if seg == "[START]" || seg == "[STOP]" {
				b.WriteString(ansiFlagStartStop)
				b.WriteString(seg)
				b.WriteString(ansiReset)
				continue
			}
			if level == "SUCCESS" && strings.HasPrefix(seg, "→") {
				b.WriteString(ansiSuccess)
				b.WriteString(seg)
				b.WriteString(ansiReset)
				continue
			}
			// [package.func] / caller-like (ada titik di dalam bracket)
			if strings.HasPrefix(seg, "[") && strings.HasSuffix(seg, "]") &&
				strings.Contains(seg, ".") && !strings.Contains(seg, " ") {
				b.WriteString(ansiCyan)
				b.WriteString(seg)
				b.WriteString(ansiReset)
				continue
			}
			b.WriteString(ansiBrightWhite)
			b.WriteString(seg)
			b.WriteString(ansiReset)
		}
	}

	return b.String()
}

// standardLogTimeLayout dipakai buildStandardLogParts dan LogWithMandatoryFields (satu sumber).
const standardLogTimeLayout = "2006-01-02 15:04:05.000"

// standardLogParts menyimpan field log standar tanpa parse string (aman untuk pesan berisi "] [").
type standardLogParts struct {
	timestamp   string
	level       string
	uuid        string
	traceID     string // kosong = field TraceID tidak dicetak
	hostAtIP    string // isi kurung ke-4: hostname@ip
	caller      string // isi kurung ke-5: file:line:function
	messageBody string // sisa baris setelah kurung kelima + spasi
}

func (l *Logger) buildStandardLogParts(at time.Time, level, uuid, traceID, body, file string, line int, function string) standardLogParts {
	if l == nil {
		return standardLogParts{}
	}
	return standardLogParts{
		timestamp:   at.Format(standardLogTimeLayout),
		level:       level,
		uuid:        fieldPipeEscaper.Replace(escapeControl(uuid)), // bisa dari input luar via WithUUID
		traceID:     fieldPipeEscaper.Replace(escapeControl(traceID)),
		hostAtIP:    l.hostname + "@" + l.ipAddress,
		caller:      fmt.Sprintf("%s:%d:%s", file, line, function),
		messageBody: fieldPipeEscaper.Replace(escapeControl(body)),
	}
}

// formatBody: tanpa args pesan dipakai apa adanya, jadi "100%" tidak jadi "100%!(NOVERB)".
func formatBody(message string, args []interface{}) string {
	if len(args) == 0 {
		return message
	}
	// Struct bertag `sysmask` di-mask sebelum diformat (lihat mask.go).
	return fmt.Sprintf(message, maskArgs(args)...)
}

func (p standardLogParts) plainLine() string {
	// Sama gaya pemisah & label seperti log mandatory (TxnID / Host / Caller).
	parts := []string{
		fmt.Sprintf("[%s]", p.timestamp),
		fmt.Sprintf("[%s]", p.level),
		fmt.Sprintf("TxnID: %s", p.uuid),
	}
	if p.traceID != "" {
		parts = append(parts, fmt.Sprintf("TraceID: %s", p.traceID))
	}
	parts = append(parts,
		fmt.Sprintf("Host: %s", p.hostAtIP),
		fmt.Sprintf("Function: %s", p.caller),
		fmt.Sprintf("Message: %s", p.messageBody),
	)
	return strings.Join(parts, mandatoryFieldSep)
}

// consoleColoredLine baris konsol dengan ANSI; isi teks sama dengan plainLine tanpa kode warna.
func (p standardLogParts) consoleColoredLine() string {
	var b strings.Builder
	b.Grow(len(p.timestamp) + len(p.messageBody) + 120)

	writeSep := func() {
		b.WriteString(mandatoryFieldSep)
	}

	b.WriteString(ansiMagenta)
	b.WriteByte('[')
	b.WriteString(p.timestamp)
	b.WriteByte(']')
	b.WriteString(ansiReset)

	writeSep()
	if c := levelColorCode(p.level); c != "" {
		b.WriteString(c)
		b.WriteByte('[')
		b.WriteString(p.level)
		b.WriteByte(']')
		b.WriteString(ansiReset)
	} else {
		b.WriteByte('[')
		b.WriteString(p.level)
		b.WriteByte(']')
	}

	writeSep()
	b.WriteString(ansiBrightWhite)
	b.WriteString("TxnID: ")
	b.WriteString(p.uuid)
	b.WriteString(ansiReset)

	if p.traceID != "" {
		writeSep()
		b.WriteString(ansiBrightWhite)
		b.WriteString("TraceID: ")
		b.WriteString(p.traceID)
		b.WriteString(ansiReset)
	}

	writeSep()
	b.WriteString(ansiBrightWhite)
	b.WriteString("Host: ")
	b.WriteString(p.hostAtIP)
	b.WriteString(ansiReset)

	writeSep()
	b.WriteString(ansiCyan)
	b.WriteString("Function: ")
	b.WriteString(p.caller)
	b.WriteString(ansiReset)

	writeSep()
	if p.level == "SUCCESS" {
		b.WriteString(ansiSuccess)
		b.WriteString(p.messageBody)
		b.WriteString(ansiReset)
	} else {
		b.WriteString(p.messageBody)
	}
	return b.String()
}

// escapeControl mencegah log injection: satu entri log selalu satu baris, tanpa karakter
// kontrol (ESC, backspace, dll.) dan selalu UTF-8 valid (byte rusak/biner dibuang).
// \n dan \r jadi teks `\n` `\r`; kontrol lain jadi `\xNN` (atau `\uNNNN` di atas 0xff); tab dibiarkan.
func escapeControl(s string) string {
	s = strings.ToValidUTF8(s, "")
	if !strings.ContainsFunc(s, isControl) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 16)
	for _, c := range s {
		switch {
		case c == '\n':
			b.WriteString(`\n`)
		case c == '\r':
			b.WriteString(`\r`)
		case isControl(c) && c <= 0xff:
			fmt.Fprintf(&b, `\x%02x`, c)
		case isControl(c):
			fmt.Fprintf(&b, `\u%04x`, c)
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// isControl: C0, DEL, C1 (mis. U+009B = CSI di xterm), dan bidi control (mis. U+202E membalik teks).
func isControl(c rune) bool {
	return (unicode.IsControl(c) && c != '\t') || unicode.Is(unicode.Bidi_Control, c)
}

// writeLine menulis satu baris utuh ke buffer. Bila sisa buffer tidak cukup, buffer di-flush dulu,
// supaya satu baris tidak pernah terpotong di dua write (penulis lain di stdout/file yang sama,
// mis. log.Println atau proses lain, tidak bisa menyisip di tengah baris).
// Baris lebih besar dari buffer ditulis bufio langsung dalam satu write karena buffer kosong.
func writeLine(w *bufio.Writer, s string) error {
	line := append(make([]byte, 0, len(s)+1), s...)
	line = append(line, '\n')
	if w.Buffered() > 0 && w.Available() < len(line) {
		if err := w.Flush(); err != nil {
			return err
		}
	}
	// Satu Write([]byte) berisi baris+newline: bila lebih besar dari buffer (yang kini kosong),
	// bufio menulisnya langsung dalam satu write. WriteString tidak menjamin ini.
	_, err := w.Write(line)
	return err
}

// flush menulis isi buffer console dan file. Dipanggil worker saat antrean kosong, dan oleh Close.
func (l *Logger) flush() {
	_ = l.stdout.Flush()
	_ = l.stderr.Flush()
	l.fileMu.Lock()
	var err error
	if l.fileBuf != nil {
		if err = l.fileBuf.Flush(); err != nil {
			l.fileBuf.Reset(l.file) // buang baris yang gagal (mis. disk penuh) supaya buffer tidak macet
		}
	}
	l.fileMu.Unlock()
	if l.useFile {
		l.noteFileWrite(err)
	}
}

// noteFileWrite melaporkan error tulis file sekali per jenis error (mis. disk penuh),
// lalu satu baris saat penulisan pulih, supaya stderr tidak banjir satu baris per log.
func (l *Logger) noteFileWrite(err error) {
	switch {
	case err != nil && err.Error() != l.lastFileErr:
		l.lastFileErr = err.Error()
		fmt.Fprintf(os.Stderr, "[LOGGER ERROR] failed to write log file: %v (further identical errors suppressed)\n", err)
	case err == nil && l.lastFileErr != "":
		l.lastFileErr = ""
		fmt.Fprintln(os.Stderr, "[LOGGER] log file writes recovered")
	}
}

// Reopen membuka ulang file log di path yang sama. Panggil setelah logrotate memindahkan
// file (mis. dari handler SIGHUP); tanpa ini logger terus menulis ke file lama.
// Tidak berbuat apa-apa bila logger tidak menulis ke file.
func (l *Logger) Reopen() error {
	if l == nil || !l.useFile {
		return nil
	}
	f, err := os.OpenFile(l.logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0640)
	if err != nil {
		return fmt.Errorf("failed to reopen log file: %w", err)
	}
	l.fileMu.Lock()
	old := l.file
	if old == nil { // sudah Close: jangan hidupkan lagi file yang tidak akan pernah ditutup
		l.fileMu.Unlock()
		return f.Close()
	}
	_ = l.fileBuf.Flush() // baris yang sudah di buffer masuk ke file lama
	l.file = f
	l.fileBuf.Reset(f)
	l.fileMu.Unlock()
	return old.Close()
}

// writeLog writes the log message to console and/or file
func (l *Logger) writeLog(msg *logMessage) {
	if msg == nil {
		return
	}
	l.reportDropped()
	var formatted string
	var stdParts *standardLogParts

	if msg.formatted != "" {
		formatted = msg.formatted
	} else if msg.entry != nil {
		formatted = l.formatMandatoryMessage(*msg.entry)
	} else {
		p := l.buildStandardLogParts(msg.time, msg.level, msg.uuid, msg.traceID, msg.body, msg.file, msg.line, msg.function)
		formatted = p.plainLine()
		stdParts = &p
	}

	formatted = escapeControl(formatted)

	// Konsol: warna; log standar pakai part yang sama dengan plainLine (tanpa regex / parse).
	if l.enableConsole {
		out := l.stdout
		if msg.level == "ERROR" || msg.level == "FATAL" {
			out = l.stderr
		}
		var consoleLine string
		if msg.formatted != "" || msg.entry != nil {
			consoleLine = colorizeMandatoryConsole(formatted, msg.level)
		} else {
			consoleLine = stdParts.consoleColoredLine()
		}
		_ = writeLine(out, consoleLine)
	}

	// Write to file if enabled (TANPA WARNA - plain text)
	if l.useFile {
		l.fileMu.Lock()
		var err error
		if l.fileBuf != nil {
			if err = writeLine(l.fileBuf, formatted); err != nil { // Plain text, no color codes
				l.fileBuf.Reset(l.file) // error bufio menempel selamanya; reset supaya bisa pulih
			}
		}
		l.fileMu.Unlock()
		if err != nil {
			l.noteFileWrite(err)
		}
	}
}

// Close closes the log file and shuts down the async worker
func (l *Logger) Close() error {
	if l == nil {
		return nil
	}
	var err error

	l.closeOnce.Do(func() {
		l.shutdownMu.Lock()
		l.isShutdown = true
		l.shutdownMu.Unlock()

		if l.closed != nil {
			close(l.closed)
		}

		l.wg.Wait()

		for {
			select {
			case msg := <-l.logChan:
				if msg != nil {
					l.writeLog(msg)
				}
			default:
				goto drained
			}
		}
	drained:
		l.reportDropped()
		l.flush()

		l.fileMu.Lock()
		if l.file != nil {
			err = l.file.Close()
			l.file = nil
			l.fileBuf = nil
		}
		l.fileMu.Unlock()
	})

	return err
}

// getCallerInfo returns the file, line number, and function name of the caller
func getCallerInfo(skip int) (file string, line int, function string) {
	pc, filePath, line, ok := runtime.Caller(skip)
	if !ok {
		return "unknown", 0, "unknown"
	}
	// Get only the filename, not the full path
	file = filepath.Base(filePath)

	// Get function name
	fn := runtime.FuncForPC(pc)
	if fn != nil {
		function = fn.Name()
		// Fungsi generic: "pkg.F[...]" — isi kurung juga bertitik, jadi buang dulu mulai '['.
		if i := strings.IndexByte(function, '['); i >= 0 {
			function = function[:i]
		}
		// Remove package path, keep only function name
		// Example: github.com/user/package.functionName -> functionName
		parts := strings.Split(function, ".")
		if len(parts) > 0 {
			function = parts[len(parts)-1]
		}
	} else {
		function = "unknown"
	}

	return file, line, function
}

// fieldPipeEscaper: "|" -> `\|` untuk nilai dari luar di semua baris log (standar & mandatory),
// supaya input tidak bisa memalsukan field bagi parser yang memisah baris dengan " | ".
var fieldPipeEscaper = strings.NewReplacer("|", `\|`)

// formatMandatoryMessage formats the log message with all mandatory fields in a readable format
func (l *Logger) formatMandatoryMessage(entry logEntry) string {
	if l == nil {
		return ""
	}
	// Nilai bisa dari user (body, pesan, path URL): "|" di-escape supaya tidak bisa memalsukan
	// field baru bagi parser yang memisah baris dengan " | ".
	esc := fieldPipeEscaper.Replace
	var parts []string

	parts = append(parts, fmt.Sprintf("[%s]", entry.Timestamp))
	parts = append(parts, fmt.Sprintf("[%s]", entry.LogLevel))

	if entry.Flag != "" {
		parts = append(parts, fmt.Sprintf("[%s]", entry.Flag))
	}

	// Service information
	if entry.ServiceName != "unknown" {
		parts = append(parts, fmt.Sprintf("Service: %s", esc(entry.ServiceName)))
	}

	// Method and Routing/Endpoint - make it clear and prominent
	if entry.MethodType != "unknown" && entry.Endpoint != "unknown" {
		// Format: METHOD /route/path (more readable)
		parts = append(parts, fmt.Sprintf("[%s] %s", esc(entry.MethodType), esc(entry.Endpoint)))
	} else if entry.MethodType != "unknown" {
		parts = append(parts, fmt.Sprintf("Method: %s", esc(entry.MethodType)))
	} else if entry.Endpoint != "unknown" {
		parts = append(parts, fmt.Sprintf("Route: %s", esc(entry.Endpoint)))
	}

	// IDs
	if entry.TransactionID != "" {
		parts = append(parts, fmt.Sprintf("TxnID: %s", esc(entry.TransactionID)))
	}

	if entry.TraceID != "" && entry.TraceID != entry.TransactionID {
		parts = append(parts, fmt.Sprintf("TraceID: %s", esc(entry.TraceID)))
	}

	// Execution time
	if entry.ExecutionTime != "" {
		parts = append(parts, fmt.Sprintf("Duration: %s", entry.ExecutionTime))
	}

	// Server IP
	parts = append(parts, fmt.Sprintf("IP: %s", entry.ServerIP))

	// Body (if present)
	if entry.Body != "" {
		parts = append(parts, fmt.Sprintf("Body: %s", esc(entry.Body)))
	}

	// Message
	parts = append(parts, fmt.Sprintf("→ %s", esc(entry.Message)))

	return strings.Join(parts, " | ")
}

// Error logs an error message
func (l *Logger) Error(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "ERROR", message, args...)
}

// Warning logs a warning message
func (l *Logger) Warning(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "WARNING", message, args...)
}

// Success logs a success message
func (l *Logger) Success(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "SUCCESS", message, args...)
}

// Info logs an info message
func (l *Logger) Info(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "INFO", message, args...)
}

// Errorf logs a formatted error message
func (l *Logger) Errorf(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "ERROR", format, args...)
}

// Warningf logs a formatted warning message
func (l *Logger) Warningf(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "WARNING", format, args...)
}

// Successf logs a formatted success message
func (l *Logger) Successf(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "SUCCESS", format, args...)
}

// Infof logs a formatted info message
func (l *Logger) Infof(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "INFO", format, args...)
}

// ErrorCtx logs an error message with context
func (l *Logger) ErrorCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "ERROR", message, args...)
}

// WarningCtx logs a warning message with context
func (l *Logger) WarningCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "WARNING", message, args...)
}

// SuccessCtx logs a success message with context
func (l *Logger) SuccessCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "SUCCESS", message, args...)
}

// InfoCtx logs an info message with context
func (l *Logger) InfoCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "INFO", message, args...)
}

// enqueueFormattedCtx adalah satu-satunya jalur masuk log biasa (semua method X, Xf, XCtx, XfCtx).
// UUID dari ctx; ctx tanpa UUID = UUID baru. Level dicek dulu supaya log yang dibuang tidak membuat UUID.
// Stack: user -> Info/Infof/InfoCtx/... -> enqueueFormattedCtx -> getCallerInfo, maka skip=3.
func (l *Logger) enqueueFormattedCtx(ctx context.Context, level, format string, args ...interface{}) {
	if l == nil || !l.enabled(level) {
		return
	}
	file, line, function := getCallerInfo(3)
	l.enqueueStandard(ctx, level, formatBody(format, args), file, line, function)
}

func (l *Logger) enqueueStandard(ctx context.Context, level, body, file string, line int, function string) {
	_ = l.tryEnqueue(&logMessage{
		level:    level,
		uuid:     getUUIDFromContext(ctx),
		traceID:  l.traceIDFrom(ctx),
		body:     body,
		time:     TimestampWIB(),
		file:     file,
		line:     line,
		function: function,
	})
}

// traceIDFrom: trace ID dari LoggerConfig.TraceIDFromContext, "" bila tidak diset.
func (l *Logger) traceIDFrom(ctx context.Context) string {
	if l.traceIDFromContext == nil || ctx == nil {
		return ""
	}
	return l.traceIDFromContext(ctx)
}

// LogDepth menulis log standar seperti InfoCtx/ErrorCtx, untuk dipanggil dari wrapper:
// skip = jumlah frame wrapper di antara LogDepth dan kode yang ingin tercatat sebagai
// pemanggil (0 = pemanggil LogDepth sendiri). level: TRACE, DEBUG, INFO, SUCCESS,
// WARNING, ERROR, FATAL (tidak peka huruf besar/kecil).
func (l *Logger) LogDepth(ctx context.Context, skip int, level, format string, args ...interface{}) {
	level = strings.ToUpper(level)
	if l == nil || !l.enabled(level) {
		return
	}
	file, line, function := getCallerInfo(skip + 2)
	l.enqueueStandard(ctx, level, formatBody(format, args), file, line, function)
}

// Format memformat pesan persis seperti method log (struct bertag `sysmask` di-mask),
// supaya teks yang sama bisa dikirim ke tujuan lain, mis. event di span tracing.
func Format(format string, args ...interface{}) string {
	return formatBody(format, args)
}

// ErrorfCtx logs a formatted error message with context
func (l *Logger) ErrorfCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "ERROR", format, args...)
}

// WarningfCtx logs a formatted warning message with context
func (l *Logger) WarningfCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "WARNING", format, args...)
}

// SuccessfCtx logs a formatted success message with context
func (l *Logger) SuccessfCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "SUCCESS", format, args...)
}

// InfofCtx logs a formatted info message with context
func (l *Logger) InfofCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "INFO", format, args...)
}

// ========== TRACE ==========

// Trace logs a trace message (lowest verbosity, untuk diagnostik mendetail)
func (l *Logger) Trace(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "TRACE", message, args...)
}

// Tracef logs a formatted trace message
func (l *Logger) Tracef(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "TRACE", format, args...)
}

// TraceCtx logs a trace message with context
func (l *Logger) TraceCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "TRACE", message, args...)
}

// TracefCtx logs a formatted trace message with context
func (l *Logger) TracefCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "TRACE", format, args...)
}

// ========== DEBUG ==========

// Debug logs a debug message (verbose, untuk pengembangan)
func (l *Logger) Debug(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "DEBUG", message, args...)
}

// Debugf logs a formatted debug message
func (l *Logger) Debugf(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "DEBUG", format, args...)
}

// DebugCtx logs a debug message with context
func (l *Logger) DebugCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "DEBUG", message, args...)
}

// DebugfCtx logs a formatted debug message with context
func (l *Logger) DebugfCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "DEBUG", format, args...)
}

// ========== FATAL ==========
// Catatan: Fatal hanya menulis log dengan level FATAL; method ini TIDAK
// memanggil os.Exit. Pemanggil yang ingin menghentikan program bisa
// melakukannya sendiri setelah memanggil Fatal/Fatalf.

// Fatal logs a fatal message (severitas tertinggi)
func (l *Logger) Fatal(message string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "FATAL", message, args...)
}

// Fatalf logs a formatted fatal message
func (l *Logger) Fatalf(format string, args ...interface{}) {
	l.enqueueFormattedCtx(context.Background(), "FATAL", format, args...)
}

// FatalCtx logs a fatal message with context
func (l *Logger) FatalCtx(ctx context.Context, message string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "FATAL", message, args...)
}

// FatalfCtx logs a formatted fatal message with context
func (l *Logger) FatalfCtx(ctx context.Context, format string, args ...interface{}) {
	l.enqueueFormattedCtx(ctx, "FATAL", format, args...)
}

// LogWithMandatoryFields logs with all mandatory fields
func (l *Logger) LogWithMandatoryFields(ctx context.Context, level string, flag LogFlag, message string, body string) {
	// Satu bentuk level (huruf besar) untuk filter, warna, dan stderr.
	level = strings.ToUpper(level)
	if l == nil || !l.enabled(level) {
		return
	}
	now := TimestampWIB()
	timestamp := now.Format(standardLogTimeLayout)

	// Extract all values from context
	id := getUUIDFromContext(ctx) // sekali: TxnID dan TraceID fallback harus sama
	transactionID := getValueFromContext(ctx, TransactionIDKey, id)
	traceID := getValueFromContext(ctx, TraceIDKey, id)
	if otelTraceID := l.traceIDFrom(ctx); otelTraceID != "" {
		traceID = otelTraceID
	}
	serviceName := getValueFromContext(ctx, ServiceNameKey, "unknown")
	endpoint := getValueFromContext(ctx, EndpointKey, "unknown")
	methodType := getValueFromContext(ctx, MethodKey, "unknown")

	// Calculate execution time if start time exists
	// Durasi presisi mikrodetik (satuan tetap ms) supaya request < 1 ms tetap punya Duration.
	// Event START tidak diberi durasi (selalu ~0).
	executionTime := ""
	if startTime, ok := getStartTimeFromContext(ctx); ok && flag != FlagStart {
		// time.Since memakai jam monotonik (start dari time.Now()), jadi koreksi NTP tidak bikin durasi minus.
		executionTime = fmt.Sprintf("%.3fms", float64(time.Since(startTime).Microseconds())/1000)
	}

	entry := logEntry{
		Timestamp:     timestamp,
		LogLevel:      level,
		TransactionID: transactionID,
		ServiceName:   serviceName,
		Endpoint:      endpoint,
		MethodType:    methodType,
		ExecutionTime: executionTime,
		ServerIP:      l.ipAddress,
		TraceID:       traceID,
		Body:          body,
		Flag:          flag,
		Message:       message,
	}

	// Kirim ke console/file bila diaktifkan
	if l.enableConsole || l.useFile {
		formatted := l.formatMandatoryMessage(entry)
		msg := &logMessage{
			level:     level,
			entry:     &entry,
			formatted: formatted,
		}
		_ = l.tryEnqueue(msg)
	}
}

// LogStart logs a START event with all mandatory fields
func (l *Logger) LogStart(ctx context.Context, level string, message string, body string) {
	l.LogWithMandatoryFields(ctx, level, FlagStart, message, body)
}

// LogStop logs a STOP event with all mandatory fields
func (l *Logger) LogStop(ctx context.Context, level string, message string, body string) {
	l.LogWithMandatoryFields(ctx, level, FlagStop, message, body)
}

// LogWithBody logs with body and all mandatory fields
func (l *Logger) LogWithBody(ctx context.Context, level string, message string, body string) {
	l.LogWithMandatoryFields(ctx, level, "", message, body)
}

// Start creates a new context with all configuration and logs a START event
// This is a convenience method that sets up everything in one call
func (l *Logger) Start(ctx context.Context, config StartConfig) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if l == nil {
		return ctx
	}

	// Generate or use existing UUID
	if config.TransactionID == "" {
		ctx = WithNewUUID(ctx)
	} else {
		ctx = WithUUID(ctx, config.TransactionID)
		ctx = WithTransactionID(ctx, config.TransactionID)
	}

	// Set service name: dari StartConfig atau default dari LoggerConfig (satu kesatuan)
	serviceName := config.ServiceName
	if serviceName == "" {
		serviceName = l.defaultServiceName
	}
	if serviceName != "" {
		ctx = WithServiceName(ctx, serviceName)
	}

	// Set endpoint if provided
	if config.Endpoint != "" {
		ctx = WithEndpoint(ctx, config.Endpoint)
	}

	// Set method if provided
	if config.Method != "" {
		ctx = WithMethod(ctx, config.Method)
	}

	// Set trace ID if provided
	if config.TraceID != "" {
		ctx = WithTraceID(ctx, config.TraceID)
	}

	// Set start time for execution time tracking
	// time.Now(), bukan TimestampWIB(): .In(loc) membuang jam monotonik yang dibutuhkan untuk durasi.
	ctx = WithStartTime(ctx, time.Now())

	// Set default level if not provided
	level := config.Level
	if level == "" {
		level = "INFO"
	}

	// Set default message if not provided
	message := config.Message
	if message == "" {
		message = "Request started"
	}

	// Log START event
	l.LogStart(ctx, level, message, config.Body)

	return ctx
}

// Stop logs a STOP event using the context from Start
func (l *Logger) Stop(ctx context.Context, level string, message string, body string) {
	if l == nil {
		return
	}
	if message == "" {
		message = "Request completed"
	}
	if level == "" {
		level = "SUCCESS"
	}
	l.LogStop(ctx, level, message, body)
}
