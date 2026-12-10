package logger

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
)

// HTTPRequestInfo contains information extracted from HTTP request
// Interface ini memungkinkan logger bekerja dengan berbagai web framework
type HTTPRequestInfo interface {
	Method() string
	Path() string
	Body() string
	Context() context.Context
}

// standardHTTPRequest implements HTTPRequestInfo for standard net/http
type standardHTTPRequest struct {
	req *http.Request
}

func (r *standardHTTPRequest) Method() string {
	if r.req == nil {
		return ""
	}
	return r.req.Method
}

func (r *standardHTTPRequest) Path() string {
	if r.req == nil {
		return ""
	}
	return r.req.URL.Path
}

func (r *standardHTTPRequest) Body() string {
	// Body reading should be handled by framework middleware
	return ""
}

func (r *standardHTTPRequest) Context() context.Context {
	if r.req == nil {
		return context.Background()
	}
	return r.req.Context()
}

// StartFromHTTPRequestInfo creates context from HTTPRequestInfo and logs START event
// Ini membuat logger bisa bekerja dengan berbagai web framework
func (l *Logger) StartFromHTTPRequestInfo(reqInfo HTTPRequestInfo, config StartConfig) context.Context {
	if l == nil {
		return context.Background()
	}
	ctx := context.Background()
	if reqInfo != nil {
		if c := reqInfo.Context(); c != nil {
			ctx = c
		}
		// Method/endpoint dari request; config.Method/Endpoint menimpa di Start.
		if m := reqInfo.Method(); m != "" {
			ctx = WithMethod(ctx, m)
		}
		if p := reqInfo.Path(); p != "" {
			ctx = WithEndpoint(ctx, p)
		}
		// Aturan sama dengan StartFromRequest: body request hanya bila diminta, maks 4 KB.
		if config.LogRequestBody && config.Body == "" {
			config.Body = l.bodyForLog([]byte(reqInfo.Body()))
		}
	}
	return l.Start(ctx, config)
}

// MiddlewareConfig untuk konfigurasi middleware
type MiddlewareConfig struct {
	ServiceName string   // Nama service
	SkipPaths   []string // Path yang di-skip dari logging

	// StartLevel adalah level log untuk event START (kosong = default Start: "INFO")
	// Set ke "DEBUG" atau "TRACE" bila tidak ingin event request masuk ke log produksi.
	StartLevel string

	// StopLevelFn adalah mapper kustom dari HTTP status code ke level log untuk event STOP.
	// Bila nil, dipakai default LevelFromStatusCode (lihat dokumentasi fungsinya).
	StopLevelFn func(status int) string

	// LogResponseBody: catat response body (maks 4 KB) di event STOP. Default false,
	// karena response sering berisi token / data pribadi.
	LogResponseBody bool
}

// LevelFromStatusCode mengembalikan log level yang sesuai untuk HTTP status code:
//
//	1xx -> "DEBUG"   (informational; jarang dipakai aplikasi)
//	2xx -> "SUCCESS" (request berhasil)
//	3xx -> "INFO"    (redirect adalah perilaku HTTP normal, bukan warning)
//	4xx -> "WARNING" (client error: bad request, unauthorized, not found, dll)
//	5xx -> "ERROR"   (server error: internal error, bad gateway, dll)
//
// Status di luar range tersebut (mis. 0 atau negatif) dianggap "INFO".
// Untuk override, set MiddlewareConfig.StopLevelFn.
// Dipakai juga oleh middleware framework lain (Gin/Echo) supaya aturannya sama.
func LevelFromStatusCode(status int) string {
	switch {
	case status >= 500:
		return "ERROR"
	case status >= 400:
		return "WARNING"
	case status >= 300:
		return "INFO"
	case status >= 200:
		return "SUCCESS"
	case status >= 100:
		return "DEBUG"
	default:
		return "INFO"
	}
}

// passthroughMiddleware mengembalikan middleware no-op yang hanya forward ke next handler.
// Dipakai sebagai fallback bila logger nil agar pemanggil tetap aman.
func passthroughMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if next != nil {
				next.ServeHTTP(w, r)
			}
		})
	}
}

// shouldSkipPath mengecek apakah path request termasuk dalam SkipPaths.
func shouldSkipPath(r *http.Request, skipPaths []string) bool {
	if r == nil || r.URL == nil {
		return false
	}
	for _, p := range skipPaths {
		if r.URL.Path == p {
			return true
		}
	}
	return false
}

// resolveStopLevelFn mengembalikan mapper status->level dengan default LevelFromStatusCode.
func resolveStopLevelFn(fn func(int) string) func(int) string {
	if fn == nil {
		return LevelFromStatusCode
	}
	return fn
}

