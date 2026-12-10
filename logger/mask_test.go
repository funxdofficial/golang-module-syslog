package logger

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

type maskAddress struct {
	Street string `sysmask:"3,0"`
	City   string
}

type maskUser struct {
	Name     string
	Phone    string  `sysmask:"2,2"`
	Email    *string `sysmask:"1,4"`
	PIN      int     `sysmask:"0,0"` // bukan string: disembunyikan penuh (zero value)
	Bad      string  `sysmask:"x"`   // tag rusak: mask penuh
	Address  maskAddress
	Previous []maskAddress
	Tags     map[string]maskAddress
	Extra    interface{}
	secret   string // huruf kecil tanpa tag: tidak disentuh
}

func TestMaskString(t *testing.T) {
	cases := []struct {
		in          string
		front, back int
		want        string
	}{
		{"081234567889", 2, 2, "08********89"},
		{"1234", 2, 2, "****"}, // tidak lebih panjang dari 2+2: mask penuh
		{"12345", 2, 2, "12*45"},
		{"", 2, 2, ""},
		{"Jakarta Selatan", 3, 0, "Jak************"},
		{"ÄÖÜßéñ", 1, 1, "Ä****ñ"}, // dihitung per karakter, bukan byte
	}
	for _, c := range cases {
		if got := maskString(c.in, c.front, c.back); got != c.want {
			t.Errorf("maskString(%q,%d,%d)=%q want %q", c.in, c.front, c.back, got, c.want)
		}
	}
}

