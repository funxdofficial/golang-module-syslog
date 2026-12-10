package logger

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"unsafe"
)

// Masking otomatis berdasarkan struct tag `sysmask:"depan,belakang"`.
//
//	type User struct {
//	    Phone string `sysmask:"2,2"` // "081234567889" -> "08********89"
//	}
//
// Berlaku untuk setiap argumen log (Infof, InfoCtx, dst.), termasuk struct bersarang, pointer,
// slice, array, map (nilai), dan field interface. Yang di-mask adalah salinan; data pemanggil
// tidak berubah. Field huruf kecil ikut di-mask bila bertag atau embedded (struct / *struct);
// field huruf kecil lain tidak ditelusuri.

const maskTag = "sysmask"

// maskPath: pointer/map/slice yang sudah atau sedang ditelusuri dalam satu argumen.
// Sedang ditelusuri lalu ketemu lagi = siklus (n.Next = n, m["self"] = m). Sudah selesai =
// hasilnya dipakai ulang, jadi node yang dirujuk berkali-kali (L dan R ke anak yang sama)
// diproses sekali, bukan 2^kedalaman kali. Node yang tidak berubah dan tidak berisi referensi
// lain tidak diingat: menelusurinya ulang murah, dan map tetap kecil untuk []*T besar.
type maskPath struct {
	seen map[maskKey]maskSeen
	refs int // jumlah pointer/map/slice yang sudah dimasuki
}

type maskSeen struct {
	val           reflect.Value // pointer: salinan (dibuat saat perlu); lainnya: hasil
	changed, done bool
}

type maskKey struct {
	ptr uintptr
	t   reflect.Type
	n   int // panjang slice: s dan s[:1] berbagi alamat tapi beda isi
}

// needsMaskCache: reflect.Type -> bool, apakah tipe ini (atau isinya) bisa punya field bertag.
var needsMaskCache sync.Map

// maskArgs mengembalikan argumen dengan struct bertag sudah di-mask. Slice asli tidak diubah
// (bisa milik pemanggil lewat args...); salinan dibuat hanya bila ada yang perlu di-mask.
func maskArgs(args []interface{}) []interface{} {
	var out []interface{}
	for i, a := range args {
		v := reflect.ValueOf(a)
		if !v.IsValid() || !needsMask(v.Type()) {
			continue
		}
		m, changed := maskValue(v, &maskPath{seen: map[maskKey]maskSeen{}})
		if !changed {
			continue
		}
		if out == nil {
			out = append([]interface{}(nil), args...)
		}
		out[i] = m.Interface()
	}
	if out == nil {
		return args
	}
	return out
}

// needsMask: true bila tipe bisa berisi field ber-tag sysmask. Hasil di-cache per tipe,
// jadi argumen biasa (string, int, error) hanya kena satu lookup.
func needsMask(t reflect.Type) bool {
	if v, ok := needsMaskCache.Load(t); ok {
		return v.(bool)
	}
	need := computeNeedsMask(t, map[reflect.Type]bool{})
	needsMaskCache.Store(t, need)
	return need
}

func computeNeedsMask(t reflect.Type, visiting map[reflect.Type]bool) bool {
	if v, ok := needsMaskCache.Load(t); ok {
		return v.(bool)
	}
	if visiting[t] { // tipe rekursif (mis. Node{Next *Node}): diputuskan oleh field lainnya
		return false
	}
	visiting[t] = true
	need := false
	switch t.Kind() {
	case reflect.Interface:
		need = true // isi baru diketahui saat runtime
	case reflect.Pointer, reflect.Slice, reflect.Array, reflect.Map:
		need = computeNeedsMask(t.Elem(), visiting)
	case reflect.Struct:
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			_, tagged := f.Tag.Lookup(maskTag)
			if tagged || (traversed(f) && computeNeedsMask(f.Type, visiting)) {
				need = true
				break
			}
		}
	}
	// Tidak di-cache di sini: di tengah siklus jawaban tipe dalam bisa belum final
	// (Node -> *Node -> Node "false" sementara). Hanya tipe teratas yang di-cache (needsMask).
	delete(visiting, t)
	return need
}

