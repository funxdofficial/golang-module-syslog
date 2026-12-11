# Golang Module Syslog

Library logging untuk Go dengan dukungan error, success, warning, dan info logging. Library ini menyediakan logging dengan informasi lengkap termasuk timestamp, UUID v7, hostname, IP address, method, routing, dan semua field mandatory untuk production logging.

**Fitur Utama:**
- ✅ **Asynchronous Logging** - Non-blocking, high-performance logging dengan goroutine dan channel
- ✅ Support multiple web framework (Gin, Echo, **Fiber via `HTTPRequestInfo`**, standard HTTP, dll) — untuk Fiber tidak ada dependensi bawaan; ikuti contoh di README dan `go get` package Fiber sendiri
- ✅ Auto-extract method dan routing dari HTTP request
- ✅ Built-in middleware untuk standard HTTP
- ✅ Logging ke console (dengan warna) dan file (tanpa warna) secara bersamaan
- ✅ Semua field mandatory untuk production logging

## Fitur

- ✅ **Asynchronous Logging**: Non-blocking logging dengan goroutine dan buffered channel (kapasitas 1000). Semua operasi logging tidak menghambat eksekusi kode utama, meningkatkan performa aplikasi secara signifikan.
- ✅ **Multiple Log Levels**: `TRACE`, `DEBUG`, `INFO`, `SUCCESS`, `WARNING`, `ERROR`, `FATAL` (string level, tidak peka huruf besar/kecil; warna konsol per level)
- ✅ **UUID v7 Support**: Tracking setiap request/session dengan UUID v7 (time-based) menggunakan `github.com/google/uuid`
- ✅ **Context Support**: Integrasi dengan `context.Context` untuk request tracing
- ✅ **Rich Information**: Timestamp, hostname, IP address, file, line, dan function name (caller info di-capture saat pemanggilan, bukan di worker)
- ✅ **Color Output**: Warna berbeda untuk setiap level di console (dengan warna) dan file (tanpa warna)
- ✅ **File Logging**: Optional logging ke file dengan config terpisah
- ✅ **Formatted Messages**: Support untuk formatted messages (Printf style)
- ✅ **Auto Extract HTTP**: Otomatis extract method dan routing dari HTTP request
- ✅ **Multi-Framework Support**: Bisa dipakai dengan Gin, Echo, Fiber (implementasi `HTTPRequestInfo` di aplikasi), standard HTTP, dll
- ✅ **Built-in Middleware**: Middleware siap pakai untuk standard HTTP
- ✅ **Mandatory Fields**: Support semua field mandatory (timestamp, level, transaction ID, service name, endpoint, method, execution time, server IP, trace ID, body, flag, message)
- ✅ **Thread-Safe**: Aman digunakan dari multiple goroutines secara bersamaan
- ✅ **Graceful Shutdown**: `Close()` method akan flush semua log yang tersisa sebelum shutdown

## Instalasi

```bash
go get github.com/funxdofficial/golang-module-syslog/logger
```

## Quick Start

### 1. Buat Logger Instance dengan Config

```go
package main

import (
    "github.com/funxdofficial/golang-module-syslog/logger"
)

func main() {
    // Buat config untuk logger
    config := &logger.LoggerConfig{
        ServiceName: "my-service",        // Optional: default service untuk Start() / context bila StartConfig.ServiceName kosong
        LogFile:     "app.log",            // Path ke file log (required jika Type = "file" atau "all")
        Type:        logger.LogTypeAll,   // Type: "console", "file", atau "all"
        BufferSize:  1000,                // Buffer size untuk async channel (default: 1000, optional)
    }

    appLogger, err := logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
    defer appLogger.Close() // Penting: selalu panggil Close() untuk flush semua log yang tersisa

    // Gunakan logger (semua method non-blocking)
    appLogger.Success("Aplikasi berhasil dimulai")
    appLogger.Info("Sistem logging telah diinisialisasi")
}
```

### 2. Penggunaan dengan Start() dan Config

```go
// Setup config dengan semua field mandatory
config := logger.StartConfig{
    ServiceName:   "user-service",
    Endpoint:      "/api/v1/users",
    Method:        "POST",
    TransactionID: "txn-12345",  // Optional, auto-generate jika kosong
    TraceID:       "trace-67890", // Optional
    Body:          `{"user_id": "123"}`,
    Message:       "Request started",
    Level:         "INFO",
}

// Start logging - setup context dan log START event
ctx := appLogger.Start(context.Background(), config)

// ... do processing ...

// Stop logging - execution time otomatis dihitung
appLogger.Stop(ctx, "SUCCESS", "Request completed", `{"status": "created"}`)
```

### 3. Otomatis Extract dari HTTP Request

```go
import (
    "net/http"
    "github.com/funxdofficial/golang-module-syslog/logger"
)

// Method dan Endpoint otomatis di-extract dari HTTP request
req, _ := http.NewRequest("POST", "/api/v1/users", nil)

config := logger.StartConfig{
    ServiceName: "user-service",
    // Method (POST) dan Endpoint (/api/v1/users) otomatis dari req
    Body:    `{"user_id": "789"}`,
}

ctx := appLogger.StartFromRequest(req, config)
// ... processing ...
appLogger.Stop(ctx, "SUCCESS", "Request completed", `{"status": "success"}`)
```

### 4. Menggunakan Built-in Middleware (Paling Mudah)

```go
import (
    "net/http"
    "github.com/funxdofficial/golang-module-syslog/logger"
)

var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile:    "app.log",
        Type:       logger.LogTypeAll, // Console + File
        BufferSize: 1000,              // Default buffer size (optional)
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

func handler(w http.ResponseWriter, r *http.Request) {
    // Context sudah ada method, endpoint, dan UUID dari middleware
    appLogger.InfoCtx(r.Context(), "Processing request")
    w.WriteHeader(http.StatusOK)
    w.Write([]byte(`{"message": "success"}`))
}

func main() {
    defer appLogger.Close()
    mux := http.NewServeMux()
    mux.HandleFunc("/", handler)

    // Gunakan built-in middleware - otomatis handle START/STOP
    middlewareConfig := logger.MiddlewareConfig{
        ServiceName: "http-service",
        SkipPaths:   []string{"/health"}, // Skip health check
    }

    // Error start (mis. port sudah dipakai) dicatat; tanpa ini program keluar diam-diam.
    if err := http.ListenAndServe(":8080", appLogger.StandardHTTPMiddleware(middlewareConfig)(mux)); err != nil {
        appLogger.Error("server stopped: %v", err)
    }
}
```

