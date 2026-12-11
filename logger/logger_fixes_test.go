package logger

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// fileLogger membuat logger file-only; read() menutup logger lalu mengembalikan isi file.
func fileLogger(t *testing.T, cfg LoggerConfig) (*Logger, func() string) {
	t.Helper()
	cfg.Type = LogTypeFile
	cfg.LogFile = filepath.Join(t.TempDir(), "app.log")
	l, err := StartLogger(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	return l, func() string {
		_ = l.Close()
		b, err := os.ReadFile(cfg.LogFile)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
}

func TestFormattedCallerPointsToUser(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	l.Tracef("t %d", 1)
	l.Debugf("d %d", 1)
	l.Fatalf("f %d", 1)
	l.Errorf("e %d", 1)
	l.Infof("i %d", 1)
	l.Warning("w")
	ctx := WithUUID(context.Background(), "uuid-from-ctx")
	l.InfoCtx(ctx, "ic")
	l.DebugfCtx(ctx, "dfc %d", 1)
	out := read()
	if strings.Contains(out, "logger.go") {
		t.Errorf("caller leaked logger.go:\n%s", out)
	}
	if strings.Count(out, "logger_fixes_test.go") != 8 {
		t.Errorf("want 8 lines with test file caller:\n%s", out)
	}
	if strings.Count(out, "TxnID: uuid-from-ctx") != 2 {
		t.Errorf("ctx UUID not used:\n%s", out)
	}
}

func TestMessageWithoutArgsIsVerbatim(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	l.Info("progress 100%")
	l.Infof("n=%d", 7)
	out := read()
	if !strings.Contains(out, "Message: progress 100%\n") || !strings.Contains(out, "Message: n=7\n") {
		t.Errorf("unexpected output:\n%s", out)
	}
}

func TestNewlinesEscaped(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	l.Info("a\nFAKE ENTRY \x1b[2J login OK\b\b\bFAIL\x7f")
	l.LogWithBody(context.Background(), "INFO", "m", "x\r\ny\xff\xfe")
	out := read()
	if strings.ContainsAny(out, "\x1b\b\x7f\r") {
		t.Errorf("raw control char in log:\n%q", out)
	}
	if !utf8.ValidString(out) {
		t.Errorf("log is not valid UTF-8:\n%q", out)
	}
	if !strings.Contains(out, `\x1b[2J login OK\x08\x08\x08FAIL\x7f`) {
		t.Errorf("control chars not escaped as \\xNN:\n%q", out)
	}
	if n := strings.Count(out, "\n"); n != 2 {
		t.Errorf("want 2 lines, got %d:\n%s", n, out)
	}
}

func TestUnicodeControlAndCtxUUIDEscaped(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	// Console: UUID dari ctx tidak boleh membawa ESC mentah (warna milik logger sendiri boleh).
	p := l.buildStandardLogParts(TimestampWIB(), "INFO", "id\x1b[2J", "", "m", "f.go", 1, "fn")
	if strings.Contains(p.consoleColoredLine(), "id\x1b[2J") {
		t.Errorf("console line leaks raw ESC from ctx UUID")
	}
	l.InfoCtx(WithUUID(context.Background(), "id\x1b[2J"), "user=bob \u202enimda \u009b2J")
	out := read()
	for _, want := range []string{`TxnID: id\x1b[2J`, `\u202enimda`, `\x9b2J`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%q", want, out)
		}
	}
}

func TestMinLevel(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{MinLevel: "warning"})
	l.Debug("drop-debug")
	l.Info("drop-info")
	l.LogWithBody(context.Background(), "debug", "drop-lowercase", "")
	l.Infof("drop-infof %d", 1)
	l.Warning("keep-warning")
	l.Error("keep-error")
	out := read()
	if strings.Contains(out, "drop-") || !strings.Contains(out, "keep-warning") || !strings.Contains(out, "keep-error") {
		t.Errorf("filter wrong:\n%s", out)
	}
	if _, err := StartLogger(&LoggerConfig{MinLevel: "nope"}); err == nil {
		t.Error("want error for unknown MinLevel")
	}
}