// maskValue mengembalikan v dengan field bertag sudah di-mask. Salinan hanya dibuat di jalur
// yang benar-benar berubah (changed=true); bila tidak ada yang berubah v dikembalikan apa adanya,
// jadi struct tanpa tag yang punya field interface/any tidak disalin tiap log.
func maskValue(v reflect.Value, path *maskPath) (masked reflect.Value, changed bool) {
	t := v.Type()
	if !needsMask(t) {
		return v, false
	}
	switch t.Kind() {
	case reflect.Pointer, reflect.Map, reflect.Slice:
		if v.IsNil() {
			return v, false
		}
		k := maskKey{ptr: v.Pointer(), t: t}
		if t.Kind() == reflect.Slice {
			k.n = v.Len()
		}
		if e, ok := path.seen[k]; ok {
			switch {
			case e.done && e.changed:
				return e.val, true
			case e.done:
				return v, false
			case t.Kind() != reflect.Pointer: // siklus map/slice: sembunyikan, lebih aman daripada bocor
				return reflect.Zero(t), true
			}
			if !e.val.IsValid() { // siklus pointer: salinan dibuat di sini, tanpa siklus tak ada alokasi
				e.val = reflect.New(t.Elem())
				path.seen[k] = e
			}
			return e.val, true // salinan menunjuk dirinya sendiri, jadi ikut melingkar
		}
		path.refs++
		refsBefore := path.refs
		path.seen[k] = maskSeen{}
		var m reflect.Value
		var ch bool
		if t.Kind() != reflect.Pointer {
			m, ch = maskElems(v, path)
		} else if em, ech := maskValue(v.Elem(), path); ech {
			m, ch = path.seen[k].val, true
			if !m.IsValid() {
				m = reflect.New(t.Elem())
			}
			m.Elem().Set(em)
		}
		if !ch && path.refs == refsBefore { // tanpa referensi di dalam: tak mungkin siklus/berbagi mahal
			delete(path.seen, k)
			return v, false
		}
		path.seen[k] = maskSeen{val: m, changed: ch, done: true}
		if !ch {
			return v, false
		}
		return m, true
	case reflect.Array:
		return maskElems(v, path)
	case reflect.Interface:
		if v.IsNil() {
			return v, false
		}
		m, ch := maskValue(v.Elem(), path)
		if !ch {
			return v, false
		}
		out := reflect.New(t).Elem()
		out.Set(m)
		return out, true
	case reflect.Struct:
		if !v.CanAddr() { // field huruf kecil hanya bisa dibaca lewat alamat (lihat field)
			c := reflect.New(t).Elem()
			c.Set(v)
			v = c
		}
		var out reflect.Value
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag, tagged := f.Tag.Lookup(maskTag)
			if !tagged && !(traversed(f) && needsMask(f.Type)) {
				continue
			}
			var m reflect.Value
			if tagged {
				m = maskTagged(field(v, i), tag)
			} else if mv, ch := maskValue(field(v, i), path); ch {
				m = mv
			} else {
				continue
			}
			if !out.IsValid() {
				out = reflect.New(t).Elem()
				out.Set(v) // salin semua field, lalu timpa yang di-mask
			}
			field(out, i).Set(m)
		}
		if !out.IsValid() {
			return v, false
		}
		return out, true
	}
	return v, false
}

// maskElems: isi slice, array, atau nilai map. Wadah baru dibuat saat elemen pertama berubah.
func maskElems(v reflect.Value, path *maskPath) (reflect.Value, bool) {
	t := v.Type()
	var out reflect.Value
	if t.Kind() == reflect.Map {
		iter := v.MapRange()
		for iter.Next() {
			m, ch := maskValue(iter.Value(), path)
			if !ch {
				continue
			}
			if !out.IsValid() {
				out = reflect.MakeMapWithSize(t, v.Len())
				for all := v.MapRange(); all.Next(); {
					out.SetMapIndex(all.Key(), all.Value())
				}
			}
			out.SetMapIndex(iter.Key(), m)
		}
	} else {
		for i := 0; i < v.Len(); i++ {
			m, ch := maskValue(v.Index(i), path)
			if !ch {
				continue
			}
			if !out.IsValid() {
				if t.Kind() == reflect.Slice {
					out = reflect.MakeSlice(t, v.Len(), v.Len())
					reflect.Copy(out, v)
				} else {
					out = reflect.New(t).Elem()
					out.Set(v)
				}
			}
			out.Index(i).Set(m)
		}
	}
	if !out.IsValid() {
		return v, false
	}
	return out, true
}

// field mengembalikan field i dari struct addressable v yang bisa dibaca dan di-set.
// Field huruf kecil ditolak reflect, jadi diakses lewat alamatnya. Data pemanggil hanya
// dibaca; yang ditulis selalu salinan `out` milik maskValue.
func field(v reflect.Value, i int) reflect.Value {
	fv := v.Field(i)
	if fv.CanSet() {
		return fv
	}
	return reflect.NewAt(fv.Type(), unsafe.Pointer(fv.UnsafeAddr())).Elem()
}

// traversed: field tanpa tag yang isinya ikut ditelusuri. Field huruf kecil biasa tidak,
// supaya tidak menyalin isi internal tipe lain (mutex, koneksi, dll.); embedded tetap,
// karena field-nya tampil sebagai bagian struct luar.
func traversed(f reflect.StructField) bool {
	return f.IsExported() || f.Anonymous
}

// maskTagged menerapkan tag ke satu field. string dan *string di-mask sebagian;
// tipe lain (int, dll.) tidak bisa menampung '*', jadi diganti zero value (disembunyikan penuh).
func maskTagged(v reflect.Value, tag string) reflect.Value {
	front, back := parseMaskTag(tag)
	switch {
	case v.Kind() == reflect.String:
		out := reflect.New(v.Type()).Elem() // tipe turunan string (mis. type Phone string) tetap
		out.SetString(maskString(v.String(), front, back))
		return out
	case v.Kind() == reflect.Pointer && v.Type().Elem().Kind() == reflect.String:
		if v.IsNil() {
			return v
		}
		p := reflect.New(v.Type().Elem())
		p.Elem().SetString(maskString(v.Elem().String(), front, back))
		return p
	}
	return reflect.Zero(v.Type())
}

