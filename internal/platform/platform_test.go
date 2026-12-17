package platform

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Тестовые векторы RFC 7914 (раздел 11) для PBKDF2-HMAC-SHA256.
func TestPBKDF2Vectors(t *testing.T) {
	cases := []struct {
		pass, salt string
		iter       int
		want       string
	}{
		{"passwd", "salt", 1, "55ac046e56e3089fec1691c22544b605f94185216dde0465e68b9d57c20dacbc49ca9cccf179b645991664b39d77ef317c71b845b1e30bd509112041d3a19783"},
		{"Password", "NaCl", 80000, "4ddcd8f60b98be21830cee5ef22701f9641a4418d04c0414aeff08876b34ab56a1d425a1225833549adb841b51c9b3176a272bdebba1d078478f62b397f33c8d"},
	}
	for _, c := range cases {
		got := hex.EncodeToString(pbkdf2SHA256([]byte(c.pass), []byte(c.salt), c.iter, 64))
		if got != c.want {
			t.Fatalf("pbkdf2(%s) = %s", c.pass, got)
		}
	}
}

func TestHashAndCheckPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil || !strings.HasPrefix(h, "pbkdf2-sha256$210000$") {
		t.Fatalf("hash: %v %s", err, h)
	}
	if ok, _ := CheckPassword("correct horse battery", h); !ok {
		t.Fatal("valid password rejected")
	}
	if ok, _ := CheckPassword("wrong", h); ok {
		t.Fatal("wrong password accepted")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Fatal("salt must differ between hashes")
	}
}

func TestClientIP(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("X-Real-IP", "6.6.6.6")

	r.RemoteAddr = "8.8.8.8:1234" // не доверенный прокси — заголовок игнорируется
	if got := ClientIP(r); got != "8.8.8.8" {
		t.Fatalf("untrusted peer: got %s", got)
	}
	r.RemoteAddr = "172.30.2.5:1234" // HAProxy — доверенный
	if got := ClientIP(r); got != "6.6.6.6" {
		t.Fatalf("trusted peer: got %s", got)
	}
}

func TestMetricsOutput(t *testing.T) {
	c := NewCounter("test_counter_total", "test", "a")
	c.Inc("x")
	c.Add(2, "x")
	h := NewHistogram("test_hist_seconds", "test", []float64{0.1, 1}, "a")
	h.Observe(0.05, "x")
	h.Observe(0.5, "x")
	h.Observe(5, "x")
	rec := httptest.NewRecorder()
	MetricsHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	body := rec.Body.String()
	for _, want := range []string{
		`test_counter_total{a="x"} 3`,
		`test_hist_seconds_bucket{a="x",le="0.1"} 1`,
		`test_hist_seconds_bucket{a="x",le="1"} 2`,
		`test_hist_seconds_bucket{a="x",le="+Inf"} 3`,
		`test_hist_seconds_count{a="x"} 3`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
}