## Format Log

### Format Dasar (tanpa mandatory fields):
```
[timestamp] [level] [uuid] [hostname@ip] [file:line:function] message
```

### Format dengan Mandatory Fields:
```
[timestamp] | [level] | [flag] | Service: service-name | [METHOD] /endpoint | TxnID: xxx | TraceID: xxx | Duration: x.xxxms | IP: xxx | Body: {...} | → message
```

**Contoh Output:**
```
[2025-12-30 10:46:03.663] | [INFO] | [START] | Service: user-service | [POST] /api/v1/users | TxnID: txn-12345 | TraceID: trace-67890 | IP: 10.233.98.142 | Body: {"user_id": "123"} | → Request started
[2025-12-30 10:46:03.764] | [SUCCESS] | [STOP] | Service: user-service | [POST] /api/v1/users | TxnID: txn-12345 | TraceID: trace-67890 | Duration: 101.204ms | IP: 10.233.98.142 | Body: {"status": "created"} | → Request completed
```

## Konfigurasi Logger

### LoggerConfig Options:

```go
config := &logger.LoggerConfig{
    ServiceName: "my-service",     // Optional: dipakai sebagai default nama service di Start() / mandatory logs
    LogFile:     "app.log",         // Path ke file log (required jika Type = "file" atau "all")
    Type:        logger.LogTypeAll, // Type: "console", "file", atau "all"
    BufferSize:  1000,              // Buffer size untuk async logging channel (default: 1000, optional)
    MinLevel:    "INFO",            // Optional: buang log di bawah level ini (kosong = cetak semua)
}
```

**Type Options:**
- **`logger.LogTypeConsole`** atau **`"console"`** - Hanya console (dengan warna), tidak ditulis ke file
- **`logger.LogTypeFile`** atau **`"file"`** - Hanya file (tanpa warna, plain text), tidak ditampilkan di console
- **`logger.LogTypeAll`** atau **`"all"`** - Console + File (console dengan warna, file tanpa warna) - **Recommended**