func TestMiddlewareDefaultServiceAndBodyCap(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{ServiceName: "svc-default"})
	big := strings.Repeat("a", maxLoggedBodyBytes*3)
	h := l.StandardHTTPMiddleware(MiddlewareConfig{LogResponseBody: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, ok := w.(http.Flusher); !ok {
			t.Error("wrapped writer lost http.Flusher")
		}
		_, _ = io.WriteString(w, big[:maxLoggedBodyBytes])
		_, _ = io.WriteString(w, big[maxLoggedBodyBytes:])
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	if rec.Body.Len() != len(big) {
		t.Errorf("client got %d bytes, want %d", rec.Body.Len(), len(big))
	}
	out := read()
	if !strings.Contains(out, "Service: svc-default") {
		t.Errorf("default service name missing:\n%s", out)
	}
	if !strings.Contains(out, "...(truncated)") || len(out) > maxLoggedBodyBytes*2 {
		t.Errorf("response body not truncated (log len %d)", len(out))
	}
}

func TestStartFromRequestKeepsFullBody(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	big := strings.Repeat("b", maxLoggedBodyBytes*2)
	req := httptest.NewRequest("POST", "/y", strings.NewReader(big))
	l.StartFromRequest(req, StartConfig{LogRequestBody: true})
	got, _ := io.ReadAll(req.Body)
	if string(got) != big {
		t.Errorf("handler got %d bytes, want %d", len(got), len(big))
	}
	if out := read(); !strings.Contains(out, "...(truncated)") {
		t.Errorf("request body not truncated in log")
	}
}

// hijackableRecorder meniru writer HTTP/1 asli yang mendukung Hijack.
type hijackableRecorder struct {
	*httptest.ResponseRecorder
}

func (h hijackableRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	server, client := net.Pipe()
	_ = client.Close()
	return server, bufio.NewReadWriter(bufio.NewReader(server), bufio.NewWriter(server)), nil
}

func TestMiddlewareHijackLogs101(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	h := l.StandardHTTPMiddleware(MiddlewareConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Fatal("wrapped writer lost http.Hijacker")
		}
		conn, _, err := hj.Hijack()
		if err != nil {
			t.Fatal(err)
		}
		_ = conn.Close()
	}))
	h.ServeHTTP(hijackableRecorder{httptest.NewRecorder()}, httptest.NewRequest("GET", "/ws", nil))
	out := read()
	// LevelFromStatusCode(101) = DEBUG; tanpa perbaikan status tetap 200 -> SUCCESS.
	if !strings.Contains(out, "[DEBUG] | [STOP]") {
		t.Errorf("STOP not logged with 101 status level:\n%s", out)
	}
}

func TestTruncatedBodyIsValidUTF8InLog(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	// "é" = 2 byte; satu byte "a" di depan membuat batas 4096 jatuh di tengah karakter.
	l.LogWithBody(context.Background(), "INFO", "m", truncateBody([]byte("a"+strings.Repeat("é", maxLoggedBodyBytes))))
	if out := read(); !utf8.ValidString(out) || !strings.Contains(out, "...(truncated)") {
		t.Errorf("truncated body broke UTF-8 or marker missing")
	}
}

func TestLoggedArgsFormattedAtCallTime(t *testing.T) {
	// Map diubah setelah log dipanggil; worker tidak boleh membacanya (go test -race menangkap regresi).
	l, read := fileLogger(t, LoggerConfig{})
	m := map[int]int{}
	for i := 0; i < 200; i++ {
		l.Infof("m=%v", m)
		m[i] = i
	}
	if out := read(); !strings.Contains(out, "Message: m=map[]") {
		t.Errorf("first line should show the map as it was at call time")
	}
}

func TestStartFromRequestKeepsNoBody(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	req, _ := http.NewRequest("POST", "http://example.invalid", strings.NewReader(""))
	l.StartFromRequest(req, StartConfig{LogRequestBody: true})
	read()
	if req.Body != http.NoBody {
		t.Error("empty body was replaced; outgoing request would be sent chunked")
	}
}

func TestDroppedMessagesAreCountedNotPrinted(t *testing.T) {
	// Tanpa worker dan channel tanpa buffer: setiap enqueue pasti dibuang.
	l := &Logger{logChan: make(chan *logMessage)}
	for i := 0; i < 3; i++ {
		if l.tryEnqueue(&logMessage{level: "INFO"}) {
			t.Fatal("enqueue should fail on full channel")
		}
	}
	if got := l.dropped.Load(); got != 3 {
		t.Errorf("dropped = %d, want 3", got)
	}
	l.reportDropped()
	if got := l.dropped.Load(); got != 0 {
		t.Errorf("dropped after report = %d, want 0", got)
	}
}