func TestMaskArgsStructGraph(t *testing.T) {
	email := "budi@example.com"
	u := &maskUser{
		Name:     "Budi",
		Phone:    "081234567889",
		Email:    &email,
		PIN:      123456,
		Bad:      "topsecret",
		Address:  maskAddress{Street: "Jalan Sudirman", City: "Jakarta"},
		Previous: []maskAddress{{Street: "Jalan Thamrin"}},
		Tags:     map[string]maskAddress{"home": {Street: "Jalan Gatot"}},
		Extra:    maskAddress{Street: "Jalan Kuningan"},
		secret:   "keep",
	}
	got := fmt.Sprintf("%+v", maskArgs([]interface{}{u})...)
	for _, want := range []string{
		"Name:Budi", "Phone:08********89", "PIN:0", "Bad:*********",
		"Street:Jal***********", "City:Jakarta", // nested
		"Street:Jal**********",         // slice (Jalan Thamrin = 13)
		"home:{Street:Jal********",     // map value (Jalan Gatot = 11)
		"Extra:{Street:Jal***********", // interface field
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	m := maskArgs([]interface{}{u})[0].(*maskUser)
	if *m.Email != "b***********.com" {
		t.Errorf("*string not masked: %q", *m.Email)
	}
	// Data pemanggil tidak berubah.
	if u.Phone != "081234567889" || email != "budi@example.com" || u.Previous[0].Street != "Jalan Thamrin" ||
		u.Tags["home"].Street != "Jalan Gatot" || u.PIN != 123456 {
		t.Errorf("caller data mutated: %+v", u)
	}
}

func TestMaskArgsLeavesPlainArgsAndCallerSlice(t *testing.T) {
	args := []interface{}{"x", 42, nil, fmt.Errorf("e"), maskUser{Phone: "081234567889"}}
	out := maskArgs(args)
	if args[4].(maskUser).Phone != "081234567889" {
		t.Error("caller's args slice was modified")
	}
	if out[0] != "x" || out[1] != 42 || out[2] != nil {
		t.Errorf("plain args changed: %v", out)
	}
	plain := []interface{}{"a", 1}
	if got := maskArgs(plain); &got[0] != &plain[0] {
		t.Error("no-op should not allocate a copy")
	}
}

type maskNode struct {
	Secret string `sysmask:"1,1"`
	Next   *maskNode
}

func TestMaskArgsPointerCycleTerminates(t *testing.T) {
	n := &maskNode{Secret: "abcdef"}
	n.Next = n // melingkar
	out := maskArgs([]interface{}{n})[0].(*maskNode)
	if out == n || out.Next != out || out.Secret != "a****f" || n.Secret != "abcdef" {
		t.Errorf("cycle: want masked copy pointing to itself, got %+v", out)
	}
}

// Siklus bercabang (Left = Right = diri sendiri) harus selesai cepat, bukan 2^n langkah.
type maskBranch struct {
	Secret      string `sysmask:"1,1"`
	Left, Right *maskBranch
}

func TestMaskArgsBranchingCycleFinishes(t *testing.T) {
	b := &maskBranch{Secret: "abcdef"}
	b.Left, b.Right = b, b
	out := maskArgs([]interface{}{b})[0].(*maskBranch)
	if out.Left != out || out.Right != out || out.Secret != "a****f" {
		t.Errorf("got %+v", out)
	}
}

// Map berisi dirinya sendiri dengan String(): fmt aman (memanggil String), masking juga harus.
type maskTree map[string]interface{}

func (maskTree) String() string { return "tree" }

func TestMaskArgsSelfContainingMapNoStackOverflow(t *testing.T) {
	tr := maskTree{"c": maskContact{"081234567889"}}
	tr["self"] = tr
	out := maskArgs([]interface{}{tr})[0].(maskTree)
	if self, _ := out["self"].(maskTree); out["c"].(maskContact).Phone != "08********89" || self != nil {
		t.Errorf("got c=%v self=%#v", out["c"], out["self"])
	}
}

// Linked list panjang tanpa siklus tidak dipotong.
func TestMaskArgsLongListNotTruncated(t *testing.T) {
	var head *maskNode
	for i := 0; i < 100; i++ {
		head = &maskNode{Secret: "abcdef", Next: head}
	}
	n := 0
	for p := maskArgs([]interface{}{head})[0].(*maskNode); p != nil; p = p.Next {
		if p.Secret != "a****f" {
			t.Fatalf("node %d not masked: %q", n, p.Secret)
		}
		n++
	}
	if n != 100 {
		t.Errorf("list truncated to %d nodes", n)
	}
}

func TestLoggerMasksStructArgsEndToEnd(t *testing.T) {
	l, read := fileLogger(t, LoggerConfig{})
	u := maskUser{Name: "Budi", Phone: "081234567889"}
	l.Infof("user=%+v", u)
	l.InfofCtx(context.Background(), "ptr=%v", &u)
	out := read()
	if strings.Contains(out, "081234567889") {
		t.Errorf("raw phone in log:\n%s", out)
	}
	if strings.Count(out, "08********89") != 2 {
		t.Errorf("masked phone missing:\n%s", out)
	}
}

// Regression: cek tipe nilai dulu tidak boleh membuat *T ter-cache "tidak perlu mask".
type maskSelfRef struct {
	Next  *maskSelfRef
	Phone string `sysmask:"2,2"`
}

func TestMaskArgsSelfReferentialTypeOrder(t *testing.T) {
	n := maskSelfRef{Phone: "081234567889", Next: &maskSelfRef{Phone: "081234567889"}}
	out := maskArgs([]interface{}{n, &n})
	v, p := out[0].(maskSelfRef), out[1].(*maskSelfRef)
	for _, got := range []string{v.Phone, v.Next.Phone, p.Phone, p.Next.Phone} {
		if got != "08********89" {
			t.Errorf("phone not masked: %q", got)
		}
	}
}

type maskContact struct {
	Phone string `sysmask:"2,2"`
}

// Field ekspor di struct embedded huruf kecil tetap harus di-mask.
type maskWithEmbedded struct {
	maskContact
	Name string
}

func TestMaskArgsUnexportedEmbeddedStruct(t *testing.T) {
	u := maskWithEmbedded{maskContact{"081234567889"}, "Budi"}
	got := maskArgs([]interface{}{u, &u})
	if v := got[0].(maskWithEmbedded); v.Phone != "08********89" || v.Name != "Budi" {
		t.Errorf("value: %+v", v)
	}
	if p := got[1].(*maskWithEmbedded); p.Phone != "08********89" {
		t.Errorf("pointer: %+v", *p)
	}
	if u.Phone != "081234567889" {
		t.Errorf("caller data mutated: %q", u.Phone)
	}
}

// Embedded lewat pointer huruf kecil, dan field huruf kecil bertag, juga di-mask.
type maskWithPtrEmbedded struct {
	*maskContact
	pin  string `sysmask:"0,1"`
	Name string
}

func TestMaskArgsUnexportedPointerEmbeddedAndTaggedField(t *testing.T) {
	c := &maskContact{"081234567889"}
	u := maskWithPtrEmbedded{maskContact: c, pin: "123456", Name: "Budi"}
	v := maskArgs([]interface{}{u})[0].(maskWithPtrEmbedded)
	if v.Phone != "08********89" || v.pin != "*****6" || v.Name != "Budi" {
		t.Errorf("not masked: phone=%q pin=%q name=%q", v.Phone, v.pin, v.Name)
	}
	if v.maskContact == c || c.Phone != "081234567889" || u.pin != "123456" {
		t.Errorf("caller data shared or mutated: %+v %+v", *c, u)
	}
	var nilEmb maskWithPtrEmbedded // pointer embedded nil tidak boleh panic
	_ = maskArgs([]interface{}{nilEmb})
}

// Tanpa field bertag yang terisi, argumen tidak disalin (struct dengan field any tetap murah).
type maskAnyHolder struct {
	Items []maskAnyItem
}

type maskAnyItem struct {
	ID   int
	Meta interface{}
}

func TestMaskArgsNoCopyWhenNothingTagged(t *testing.T) {
	h := &maskAnyHolder{Items: []maskAnyItem{{1, "x"}, {2, 3}}}
	if got := maskArgs([]interface{}{h})[0].(*maskAnyHolder); got != h {
		t.Error("untagged data was copied")
	}
	h.Items[1].Meta = maskContact{"081234567889"} // sekarang ada yang bertag di dalam any
	got := maskArgs([]interface{}{h})[0].(*maskAnyHolder)
	if got == h || got.Items[1].Meta.(maskContact).Phone != "08********89" || got.Items[0].Meta != "x" {
		t.Errorf("masking through any failed: %+v", got)
	}
	if h.Items[1].Meta.(maskContact).Phone != "081234567889" {
		t.Error("caller data mutated")
	}
}

func TestMaskStringHugeTagNoPanic(t *testing.T) {
	if got := maskString("abc", int(^uint(0)>>1), 1); got != "***" {
		t.Errorf("got %q", got)
	}
}

// Batas kedalaman hanya untuk rantai pointer: JSON bersarang tanpa tag tidak boleh terpotong.
func TestMaskArgsDeepJSONNotTruncated(t *testing.T) {
	var m map[string]interface{}
	if err := json.Unmarshal([]byte(`{"a":{"b":{"c":{"d":{"e":{"f":{"g":{"h":{"i":{"j":"deep"}}}}}}}}}}`), &m); err != nil {
		t.Fatal(err)
	}
	type req struct{ Body map[string]interface{} }
	if got := fmt.Sprintf("%v", maskArgs([]interface{}{req{m}})...); !strings.Contains(got, "j:deep") {
		t.Errorf("deep value lost: %s", got)
	}
}

// Slice pointer tanpa tag: tidak ada salinan maupun entri memo per elemen.
func TestMaskArgsPointerSliceNoTagsNoAllocPerElem(t *testing.T) {
	items := make([]*maskAnyItem, 100)
	for i := range items {
		items[i] = &maskAnyItem{ID: i, Meta: "x"}
	}
	args := []interface{}{items}
	if n := testing.AllocsPerRun(10, func() { _ = maskArgs(args) }); n > 5 {
		t.Errorf("%.0f allocs for 100 untagged pointers", n)
	}
}

// Node yang dirujuk berkali-kali (L dan R ke anak yang sama) diproses sekali, bukan 2^n kali,
// dan salinannya tetap berbagi node yang sama.
func TestMaskArgsSharedNodesLinear(t *testing.T) {
	var n *maskBranch
	for i := 0; i < 40; i++ {
		n = &maskBranch{Secret: "abcdef", Left: n, Right: n}
	}
	done := make(chan *maskBranch, 1)
	go func() { done <- maskArgs([]interface{}{n})[0].(*maskBranch) }()
	select {
	case out := <-done:
		if out.Left != out.Right || out.Secret != "a****f" || out.Left.Left.Secret != "a****f" {
			t.Errorf("shared node not masked or not shared: %+v", out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("masking shared nodes is exponential")
	}
}