**Field Options:**
- **`ServiceName`** (string, optional) - Default nama service untuk `Start()` / `LogStart` ketika `StartConfig.ServiceName` kosong. Bisa juga diisi manual lewat `WithServiceName` / `StartConfig`.
- **`LogFile`** (string, optional) - Path ke file log. Required jika `Type = "file"` atau `"all"`
- **`Type`** (LogType, required) - Type logging: `"console"`, `"file"`, atau `"all"`
- **`BufferSize`** (int, optional) - Buffer size untuk async logging channel. Default: `1000`. Mengatur kapasitas antrean; bila penuh, pesan baru dibuang dan jumlahnya dilaporkan ke stderr dalam satu baris (`dropped N messages`).
- **`MinLevel`** (string, optional) - Level terendah yang dicetak. Urutan: `TRACE < DEBUG < INFO < SUCCESS < WARNING < ERROR < FATAL`. Tidak peka huruf besar/kecil. Kosong = semua level dicetak. Nilai tak dikenal membuat `StartLogger` mengembalikan error. Level custom (di luar daftar) selalu dicetak.
- **`MaskJSONKeys`** (map[string]string, optional) - Nama key JSON → aturan `"depan,belakang"` untuk me-mask body HTTP mentah dan `MaskJSON`. Lihat [Masking Data Sensitif](#masking-data-sensitif).

**Format output:**
- Setiap entri log selalu satu baris dan UTF-8 valid (mencegah log injection): `\n` dan `\r` di dalam pesan/body ditulis sebagai teks `\n` dan `\r`, karakter kontrol lain (ESC, backspace, kontrol C1, karakter pembalik arah teks seperti U+202E) sebagai `\xNN` atau `\uNNNN`, dan byte yang bukan UTF-8 (mis. body biner) dibuang. Tab dibiarkan.
- `|` di dalam nilai (pesan, body, ID, path, nama service) ditulis sebagai `\|`, supaya input tidak bisa menambah field palsu bagi parser yang memisah baris dengan `" | "`. Parser cukup mengganti `\|` kembali menjadi `|` setelah memisah field.
- Body request/response yang dicatat dibatasi 4 KB, lebihnya diganti penanda `...(truncated)`. Handler tetap menerima body utuh.
- Label lokasi pemanggil di console dan file sama: `Function: file.go:line:func`.
- Pesan diformat dan timestamp diambil saat method log dipanggil (bukan saat worker menulis), jadi map/slice yang diubah setelah logging aman dan jam log akurat walau antrean menumpuk.
- File log dibuat dengan permission `0640` (tidak bisa dibaca user lain). Error tulis file (mis. disk penuh) dilaporkan ke stderr sekali per jenis error, plus satu baris saat pulih.
- Output console dan file di-buffer dan ditulis setiap kali antrean kosong (satu syscall untuk banyak baris saat ramai, tetap langsung terlihat saat sepi). Panggil `Close()` sebelum proses berhenti; baris yang masih di antrean atau buffer hilang bila proses crash.
- `Duration` hanya ada di event STOP / log dengan start time (bukan START), presisi mikrodetik dalam satuan ms, mis. `Duration: 0.412ms`.
- Level di `Start`/`Stop`/`LogWithBody` tidak peka huruf besar/kecil: `"error"` diperlakukan sama dengan `"ERROR"` (filter, warna, stderr).

**Contoh:**
```go
// Console saja (default buffer size: 1000)
config := &logger.LoggerConfig{
    Type: logger.LogTypeConsole, // atau "console"
}

// File saja dengan custom buffer size
config := &logger.LoggerConfig{
    LogFile:    "app.log",
    Type:       logger.LogTypeFile, // atau "file"
    BufferSize: 5000,                // Custom buffer size untuk high-traffic
}

// Console + File (Recommended) dengan custom buffer size
config := &logger.LoggerConfig{
    LogFile:    "app.log",
    Type:       logger.LogTypeAll, // atau "all"
    BufferSize: 2000,              // Custom buffer size
}
```

**Tips Buffer Size:**
- **Default (1000)**: Cocok untuk sebagian besar aplikasi
- **5000-10000**: Untuk aplikasi dengan traffic tinggi atau banyak concurrent requests
- **< 100**: Tidak disarankan, bisa menyebabkan log di-drop jika channel penuh

### Backward Compatibility:

```go
// Cara lama masih bisa digunakan
appLogger, err := logger.NewLoggerSimple("app.log") // Console + File
appLogger, err := logger.NewLoggerSimple("")        // Console only
```

## API Reference

### Logger Instance Creation

- `StartLogger(config *LoggerConfig) (*Logger, error)` - Membuat logger dengan config
- `NewLoggerSimple(logFile string) (*Logger, error)` - Membuat logger sederhana (backward compatible)

### Basic Logging Methods

#### Tanpa Context (generate UUID baru setiap kali)
- `Error(message string, args ...interface{})` - Log error
- `Warning(message string, args ...interface{})` - Log warning
- `Success(message string, args ...interface{})` - Log success
- `Info(message string, args ...interface{})` - Log info

#### Formatted Methods (tanpa context)
- `Errorf(format string, args ...interface{})` - Log formatted error
- `Warningf(format string, args ...interface{})` - Log formatted warning
- `Successf(format string, args ...interface{})` - Log formatted success
- `Infof(format string, args ...interface{})` - Log formatted info

#### Context Methods (dengan context)
- `ErrorCtx(ctx context.Context, message string, args ...interface{})` - Log error dengan context
- `WarningCtx(ctx context.Context, message string, args ...interface{})` - Log warning dengan context
- `SuccessCtx(ctx context.Context, message string, args ...interface{})` - Log success dengan context
- `InfoCtx(ctx context.Context, message string, args ...interface{})` - Log info dengan context

#### Formatted Context Methods
- `ErrorfCtx(ctx context.Context, format string, args ...interface{})` - Log formatted error dengan context
- `WarningfCtx(ctx context.Context, format string, args ...interface{})` - Log formatted warning dengan context
- `SuccessfCtx(ctx context.Context, format string, args ...interface{})` - Log formatted success dengan context
- `InfofCtx(ctx context.Context, format string, args ...interface{})` - Log formatted info dengan context

#### Level tambahan: Trace, Debug, Fatal
Tanpa / dengan context / formatted (`Trace`, `Tracef`, `TraceCtx`, `TracefCtx`, dan setara untuk `Debug`, `Fatal`). **`Fatal` tidak memanggil `os.Exit`** — hanya menulis level `FATAL` (merah tua di konsol); hentikan proses dari aplikasi jika perlu.

### Mandatory Fields Methods

- `Start(ctx context.Context, config StartConfig) context.Context` - Setup context dan log START event
- `StartFromRequest(r *http.Request, config StartConfig) context.Context` - Otomatis extract method/routing dari HTTP request dan log START. Context hasil diturunkan dari `r.Context()` (pembatalan & nilai middleware lain ikut). Body request **tidak** dicatat kecuali `StartConfig.LogRequestBody: true` (request sering berisi password / token).
- `Reopen() error` - Buka ulang file log di path yang sama setelah rotasi (mis. `logrotate` mode `create`). Panggil dari handler `SIGHUP`:

  ```go
  hup := make(chan os.Signal, 1)
  signal.Notify(hup, syscall.SIGHUP)
  go func() {
      for range hup {
          if err := appLogger.Reopen(); err != nil {
              fmt.Fprintln(os.Stderr, err)
          }
      }
  }()
  ```

  Tanpa `Reopen`, pakai `copytruncate` di konfigurasi logrotate.
- `StartFromHTTPRequestInfo(reqInfo HTTPRequestInfo, config StartConfig) context.Context` - Otomatis extract dari interface HTTPRequestInfo (untuk multi-framework). `reqInfo.Body()` hanya dicatat bila `StartConfig.LogRequestBody: true`, maks 4 KB (sama dengan `StartFromRequest`).
- `Stop(ctx context.Context, level string, message string, body string)` - Log STOP event (execution time otomatis dihitung)
- `LogStart(ctx context.Context, level string, message string, body string)` - Log START event
- `LogStop(ctx context.Context, level string, message string, body string)` - Log STOP event
- `LogWithBody(ctx context.Context, level string, message string, body string)` - Log dengan body
- `LogWithMandatoryFields(ctx context.Context, level string, flag LogFlag, message string, body string)` - Satu entri lengkap mandatory fields (`Flag` boleh `""`; untuk START/STOP gunakan `LogStart` / `LogStop`)

### Middleware Methods

- `StandardHTTPMiddleware(config MiddlewareConfig) func(http.Handler) http.Handler` - Built-in middleware untuk standard HTTP (`MiddlewareConfig`: `ServiceName`, `SkipPaths`, `StartLevel`, `StopLevelFn`, `LogResponseBody`). Response body **tidak** dicatat kecuali `LogResponseBody: true` (response sering berisi token / data pribadi). Handler yang panic tetap dicatat STOP dengan level `ERROR`, lalu panic diteruskan; `panic(http.ErrAbortHandler)` (mis. `ReverseProxy` saat client putus) dicatat sebagai `WARNING` "Request aborted".
- `LevelFromStatusCode(status int) string` - Aturan status HTTP → level yang dipakai middleware (1xx `DEBUG`, 2xx `SUCCESS`, 3xx `INFO`, 4xx `WARNING`, 5xx `ERROR`). Pakai juga di middleware Gin/Echo/Fiber supaya aturannya sama.

### Helper Functions

#### Context Helpers
- `WithUUID(ctx context.Context, uuid string) context.Context` - Menambahkan UUID ke context
- `WithNewUUID(ctx context.Context) context.Context` - Generate UUID baru dan tambahkan ke context
- `WithServiceName(ctx context.Context, serviceName string) context.Context` - Menambahkan service name ke context
- `WithEndpoint(ctx context.Context, endpoint string) context.Context` - Menambahkan endpoint ke context
- `WithMethod(ctx context.Context, method string) context.Context` - Menambahkan HTTP method ke context
- `WithTraceID(ctx context.Context, traceID string) context.Context` - Menambahkan trace ID ke context
- `WithTransactionID(ctx context.Context, transactionID string) context.Context` - Menambahkan transaction ID ke context
- `WithStartTime(ctx context.Context, startTime time.Time) context.Context` - Menambahkan start time untuk tracking execution time. Isi dengan `time.Now()` (bukan `TimestampWIB()`): `.In(loc)` membuang jam monotonik, sehingga durasi bisa meleset/minus saat jam server dikoreksi NTP.
- `WithHTTPRequest(ctx context.Context, r *http.Request) context.Context` - Otomatis extract method dan endpoint dari HTTP request

## StartConfig Fields

- `ServiceName` - Nama service (optional jika `LoggerConfig.ServiceName` sudah di-set, atau diisi kemudian via context)
- `Endpoint` - Route/endpoint (required, atau otomatis dari HTTP request)
- `Method` - HTTP method: GET, POST, PUT, DELETE, dll (required, atau otomatis dari HTTP request)
- `TransactionID` - Optional, auto-generate UUID v7 jika kosong
- `TraceID` - Optional
- `Body` - Optional, request/response body
- `LogRequestBody` - Optional, default `false`. Catat body request (maks 4 KB) di `StartFromRequest` / `StartFromHTTPRequestInfo` bila `Body` kosong. Default mati karena request sering berisi password / token.
- `Message` - Optional, default: "Request started"
- `Level` - Optional, default: "INFO"

## Masking Data Sensitif

Tandai field struct dengan tag `sysmask:"depan,belakang"`. Saat struct itu dikirim sebagai argumen log, nilainya otomatis di-mask: `depan` karakter pertama dan `belakang` karakter terakhir tetap terlihat, sisanya `*`.

```go
type User struct {
    Name  string
    Phone string  `sysmask:"2,2"` // "081234567889"     -> "08********89"
    NIK   string  `sysmask:"4,0"` // "3171234567890001" -> "3171************"
    Email *string `sysmask:"1,4"` // "budi@example.com" -> "b***********.com"
}

appLogger.Infof("user=%+v", u)       // juga &u, []User, map[string]User, struct bersarang
appLogger.InfofCtx(ctx, "user=%v", u)
```

Aturan:
- Dihitung per karakter (rune), aman untuk teks non-ASCII.
- Nilai yang tidak lebih panjang dari `depan+belakang` di-mask penuh (mis. `"2,2"` pada `"1234"` → `****`).
- Tag rusak (mis. `sysmask:"x"`) → mask penuh.
- Berlaku untuk field `string`, tipe turunan string, dan `*string`. Field bertag dengan tipe lain (mis. `int`) diganti zero value (disembunyikan penuh) — pakai `string` bila ingin mask sebagian.
- Ikut menelusuri struct bersarang, pointer, slice, array, nilai map, dan field `interface{}`.
- Data asli tidak diubah; yang di-mask adalah salinan untuk log.

Batasan:
- Field huruf kecil yang **bertag** ikut di-mask, begitu juga isi struct embedded (`struct{ contact }` maupun `struct{ *contact }`). Field huruf kecil **tanpa** tag tidak ditelusuri: tag di dalam struct yang dipegang field seperti itu (mis. `detail contact`) tidak di-mask — beri field tersebut huruf besar. Memberi tag pada field bertipe struct menyembunyikan seluruh isinya, bukan me-mask field di dalamnya.
- Data melingkar aman: pointer melingkar (`n.Next = n`) tetap melingkar di salinan yang sudah di-mask; map/slice yang berisi dirinya sendiri dikosongkan di titik siklusnya. Data bersarang dalam (linked list panjang, JSON hasil `json.Unmarshal`) tidak dipotong.
- Kunci map tidak di-mask (mengubahnya bisa menggabungkan entri); jangan pakai struct berisi data sensitif sebagai kunci map.
- Otomatis hanya saat **struct** dikirim ke logger. String yang sudah jadi (mis. hasil `json.Marshal(u)`) tidak di-mask otomatis — pakai `logger.Mask` atau `MaskJSON` di bawah.

### Body JSON dari struct: `logger.Mask`

`logger.Mask(v)` mengembalikan salinan `v` yang sudah di-mask, cocok untuk dijadikan body JSON:

```go
var req CreateUserRequest // Phone string `json:"phone" sysmask:"2,2"`
_ = json.NewDecoder(r.Body).Decode(&req)

body, _ := json.Marshal(logger.Mask(req)) // {"phone":"08********89", ...}
ctx := appLogger.Start(r.Context(), logger.StartConfig{Body: string(body)})
```

### Body HTTP mentah: `MaskJSONKeys`

Body yang ditangkap logger sendiri (`StartConfig.LogRequestBody`, `MiddlewareConfig.LogResponseBody`) belum punya struct, jadi di-mask berdasarkan **nama key** JSON:

```go
appLogger, _ := logger.StartLogger(&logger.LoggerConfig{
    MaskJSONKeys: map[string]string{"phone": "2,2", "password": "0,0", "card_number": "0,4"},
})
// {"user":{"Phone":"081234567889"}} -> {"user":{"Phone":"08********89"}}

masked := appLogger.MaskJSON(rawBody) // untuk string JSON milikmu sendiri
```

- Key dicocokkan tanpa beda huruf besar/kecil, di level mana pun (termasuk di dalam array).
- String dan angka di-mask sesuai aturan; object/array/bool di key itu diganti `"****"`; `null` dibiarkan.
- Body di-mask selagi JSON masih utuh, **baru** dipotong ke 4 KB. Karena itu, bila `MaskJSONKeys` diisi, body ditangkap sampai 64 KB per request.
- Body yang bukan JSON utuh (form, teks, JSON > 64 KB) **disembunyikan seluruhnya** bila memuat salah satu nama key; bila tidak, dicatat apa adanya.
- Hasilnya JSON ringkas dengan key terurut abjad (urutan asli tidak dipertahankan).
- Body yang kamu isi sendiri di `StartConfig.Body` / `Stop` tidak di-mask otomatis: lewatkan dulu ke `MaskJSON` atau pakai `logger.Mask`.

## Tracing Jaeger/OTel (`libs`)

Modul `libs` (go.mod sendiri, jadi `logger` tetap tanpa dependensi OTel) menggabungkan logger ini
dengan [golang-module-jaeger](https://github.com/funxdofficial/golang-module-jaeger): setiap log
ditulis ke console/file dan, bila `ctx` membawa span, juga menjadi event di span itu.

```go
import (
    jaegercfg "github.com/funxdofficial/golang-module-jaeger/config"
    "github.com/funxdofficial/golang-module-jaeger/tracing"
    "github.com/funxdofficial/golang-module-syslog/libs"
    "github.com/funxdofficial/golang-module-syslog/logger"
)

err := libs.Init(libs.Config{
    ServiceName: "param-service", // dipakai logger dan tracer
    Logger:      logger.LoggerConfig{LogFile: "app.log"},
    Tracing:     jaegercfg.Config{Endpoint: "http://localhost:4318"},
})
defer libs.Shutdown(context.Background())

op := libs.GetTracing().Operation(ctx,
    tracing.NewInteractionName("Clients ParamFactory Refresh"),
    tracing.NewInteractionTypeType("grpc"))
defer op.Finish()
ctx = op.Context() // teruskan ctx ini ke layer berikutnya

op.Info("Request", "refresh dimulai")              // console/.log + event di span
libs.GetTracing().ErrorCtx(ctx, "gagal: %v", err)  // span aktif diambil dari ctx
```

- `Logger` dan `Tracing` adalah config asli kedua modul, jadi semua field-nya bisa dipakai. `ServiceName` di sub-config
  menang atas yang di level atas. Endpoint `http://` otomatis `Insecure`; `https://` memakai TLS.
  Untuk produksi isi `Tracing.SampleRatio` (kosong = semua request di-trace).
- Hasil `Operation` wajib disimpan dan di-`Finish`; span yang tidak di-`Finish` tidak terkirim ke Jaeger.
  Untuk log tanpa membuka span baru pakai `TraceCtx`/`DebugCtx`/`InfoCtx`/`SuccessCtx`/`WarningCtx`/`ErrorCtx`/`FatalCtx`.
- Baris log memuat `TraceID` yang sama dengan trace di Jaeger. Tanpa span di `ctx`, log tetap ditulis tanpa `TraceID`.
- `MinLevel` berlaku untuk keduanya: level yang difilter juga tidak menjadi event di span.
- Span hanya punya empat level: `TRACE`→Debug, `SUCCESS`→Info, `FATAL`→Error. `Error` menandai span sebagai ERROR.
- Struct bertag `sysmask` di-mask sebelum dikirim ke log maupun span.
- Semua log dalam satu `Operation` (dan child-nya lewat `op.Context()`) memakai `TxnID` yang sama; UUID di `ctx` yang sudah ada tetap dipakai.
- `libs.GetLogger()` mengembalikan `*logger.Logger` untuk `Start`/`Stop`, middleware, dan masking.

Tanpa `libs`, hubungkan sendiri lewat `LoggerConfig.TraceIDFromContext` (pengambil trace ID dari `ctx`),
`Logger.LogDepth` (log dari wrapper dengan caller yang benar), `Logger.Enabled`, dan `logger.Format`.

## Warna Output

Di konsol (ANSI): timestamp magenta, token **`[LEVEL]`** sesuai tabel di bawah, `[START]`/`[STOP]` kuning, lokasi pemanggil (`Function:`) cyan, metadata lain putih terang, dan pesan SUCCESS hijau. Level **ERROR** dan **FATAL** ditulis ke **stderr**; lainnya ke **stdout**.

| Level | Warna (konsol) |
|-------|----------------|
| **TRACE** | Hijau |
| **DEBUG** | Biru |
| **INFO** | Biru |
| **SUCCESS** | Hijau |
| **WARNING** | Orange (ANSI 256-color; di terminal 16-warna bisa tampil mendekati) |
| **ERROR** | Merah |
| **FATAL** | Merah tua (ANSI 256-color) |

**Note:** File log selalu **plain text** tanpa kode warna.

## Asynchronous Logging

Logger menggunakan **asynchronous logging** dengan goroutine dan buffered channel untuk performa optimal:

### Keuntungan:
- **Non-blocking**: Semua method logging (`Error()`, `Warning()`, `Success()`, `Info()`, dll) langsung return tanpa menunggu I/O selesai
- **High Performance**: Operasi I/O (console/file) dilakukan di background, tidak menghambat eksekusi kode utama
- **Thread-Safe**: Aman digunakan dari multiple goroutines secara bersamaan
- **Buffered Channel**: Channel dengan kapasitas configurable (default: 1000) untuk menampung log messages. Bisa di-set melalui `LoggerConfig.BufferSize`
- **Graceful Shutdown**: `Close()` menandai shutdown (enqueue baru ditolak), men-signal worker, menunggu worker selesai, lalu **mengosongkan sisa buffer channel** sebelum menutup file

### Cara Kerja:
1. Saat memanggil method logging (misalnya `log.Success("message")`):
   - Caller info (file, line, function) di-capture saat pemanggilan
   - Log message dibuat dan dikirim ke buffered channel (**non-blocking**: jika antrean penuh, pesan dibuang dan hanya dihitung; worker melaporkan `dropped N messages` ke stderr dalam satu baris)
   - Method langsung return, tidak menunggu log ditulis

2. Worker goroutine (background):
   - Membaca log messages dari channel
   - Memformat dan menulis ke console/file
   - Menangani shutdown dengan flush semua log yang tersisa

### Contoh:
```go
// Semua method ini non-blocking dan langsung return
appLogger.Success("Aplikasi berhasil dimulai")
appLogger.Info("Sistem logging telah diinisialisasi")
appLogger.Warning("Peringatan")
appLogger.Error("Error terjadi")

// Logging tidak menghambat eksekusi kode berikutnya
doSomethingImportant() // Akan langsung dieksekusi, tidak menunggu log selesai
```

### Important Notes:
- **Selalu panggil `defer logger.Close()`** untuk memastikan semua log yang sudah di-queue ter-flush sebelum aplikasi exit
- Setelah shutdown dimulai, **pemanggilan log baru tidak lagi masuk antrean** (enqueue ditolak; tidak ada blocking tunggu I/O)
- Jika channel penuh, log dibuang dan jumlahnya dilaporkan ke stderr dalam satu baris (`dropped N messages`), bukan satu baris per pesan
- Caller info (file, line, function) di-capture saat pemanggilan method, bukan di worker goroutine, sehingga selalu akurat
- **Buffer Size**: Default adalah 1000. Untuk aplikasi dengan traffic tinggi, bisa di-set lebih besar melalui `LoggerConfig.BufferSize` (misalnya 5000 atau 10000)

## Contoh Penggunaan Lengkap

### 1. Standard HTTP dengan Built-in Middleware (Recommended)

```go
package main

import (
    "net/http"
    "github.com/funxdofficial/golang-module-syslog/logger"
)

var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile:    "app.log",
        Type:       logger.LogTypeAll, // Console + File
        BufferSize: 1000,              // Default buffer size (optional)
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

func handler(w http.ResponseWriter, r *http.Request) {
    // Context sudah ada method, endpoint, dan UUID dari middleware
    appLogger.InfoCtx(r.Context(), "Processing request")
    w.WriteHeader(http.StatusOK)
    w.Write([]byte(`{"message": "success"}`))
}

func main() {
    defer appLogger.Close()
    mux := http.NewServeMux()
    mux.HandleFunc("/", handler)

    // Built-in middleware otomatis handle START/STOP logging
    middlewareConfig := logger.MiddlewareConfig{
        ServiceName: "http-service",
        SkipPaths:   []string{"/health"}, // Skip health check
    }

    // Error start (mis. port sudah dipakai) dicatat; tanpa ini program keluar diam-diam.
    if err := http.ListenAndServe(":8080", appLogger.StandardHTTPMiddleware(middlewareConfig)(mux)); err != nil {
        appLogger.Error("server stopped: %v", err)
    }
}
```

### 2. Gin Framework

```go
package main

import (
    "context"
    "github.com/funxdofficial/golang-module-syslog/logger"
    "github.com/gin-gonic/gin"
)

var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile:    "app.log",
        Type:       logger.LogTypeAll, // Console + File
        BufferSize: 1000,              // Default buffer size (optional)
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

// GinRequestInfo implements HTTPRequestInfo for Gin
type GinRequestInfo struct {
    c *gin.Context
}

func (r *GinRequestInfo) Method() string {
    return r.c.Request.Method
}

func (r *GinRequestInfo) Path() string {
    return r.c.Request.URL.Path
}

func (r *GinRequestInfo) Body() string { return "" }
func (r *GinRequestInfo) Context() context.Context { return r.c.Request.Context() }

func GinMiddleware() gin.HandlerFunc {
    return func(c *gin.Context) {
        reqInfo := &GinRequestInfo{c: c}
        config := logger.StartConfig{ServiceName: "gin-service"}
        ctx := appLogger.StartFromHTTPRequestInfo(reqInfo, config)
        c.Request = c.Request.WithContext(ctx)
        c.Next()
        
        level := logger.LevelFromStatusCode(c.Writer.Status())
        appLogger.Stop(ctx, level, "Request completed", "")
    }
}

func main() {
    defer appLogger.Close()

    // Recovery di dalam middleware logger supaya handler yang panic tetap dicatat STOP (ERROR 500)
    r := gin.New()
    r.Use(GinMiddleware(), gin.Recovery())
    r.GET("/users", func(c *gin.Context) {
        appLogger.InfoCtx(c.Request.Context(), "Getting users")
        c.JSON(200, gin.H{"users": []string{"user1"}})
    })
    // Error start (mis. port sudah dipakai) dicatat; tanpa ini program keluar diam-diam.
    if err := r.Run(":8080"); err != nil {
        appLogger.Error("server stopped: %v", err)
    }
}
```

### 3. Echo Framework

```go
package main

import (
    "context"
    "github.com/funxdofficial/golang-module-syslog/logger"
    "github.com/labstack/echo/v4"
)

var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile:    "app.log",
        Type:       logger.LogTypeAll, // Console + File
        BufferSize: 1000,              // Default buffer size (optional)
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

// EchoRequestInfo implements HTTPRequestInfo for Echo
type EchoRequestInfo struct {
    c echo.Context
}

func (r *EchoRequestInfo) Method() string { return r.c.Request().Method }
func (r *EchoRequestInfo) Path() string { return r.c.Request().URL.Path }
func (r *EchoRequestInfo) Body() string { return "" }
func (r *EchoRequestInfo) Context() context.Context { return r.c.Request().Context() }

func EchoMiddleware() echo.MiddlewareFunc {
    return func(next echo.HandlerFunc) echo.HandlerFunc {
        return func(c echo.Context) error {
            reqInfo := &EchoRequestInfo{c: c}
            config := logger.StartConfig{ServiceName: "echo-service"}
            ctx := appLogger.StartFromHTTPRequestInfo(reqInfo, config)
            c.SetRequest(c.Request().WithContext(ctx))
            
            err := next(c)
            if err != nil {
                c.Error(err) // status error Echo baru ditulis di sini; tanpa ini 404/500 terbaca 200
            }

            level := logger.LevelFromStatusCode(c.Response().Status)
            appLogger.Stop(ctx, level, "Request completed", "")
            return nil
        }
    }
}

func main() {
    defer appLogger.Close()

    // Recover di dalam middleware logger supaya handler yang panic tetap dicatat STOP (ERROR 500)
    e := echo.New()
    e.Use(EchoMiddleware(), middleware.Recover()) // import "github.com/labstack/echo/v4/middleware"
    e.GET("/users", func(c echo.Context) error {
        appLogger.InfoCtx(c.Request().Context(), "Getting users")
        return c.JSON(200, map[string]interface{}{"users": []string{"user1"}})
    })
    // Error start (mis. port sudah dipakai) dicatat; tanpa ini program keluar diam-diam.
    if err := e.Start(":8080"); err != nil {
        appLogger.Error("server stopped: %v", err)
    }
}
```

### 4. Framework Lain (Custom Implementation)

Logger menggunakan interface `HTTPRequestInfo` untuk membuat logger bisa bekerja dengan berbagai web framework. Implementasikan interface ini untuk framework yang berbeda:

```go
type HTTPRequestInfo interface {
    Method() string      // HTTP method (GET, POST, dll)
    Path() string        // Request path/endpoint
    Body() string        // Request body; hanya dipakai bila StartConfig.LogRequestBody = true (maks 4 KB)
    Context() context.Context  // Get context
}
```

**Contoh untuk Fiber Framework:**

```go
package main

import (
    "context"
    "github.com/funxdofficial/golang-module-syslog/logger"
    "github.com/gofiber/fiber/v2"
    "github.com/gofiber/fiber/v2/middleware/recover"
)

var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile:    "app.log",
        Type:       logger.LogTypeAll, // Console + File
        BufferSize: 1000,              // Default buffer size (optional)
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

type FiberRequestInfo struct {
    c *fiber.Ctx
}

func (r *FiberRequestInfo) Method() string {
    return r.c.Method()
}

func (r *FiberRequestInfo) Path() string {
    return r.c.Path()
}

func (r *FiberRequestInfo) Body() string {
    return string(r.c.Body())
}

func (r *FiberRequestInfo) Context() context.Context {
    return r.c.UserContext()
}

func FiberMiddleware() fiber.Handler {
    return func(c *fiber.Ctx) error {
        reqInfo := &FiberRequestInfo{c: c}
        config := logger.StartConfig{ServiceName: "fiber-service"}
        ctx := appLogger.StartFromHTTPRequestInfo(reqInfo, config)
        c.SetUserContext(ctx)
        
        // Di Fiber status error baru ditulis ErrorHandler setelah middleware selesai;
        // panggil di sini supaya 404/500 tidak terbaca sebagai 200.
        if err := c.Next(); err != nil {
            if hErr := c.App().Config().ErrorHandler(c, err); hErr != nil {
                _ = c.SendStatus(fiber.StatusInternalServerError)
            }
        }

        level := logger.LevelFromStatusCode(c.Response().StatusCode())
        appLogger.Stop(ctx, level, "Request completed", "")
        return nil
    }
}

func main() {
    defer appLogger.Close()
    
    app := fiber.New()
    // recover di DALAM middleware logger: panic jadi error 500, sehingga STOP tetap tercatat
    app.Use(FiberMiddleware(), recover.New())
    app.Get("/users", func(c *fiber.Ctx) error {
        appLogger.InfoCtx(c.UserContext(), "Getting users")
        return c.JSON(fiber.Map{"users": []string{"user1"}})
    })
    // Error start (mis. port sudah dipakai) dicatat; tanpa ini program keluar diam-diam.
    if err := app.Listen(":8080"); err != nil {
        appLogger.Error("server stopped: %v", err)
    }
}
```

**Cara Menggunakan untuk Framework Lain:**

```go
// 1. Implementasikan HTTPRequestInfo interface
reqInfo := &YourFrameworkRequestInfo{...}

// 2. Gunakan StartFromHTTPRequestInfo
config := logger.StartConfig{ServiceName: "your-service"}
ctx := appLogger.StartFromHTTPRequestInfo(reqInfo, config)

// 3. Process request
// ...

// 4. Stop logging
appLogger.Stop(ctx, "SUCCESS", "Request completed", "")
```

## Contoh Penggunaan Tambahan

### Manual Setup dengan Start() (tanpa middleware)

Jika tidak menggunakan middleware, Anda bisa setup manual:

```go
import (
    "context"
    "github.com/funxdofficial/golang-module-syslog/logger"
)

var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile:    "app.log",
        Type:       logger.LogTypeAll, // Console + File
        BufferSize: 1000,              // Default buffer size (optional)
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

func someFunction() {
    config := logger.StartConfig{
        ServiceName:   "user-service",
        Endpoint:      "/api/v1/users",
        Method:        "POST",
        TransactionID: "txn-12345",
        TraceID:       "trace-67890",
        Body:          `{"user_id": "123"}`,
        Message:       "Request started",
        Level:         "INFO",
    }

    ctx := appLogger.Start(context.Background(), config)
    // ... processing ...
    appLogger.Stop(ctx, "SUCCESS", "Request completed", `{"status": "created"}`)
}
```

### Minimal Config (menggunakan defaults)

```go
config := logger.StartConfig{
    ServiceName: "payment-service",
    Endpoint:    "/api/v1/payments",
    Method:      "GET",
    Body:        `{"user_id": "456"}`,
}

ctx := appLogger.Start(context.Background(), config)
// ... processing ...
appLogger.Stop(ctx, "SUCCESS", "", `{"status": "processed"}`)
```

## Mandatory Fields

Semua field berikut akan otomatis diisi dalam setiap log entry:

1. **Timestamp** - Format: `2006-01-02 15:04:05.000` (dengan milidetik)
2. **Log Level** - TRACE, DEBUG, INFO, SUCCESS, WARNING, ERROR, FATAL
3. **Transaction ID** - UUID v7 (auto-generate atau dari context/config)
4. **Service Name** - Dari config atau context
5. **Endpoint** - Dari config, context, atau HTTP request (otomatis)
6. **Method Type** - Dari config, context, atau HTTP request (otomatis)
7. **Execution Time** - Otomatis dihitung dari start time (untuk STOP event)
8. **Server IP** - Otomatis dari sistem
9. **Trace ID** - Dari config atau context
10. **Body** - Request/response body (optional)
11. **Flag** - START atau STOP (untuk Start/Stop methods)
12. **Message** - Pesan log

**Catatan:** Field yang tidak disediakan akan menggunakan nilai default atau di-generate otomatis.

## Penyesuaian fitur: menambah & mengurangi

Bagian ini menjelaskan cara **mengecilkan permukaan fitur** (lebih ringan / minim log) atau **memperluas perilaku** (integrasi, output tambahan) tanpa mengubah kontrak publik secara sembarangan.

### Mengurangi fitur (lebih ringan, lebih sedikit I/O)

| Kebutuhan | Cara di service / aplikasi pemanggil |
|-----------|--------------------------------------|
| Tanpa file di disk | Set `LoggerConfig.Type` ke `LogTypeConsole`. Jangan isi `LogFile`, atau hanya pakai mode console. |
| Hanya file, tanpa warna di terminal | `LogTypeFile` + `LogFile` wajib. |
| Kurangi beban memori channel | Turunkan `BufferSize` (default 1000). Ingat: channel lebih cepat penuh → lebih banyak pesan dibuang. Jumlah pesan yang dibuang dilaporkan ke stderr dalam satu baris (`dropped N messages`). |
| Skip route tertentu dari middleware | `MiddlewareConfig.SkipPaths` (path exact match dengan `r.URL.Path`). |
| Kurangi log span START/STOP | Jangan pasang middleware; atau log manual tanpa `LogStart`/`LogStop`. Atur `StartLevel` ke `TRACE`/`DEBUG` dan filter di agregator log jika perlu. |
| Tidak pakai field mandatory panjang | Pakai API sederhana: `Info`, `Error`, `Warning`, dll., bukan `Start`/`Stop`/`LogWithMandatoryFields`. |
| Hemat caller / UUID di output | Tetap pakai API yang sama; format baris tetap mengikuti implementasi modul. Untuk format minimal, pertimbangkan wrapper aplikasi yang hanya meneruskan subset ke backend lain. |

Setelah `Close()`, enqueue baru ditolak—pastikan `defer logger.Close()` di lifecycle aplikasi supaya tidak kehilangan log di akhir proses.

### Menambah fitur (perluasan perilaku)

| Jenis perluasan | Pendekatan yang disarankan |
|-----------------|---------------------------|
| Framework HTTP baru | Implementasikan `HTTPRequestInfo` lalu panggil `StartFromHTTPRequestInfo` / pola yang sama dengan contoh Gin–Echo di README. |
| Policy level / masking | Bungkus `*logger.Logger` di struct aplikasi Anda; delegasikan ke method asli setelah memfilter atau meredaksi field. |
| Output tambahan (Syslog, Kafka, dll.) | **Tidak ada plugin resmi.** Opsi: (1) baca file log yang ditulis modul ini dengan agen terpisah, (2) fork modul dan tambahkan penulisan di `writeLog` / worker, (3) wrapper yang menduplikasi pesan ke tujuan lain **setelah** Anda format string sendiri (duplikasi logic format). |
| Field / format log baru | Ubah kode di `logger/logger.go` (`buildStandardLogParts` / `plainLine` untuk log biasa, `formatMandatoryMessage` untuk START/STOP) dan pertahankan kompatibilitas semver (bump major jika format adalah kontrak bagi konsumen). |
| Korelasi dengan tracing eksternal | Masukkan ID lewat `context` (`WithTraceID`, `WithTransactionID`, dll.) dari instrumentation OpenTelemetry / lainnya di lapisan aplikasi. |

**Prinsip:** untuk penambahan yang menyentuh **format satu baris** atau **sink I/O**, sentuh titik tunggal di worker (`writeLog` / enqueue) agar konkurensi dan `Close()` tetap konsisten.

## Performance & Best Practices

### Asynchronous Logging
- Semua method logging adalah **non-blocking** dan langsung return
- Operasi I/O dilakukan di background worker goroutine
- Channel buffered dengan kapasitas 1000 untuk menampung log messages
- Jika channel penuh (sangat jarang), log akan di-drop dengan error message ke stderr

### Best Practices:
1. **Selalu panggil `defer logger.Close()`** untuk memastikan semua log ter-flush sebelum aplikasi exit
2. **Jangan membuat multiple logger instance** untuk aplikasi yang sama (gunakan singleton pattern)
3. **Gunakan context** untuk tracking request yang sama dengan UUID yang sama
4. **Gunakan middleware** untuk automatic START/STOP logging pada HTTP requests

### Contoh Pattern yang Disarankan:
```go
var appLogger *logger.Logger

func init() {
    config := &logger.LoggerConfig{
        LogFile: "app.log",
        Type:    logger.LogTypeAll,
    }
    var err error
    appLogger, err = logger.StartLogger(config)
    if err != nil {
        panic(err)
    }
}

func main() {
    defer appLogger.Close() // Penting!
    // ... rest of your code
}
```

## Menjalankan contoh

Contoh Gin/Echo/net/http ada di modul terpisah (`examples/go.mod`), jadi library ini tidak menarik Gin/Echo ke `go.mod` aplikasi pemakainya.

```bash
cd examples
go run -tags gin_example .    # Gin
go run -tags echo_example .   # Echo
go run -tags http_example .   # net/http
go run ./demo                 # demo semua API (menulis app.log)
```

Contoh `libs` (logger + tracing Jaeger) ada di modul `libs`:

```bash
cd libs
go run ./examples/demo                                        # hanya log, span tidak dikirim
JAEGER_ENDPOINT=http://localhost:4318 go run ./examples/demo  # kirim span ke Jaeger (OTLP HTTP)
```

## License

MIT