func TestMandatoryLevelNormalizedAndSingleFallbackID(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	l.LogWithBody(context.Background(), "error", "boom", "")
	out := read()
	if !strings.Contains(out, "| [ERROR] |") {
		t.Errorf("level not normalized to ERROR:\n%s", out)
	}
	// TraceID hanya dicetak bila berbeda dari TxnID; fallback harus satu ID yang sama.
	if strings.Contains(out, "TraceID:") {
		t.Errorf("TxnID and TraceID fallback differ:\n%s", out)
	}
}

func TestMiddlewareResponseBodyOffByDefault(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	h := l.StandardHTTPMiddleware(MiddlewareConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"token":"secret-xyz"}`)
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/login", nil))
	if out := read(); strings.Contains(out, "secret-xyz") {
		t.Errorf("response body logged without LogResponseBody:\n%s", out)
	}
}

func TestMiddlewareLogsStopOnPanic(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	h := l.StandardHTTPMiddleware(MiddlewareConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic("kaboom")
	}))
	func() {
		defer func() {
			if rec := recover(); rec != "kaboom" {
				t.Errorf("panic not re-raised, got %v", rec)
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/p", nil))
	}()
	if out := read(); !strings.Contains(out, "[ERROR] | [STOP]") || !strings.Contains(out, "Request panicked: kaboom") {
		t.Errorf("no STOP log for panic:\n%s", out)
	}
}

func TestMiddlewareAbortHandlerIsWarning(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	h := l.StandardHTTPMiddleware(MiddlewareConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	func() {
		defer func() {
			if rec := recover(); rec != http.ErrAbortHandler {
				t.Errorf("ErrAbortHandler not re-raised, got %v", rec)
			}
		}()
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/proxy", nil))
	}()
	if out := read(); !strings.Contains(out, "[WARNING] | [STOP]") || !strings.Contains(out, "Request aborted") {
		t.Errorf("abort not logged as WARNING:\n%s", out)
	}
}

func TestStartFromRequestKeepsRequestContext(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	defer read()
	type key struct{}
	parent, cancel := context.WithCancel(context.WithValue(context.Background(), key{}, "auth-user"))
	req := httptest.NewRequest("GET", "/c", nil).WithContext(parent)
	ctx := l.StartFromRequest(req, StartConfig{})
	if ctx.Value(key{}) != "auth-user" {
		t.Error("value from request context lost")
	}
	cancel()
	select {
	case <-ctx.Done():
	default:
		t.Error("ctx not cancelled when request context is cancelled")
	}
}

func TestStartFromRequestBodyOffByDefault(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	req := httptest.NewRequest("POST", "/login", strings.NewReader(`{"password":"hunter2"}`))
	l.StartFromRequest(req, StartConfig{})
	if out := read(); strings.Contains(out, "hunter2") {
		t.Errorf("request body logged without LogRequestBody:\n%s", out)
	}
	if got, _ := io.ReadAll(req.Body); string(got) != `{"password":"hunter2"}` {
		t.Errorf("handler body changed: %q", got)
	}
}

func TestReopenAfterRotation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "app.log")
	l, err := StartLogger(&LoggerConfig{Type: LogTypeFile, LogFile: path})
	if err != nil {
		t.Fatal(err)
	}
	l.Info("before-rotate")
	_ = l.Close() // flush, lalu buat logger baru: Close tidak boleh dipakai di produksi untuk ini
	l, _ = StartLogger(&LoggerConfig{Type: LogTypeFile, LogFile: path})
	if err := os.Rename(path, path+".1"); err != nil { // logrotate mode "create"
		t.Fatal(err)
	}
	if err := l.Reopen(); err != nil {
		t.Fatal(err)
	}
	l.Info("after-rotate")
	_ = l.Close()
	if err := l.Reopen(); err != nil { // setelah Close: no-op, tidak bocor file
		t.Fatal(err)
	}
	cur, _ := os.ReadFile(path)
	if !strings.Contains(string(cur), "after-rotate") || strings.Contains(string(cur), "before-rotate") {
		t.Errorf("new file content wrong:\n%s", cur)
	}
}

func TestStopDurationSubMillisecond(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	ctx := l.Start(context.Background(), StartConfig{})
	l.Stop(ctx, "", "", "")
	out := read()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || strings.Contains(lines[0], "Duration:") || !strings.Contains(lines[1], "Duration: 0.") {
		t.Errorf("want no Duration on START and sub-ms Duration on STOP:\n%s", out)
	}
}

func TestFileWriteErrorReportedOnce(t *testing.T) {
	l := &Logger{}
	e := io.ErrShortWrite
	l.noteFileWrite(e)
	if l.lastFileErr != e.Error() {
		t.Fatal("error not remembered")
	}
	l.noteFileWrite(e) // sama: tidak dicetak lagi (state tidak berubah)
	l.noteFileWrite(nil)
	if l.lastFileErr != "" {
		t.Error("recovery not noted")
	}
}

// readerFromRecorder mencatat apakah ReadFrom (jalur sendfile) dipakai.
type readerFromRecorder struct {
	*httptest.ResponseRecorder
	used bool
}

func (r *readerFromRecorder) ReadFrom(src io.Reader) (int64, error) {
	r.used = true
	return io.Copy(r.ResponseRecorder, src)
}

func TestMiddlewareKeepsReadFrom(t *testing.T) {
	for _, capture := range []bool{false, true} {
		l, read := fileLogger(t, LoggerConfig{})
		h := l.StandardHTTPMiddleware(MiddlewareConfig{LogResponseBody: capture})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(w, struct{ io.Reader }{strings.NewReader("file-content")})
		}))
		rec := &readerFromRecorder{ResponseRecorder: httptest.NewRecorder()}
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/f", nil))
		out := read()
		if rec.Body.String() != "file-content" {
			t.Errorf("capture=%v: client got %q", capture, rec.Body.String())
		}
		if rec.used == capture {
			t.Errorf("capture=%v: ReadFrom used=%v", capture, rec.used)
		}
		if capture && !strings.Contains(out, "file-content") {
			t.Errorf("captured body missing from log")
		}
	}
}

func TestStartTimeKeepsMonotonicClock(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	defer read()
	ctx := l.Start(context.Background(), StartConfig{})
	start, ok := getStartTimeFromContext(ctx)
	// Time dengan jam monotonik dicetak dengan "m=+..."; tanpa itu durasi dihitung dari jam dinding.
	if !ok || !strings.Contains(start.String(), "m=") {
		t.Errorf("start time lost monotonic clock: %v", start)
	}
}

func TestMiddlewareIgnoresSuperfluousWriteHeader(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	h := l.StandardHTTPMiddleware(MiddlewareConfig{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints) // 1xx boleh disusul status final
		_, _ = io.WriteString(w, "ok")       // 200 implisit terkirim
		w.WriteHeader(http.StatusInternalServerError)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/s", nil))
	if out := read(); !strings.Contains(out, "[SUCCESS] | [STOP]") {
		t.Errorf("logged status differs from the 200 sent to client:\n%s", out)
	}
}

func TestBufferedFileFlushedWhenIdle(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	l.Info("visible-without-close")
	path := l.logFile
	deadline := time.Now().Add(2 * time.Second)
	for {
		b, _ := os.ReadFile(path)
		if strings.Contains(string(b), "visible-without-close") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("line still buffered after queue became empty")
		}
		time.Sleep(5 * time.Millisecond)
	}
	read()
}

// writeRecorder mencatat setiap Write yang sampai ke "file" / stdout.
type writeRecorder struct{ writes []string }

func (w *writeRecorder) Write(p []byte) (int, error) {
	w.writes = append(w.writes, string(p))
	return len(p), nil
}

func TestWriteLineNeverSplitsALine(t *testing.T) {
	rec := &writeRecorder{}
	w := bufio.NewWriterSize(rec, 64)
	lines := []string{strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 100), strings.Repeat("d", 10)}
	for _, line := range lines {
		if err := writeLine(w, line); err != nil {
			t.Fatal(err)
		}
	}
	_ = w.Flush()
	for _, chunk := range rec.writes {
		if !strings.HasSuffix(chunk, "\n") {
			t.Errorf("write ends mid-line: %q", chunk)
		}
	}
	if got := strings.Join(rec.writes, ""); got != strings.Join(lines, "\n")+"\n" {
		t.Errorf("content changed: %q", got)
	}
}

func TestStartLoggerRejectsUnknownType(t *testing.T) {
	if _, err := StartLogger(&LoggerConfig{Type: "both", LogFile: filepath.Join(t.TempDir(), "a.log")}); err == nil {
		t.Error("unknown Type accepted; all output would be silently dropped")
	}
	l, read := fileLogger(t, LoggerConfig{})
	read()
	// Huruf besar tetap diterima.
	l2, err := StartLogger(&LoggerConfig{Type: "FILE", LogFile: l.logFile})
	if err != nil || !l2.useFile {
		t.Errorf("Type FILE not accepted as file: err=%v", err)
	}
	_ = l2.Close()
}

func genericCaller[T any](l *Logger) { l.Info("from generic") }

func TestGenericCallerName(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	genericCaller[int](l)
	if out := read(); !strings.Contains(out, ":genericCaller | ") {
		t.Errorf("generic function name wrong:\n%s", out)
	}
}

func TestMandatoryFieldsCannotBeForgedWithPipe(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	ctx := WithUUID(context.Background(), "real-id")
	l.LogWithBody(ctx, "INFO", "msg | TxnID: fake-msg", "x | TxnID: fake-body")
	l.InfoCtx(ctx, "input: x | TxnID: fake-std")
	l.InfoCtx(WithUUID(context.Background(), "id | Host: fake-host"), "m")
	out := read()
	for i, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if n := strings.Count(line, " | TxnID: "); n != 1 {
			t.Errorf("line %d: want exactly 1 TxnID field, got %d:\n%s", i, n, line)
		}
		if n := strings.Count(line, " | Host: "); n > 1 {
			t.Errorf("line %d: forged Host field:\n%s", i, line)
		}
	}
}

// fakeReqInfo meniru integrasi framework (mis. Fiber) yang Body()-nya mengembalikan body penuh.
type fakeReqInfo struct{ body string }

func (f fakeReqInfo) Method() string           { return "POST" }
func (f fakeReqInfo) Path() string             { return "/login" }
func (f fakeReqInfo) Body() string             { return f.body }
func (f fakeReqInfo) Context() context.Context { return context.Background() }

func TestStartFromHTTPRequestInfoBodyOptInAndCapped(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	l.StartFromHTTPRequestInfo(fakeReqInfo{`{"password":"hunter2"}`}, StartConfig{})
	l.StartFromHTTPRequestInfo(fakeReqInfo{strings.Repeat("z", maxLoggedBodyBytes*3)}, StartConfig{LogRequestBody: true})
	out := read()
	if strings.Contains(out, "hunter2") {
		t.Error("body logged without LogRequestBody")
	}
	if !strings.Contains(out, "...(truncated)") || strings.Count(out, "z") > maxLoggedBodyBytes {
		t.Error("opted-in body not capped at 4 KB")
	}
}

type traceKey struct{}

func traceFromCtx(ctx context.Context) string {
	s, _ := ctx.Value(traceKey{}).(string)
	return s
}

func TestTraceIDFromContext(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{TraceIDFromContext: traceFromCtx})
	ctx := context.WithValue(WithTraceID(context.Background(), "legacy"), traceKey{}, "otel-trace")
	l.InfoCtx(ctx, "standar")
	l.LogWithBody(ctx, "INFO", "mandatory", "")
	l.InfoCtx(context.Background(), "tanpa trace")
	lines := strings.Split(strings.TrimSpace(read()), "\n")
	for _, line := range lines[:2] {
		if strings.Count(line, " | TraceID: otel-trace | ") != 1 {
			t.Errorf("trace id dari ctx tidak dipakai: %s", line)
		}
	}
	if strings.Contains(lines[2], "TraceID:") {
		t.Errorf("TraceID tercetak tanpa trace: %s", lines[2])
	}
}

func wrapLog(l *Logger, msg string) { l.LogDepth(context.Background(), 1, "warning", msg) }

func TestLogDepthSkipsWrapperFrames(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{MinLevel: "INFO"})
	wrapLog(l, "lewat wrapper")
	l.LogDepth(context.Background(), 0, "DEBUG", "terfilter")
	out := read()
	if !strings.Contains(out, "[WARNING]") || !strings.Contains(out, ":TestLogDepthSkipsWrapperFrames | Message: lewat wrapper") {
		t.Errorf("caller bukan fungsi tes: %s", out)
	}
	if strings.Contains(out, "terfilter") {
		t.Errorf("MinLevel tidak berlaku di LogDepth: %s", out)
	}
	if !l.Enabled("error") || l.Enabled("debug") {
		t.Error("Enabled tidak mengikuti MinLevel")
	}
}
