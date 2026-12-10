package logger

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaskForJSONMarshal(t *testing.T) {
	type req struct {
		Name  string `json:"name"`
		Phone string `json:"phone" sysmask:"2,2"`
	}
	r := req{"Budi", "081234567889"}
	b, _ := json.Marshal(Mask(r))
	if string(b) != `{"name":"Budi","phone":"08********89"}` || r.Phone != "081234567889" {
		t.Errorf("got %s, original %q", b, r.Phone)
	}
	if Mask(42) != 42 || Mask(nil) != nil {
		t.Error("non-struct values must pass through")
	}
}

func TestMaskJSON(t *testing.T) {
	l := &Logger{maskJSONKeys: parseMaskJSONKeys(map[string]string{"phone": "2,2", "Password": "0,0", "card": "0,4"})}
	cases := []struct{ in, want string }{
		{`{"phone":"081234567889","name":"Budi"}`, `{"name":"Budi","phone":"08********89"}`},
		{`{"user":{"PHONE":"081234567889","tags":[{"password":"rahasia"}]}}`, `{"user":{"PHONE":"08********89","tags":[{"password":"*******"}]}}`},
		{`{"card":4111111111111111}`, `{"card":"************1111"}`}, // angka panjang tetap utuh sebelum di-mask
		{`{"phone":null,"password":{"a":1},"x":"<b>"}`, `{"password":"****","phone":null,"x":"<b>"}`},
		{`[{"phone":"081234567889"}]`, `[{"phone":"08********89"}]`},
		{`not json, no secret`, `not json, no secret`},
		{`phone=081234567889&x=1`, hiddenBody},
		{`{"phone":"081234567889"`, hiddenBody},  // JSON terpotong
		{`{"a":1} {"phone":"0812"}`, hiddenBody}, // ada data setelah JSON pertama
		{``, ``},
	}
	for _, c := range cases {
		if got := l.MaskJSON(c.in); got != c.want {
			t.Errorf("MaskJSON(%s)\n got %s\nwant %s", c.in, got, c.want)
		}
	}
	plain := &Logger{}
	if got := plain.MaskJSON(`{"phone":"081234567889"}`); got != `{"phone":"081234567889"}` {
		t.Errorf("without MaskJSONKeys body must be unchanged, got %s", got)
	}
}

// Body JSON lebih besar dari 4 KB: di-mask dulu selagi utuh, baru dipotong.
func TestHTTPBodiesMaskedBeforeTruncation(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{MaskJSONKeys: map[string]string{"phone": "2,2"}})
	big := `{"zpad":"` + strings.Repeat("x", maxLoggedBodyBytes*2) + `","phone":"081234567889"}`

	req := httptest.NewRequest("POST", "/in", strings.NewReader(big))
	l.StartFromRequest(req, StartConfig{LogRequestBody: true})
	if got, _ := io.ReadAll(req.Body); string(got) != big {
		t.Error("handler must still get the original request body")
	}

	h := l.StandardHTTPMiddleware(MiddlewareConfig{LogResponseBody: true})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"phone":"081234567889","zpad":"`+strings.Repeat("y", maxLoggedBodyBytes*2)+`"}`)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/out", nil))
	if !strings.Contains(rec.Body.String(), "081234567889") {
		t.Error("client must get the unmasked response")
	}

	out := read()
	if strings.Contains(out, "081234567889") {
		t.Fatalf("raw phone leaked into log:\n%.300s", out)
	}
	if strings.Count(out, "08********89") != 2 || strings.Count(out, "...(truncated)") != 2 {
		t.Errorf("want both bodies masked and truncated; masked=%d truncated=%d",
			strings.Count(out, "08********89"), strings.Count(out, "...(truncated)"))
	}
}

// Body di atas batas tangkap (64 KB) tidak bisa di-parse utuh: disembunyikan bila memuat key.
func TestHTTPBodyTooLargeToMaskIsHidden(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{MaskJSONKeys: map[string]string{"phone": "2,2"}})
	huge := `{"phone":"081234567889","pad":"` + strings.Repeat("z", maxMaskableBodyBytes) + `"}`
	l.StartFromHTTPRequestInfo(fakeReqInfo{huge}, StartConfig{LogRequestBody: true})
	out := read()
	if strings.Contains(out, "081234567889") || !strings.Contains(out, hiddenBody) {
		t.Errorf("oversized body not hidden:\n%.300s", out)
	}
}