// parseMaskTag membaca "depan,belakang". Tag rusak/negatif -> 0,0 (mask penuh, aman).
func parseMaskTag(tag string) (front, back int) {
	a, b, ok := strings.Cut(tag, ",")
	if !ok {
		return 0, 0
	}
	front, err1 := strconv.Atoi(strings.TrimSpace(a))
	back, err2 := strconv.Atoi(strings.TrimSpace(b))
	if err1 != nil || err2 != nil || front < 0 || back < 0 {
		return 0, 0
	}
	return front, back
}

// maskString menyisakan `front` karakter pertama dan `back` terakhir (dihitung per rune).
// Nilai yang tidak lebih panjang dari front+back di-mask penuh, supaya tidak tampil utuh.
func maskString(s string, front, back int) string {
	r := []rune(s)
	if front >= len(r) || back >= len(r)-front { // bukan front+back: bisa overflow
		return strings.Repeat("*", len(r))
	}
	return string(r[:front]) + strings.Repeat("*", len(r)-front-back) + string(r[len(r)-back:])
}

// Mask mengembalikan salinan v dengan field bertag `sysmask` sudah di-mask (data asli tidak
// berubah). Untuk body JSON dari struct: json.Marshal(logger.Mask(req)).
func Mask(v interface{}) interface{} {
	return maskArgs([]interface{}{v})[0]
}

// maxMaskableBodyBytes: dengan MaskJSONKeys, body HTTP ditangkap sampai sebesar ini supaya JSON
// masih utuh saat di-mask; hasilnya tetap dipotong ke maxLoggedBodyBytes.
const maxMaskableBodyBytes = 64 << 10

// hiddenBody menggantikan body yang memuat key sensitif tetapi tidak bisa di-parse
// (bukan JSON, atau lebih besar dari maxMaskableBodyBytes).
const hiddenBody = "[body disembunyikan: memuat key sensitif tetapi bukan JSON utuh]"

type maskRule struct{ front, back int }

func parseMaskJSONKeys(keys map[string]string) map[string]maskRule {
	if len(keys) == 0 {
		return nil
	}
	out := make(map[string]maskRule, len(keys))
	for k, tag := range keys {
		f, b := parseMaskTag(tag)
		out[strings.ToLower(k)] = maskRule{f, b}
	}
	return out
}

func (l *Logger) bodyCaptureLimit() int {
	if len(l.maskJSONKeys) > 0 {
		return maxMaskableBodyBytes
	}
	return maxLoggedBodyBytes
}

// bodyForLog: body HTTP mentah untuk log. Di-mask selagi JSON masih utuh, baru dipotong.
func (l *Logger) bodyForLog(b []byte) string {
	if lim := l.bodyCaptureLimit(); len(b) > lim+1 {
		b = b[:lim+1] // tetap "kelebihan" 1 byte: JSON jadi tidak valid, jadi tidak dianggap utuh
	}
	return truncateBody([]byte(l.MaskJSON(string(b))))
}

// MaskJSON me-mask nilai di key JSON yang terdaftar di LoggerConfig.MaskJSONKeys, di level mana
// pun (termasuk di dalam array). String dan angka di-mask sesuai aturan "depan,belakang"; nilai
// lain (object, array, bool) diganti "****"; null dibiarkan. Hasilnya JSON ringkas dengan key
// terurut. Bila body bukan JSON utuh tetapi memuat salah satu key, seluruh body disembunyikan;
// bila tidak memuat key, dikembalikan apa adanya.
func (l *Logger) MaskJSON(body string) string {
	if l == nil || len(l.maskJSONKeys) == 0 || body == "" {
		return body
	}
	dec := json.NewDecoder(strings.NewReader(body))
	dec.UseNumber() // angka panjang (mis. nomor HP) tidak berubah jadi 6.28e+12
	var v interface{}
	if err := dec.Decode(&v); err != nil || dec.Decode(new(interface{})) != io.EOF {
		lower := strings.ToLower(body)
		for k := range l.maskJSONKeys {
			if strings.Contains(lower, k) {
				return hiddenBody
			}
		}
		return body
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(l.maskJSONValue(v)); err != nil {
		return hiddenBody
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func (l *Logger) maskJSONValue(v interface{}) interface{} {
	switch x := v.(type) {
	case map[string]interface{}:
		for k, val := range x {
			if r, ok := l.maskJSONKeys[strings.ToLower(k)]; ok {
				x[k] = r.apply(val)
			} else {
				x[k] = l.maskJSONValue(val)
			}
		}
	case []interface{}:
		for i := range x {
			x[i] = l.maskJSONValue(x[i])
		}
	}
	return v
}

func (r maskRule) apply(v interface{}) interface{} {
	switch x := v.(type) {
	case nil:
		return nil
	case string:
		return maskString(x, r.front, r.back)
	case json.Number:
		return maskString(string(x), r.front, r.back)
	}
	return "****"
}