// handleHTTPRequest menjalankan satu siklus log START -> next handler -> log STOP
// untuk net/http standard library. Mengisolasi logika supaya middleware tetap ringkas.
func (l *Logger) handleHTTPRequest(
	w http.ResponseWriter,
	r *http.Request,
	next http.Handler,
	serviceName, startLevel string,
	stopLevelFn func(int) string,
	logBody bool,
) {
	reqInfo := &standardHTTPRequest{req: r}
	startConfig := StartConfig{
		ServiceName: serviceName,
		Level:       startLevel,
	}
	ctx := l.StartFromHTTPRequestInfo(reqInfo, startConfig)

	wrapped := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}
	if logBody {
		wrapped.captureLimit = l.bodyCaptureLimit()
	}

	// Handler panic: tetap catat STOP sebagai ERROR, lalu panic ulang supaya perilaku net/http tidak berubah.
	defer func() {
		if rec := recover(); rec != nil {
			// ErrAbortHandler = pembatalan disengaja (mis. ReverseProxy saat client putus), bukan error.
			if rec == http.ErrAbortHandler {
				l.Stop(ctx, "WARNING", "Request aborted", "")
			} else {
				l.Stop(ctx, "ERROR", fmt.Sprintf("Request panicked: %v", maskArgs([]interface{}{rec})...), "")
			}
			panic(rec)
		}
	}()
	next.ServeHTTP(wrapped, r.WithContext(ctx))

	wrapped.mu.Lock()
	status := wrapped.statusCode
	body := ""
	if len(wrapped.body) > 0 {
		body = l.bodyForLog(wrapped.body)
	}
	wrapped.mu.Unlock()

	l.Stop(ctx, stopLevelFn(status), "Request completed", body)
}

// StandardHTTPMiddleware untuk net/http standard library
func (l *Logger) StandardHTTPMiddleware(config MiddlewareConfig) func(http.Handler) http.Handler {
	if l == nil {
		return passthroughMiddleware()
	}

	stopLevelFn := resolveStopLevelFn(config.StopLevelFn)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r == nil || w == nil || shouldSkipPath(r, config.SkipPaths) {
				if next != nil {
					next.ServeHTTP(w, r)
				}
				return
			}
			l.handleHTTPRequest(w, r, next, config.ServiceName, config.StartLevel, stopLevelFn, config.LogResponseBody)
		})
	}
}

// responseWriter wraps http.ResponseWriter untuk capture status code dan body
type responseWriter struct {
	http.ResponseWriter
	mu           sync.Mutex
	statusCode   int
	wroteHeader  bool // status final sudah terkirim; WriteHeader berikutnya diabaikan net/http, jadi juga di sini
	captureLimit int  // byte body yang ditangkap (0 = tidak; dari MiddlewareConfig.LogResponseBody)
	body         []byte
}

func (rw *responseWriter) WriteHeader(code int) {
	rw.mu.Lock()
	if !rw.wroteHeader {
		rw.statusCode = code
		rw.wroteHeader = code >= 200 // 1xx (mis. 103 Early Hints) boleh disusul status final
	}
	rw.mu.Unlock()
	rw.ResponseWriter.WriteHeader(code)
}

// markBodyStarted: body mulai dikirim tanpa status final = net/http mengirim 200 implisit
// (juga setelah 1xx seperti 103). Panggil dengan rw.mu terkunci.
func (rw *responseWriter) markBodyStarted() {
	if !rw.wroteHeader {
		if rw.statusCode < 200 {
			rw.statusCode = http.StatusOK
		}
		rw.wroteHeader = true
	}
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	rw.mu.Lock()
	rw.markBodyStarted()
	// Simpan maksimal captureLimit+1 byte (lebihnya cukup untuk tahu body terpotong).
	if room := rw.captureLimit + 1 - len(rw.body); rw.captureLimit > 0 && room > 0 {
		rw.body = append(rw.body, b[:min(room, len(b))]...)
	}
	rw.mu.Unlock()
	return rw.ResponseWriter.Write(b)
}

// ReadFrom meneruskan ke io.ReaderFrom writer asli (sendfile untuk http.ServeFile) bila body
// tidak perlu ditangkap. Bila ditangkap, lewat Write; struct{io.Writer} mencegah io.Copy
// memanggil ReadFrom ini lagi (rekursi).
func (rw *responseWriter) ReadFrom(src io.Reader) (int64, error) {
	if rf, ok := rw.ResponseWriter.(io.ReaderFrom); ok && rw.captureLimit == 0 {
		rw.mu.Lock()
		rw.markBodyStarted()
		rw.mu.Unlock()
		return rf.ReadFrom(src)
	}
	return io.Copy(struct{ io.Writer }{rw}, src)
}

// Flush meneruskan ke writer asli agar SSE/streaming tetap jalan.
func (rw *responseWriter) Flush() {
	if f, ok := rw.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hijack meneruskan ke writer asli agar websocket tetap jalan.
func (rw *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := rw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("underlying ResponseWriter does not implement http.Hijacker")
	}
	conn, buf, err := h.Hijack()
	if err == nil {
		// Balasan 101 ditulis langsung ke koneksi, tidak lewat WriteHeader.
		rw.mu.Lock()
		rw.statusCode = http.StatusSwitchingProtocols
		rw.mu.Unlock()
	}
	return conn, buf, err
}

// Unwrap dipakai http.ResponseController untuk mencapai writer asli.
func (rw *responseWriter) Unwrap() http.ResponseWriter { return rw.ResponseWriter }
