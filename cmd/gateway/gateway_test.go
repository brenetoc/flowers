package main

import (
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"flowers/internal/platform"
)

// fakeBackend изображает auth-service и остальные сервисы:
// токен "owner-token" → владелец магазина 1, "florist-token" → флорист, остальное → 401.
func fakeBackend(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/verify" {
			switch r.URL.Query().Get("token_hash") {
			case sha("owner-token"):
				w.Write([]byte(`{"id":7,"username":"o","role":"shop_owner","shop_id":1,"permissions":["bouquets:read","bouquets:write","orders:read","roles:read","staff:manage"]}`))
			case sha("florist-token"):
				w.Write([]byte(`{"id":8,"username":"f","role":"florist","shop_id":1,"permissions":["bouquets:read","orders:read"]}`))
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
			return
		}
		// «Сервис» возвращает, какие доверенные заголовки до него дошли.
		w.Write([]byte("shop=" + r.Header.Get("X-Shop-ID") + " user=" + r.Header.Get("X-User-ID") + " ip=" + r.Header.Get("X-Real-IP")))
	}))
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func newTestGateway(t *testing.T, backend string) http.Handler {
	u, _ := url.Parse(backend)
	g := &gw{catalog: u, order: u, notification: u, auth: u,
		client: &http.Client{Timeout: time.Second}, log: slog.Default(),
		denyNets:  platform.ParseCIDRs("10.66.0.0/16"),
		adminNets: platform.ParseCIDRs("172.30.1.1/32")}
	r := chi.NewRouter()
	r.Use(stripTrustedHeaders, g.ipACL)
	g.routes(r)
	return r
}

func do(h http.Handler, method, path, token, clientIP string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.RemoteAddr = "172.30.2.5:5555" // запрос пришёл от HAProxy (доверенный прокси)
	req.Header.Set("X-Real-IP", clientIP)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAuthnAndRBAC(t *testing.T) {
	be := fakeBackend(t)
	defer be.Close()
	h := newTestGateway(t, be.URL)
	ip := "172.30.1.1"

	cases := []struct {
		name, method, path, token string
		want                      int
	}{
		{"no token", "GET", "/api/my/orders", "", 401},
		{"bad token", "GET", "/api/my/orders", "nope", 401},
		{"owner reads orders", "GET", "/api/my/orders", "owner-token", 200},
		{"owner writes bouquet", "POST", "/api/my/bouquets", "owner-token", 200},
		{"florist cannot write bouquet", "POST", "/api/my/bouquets", "florist-token", 403},
		{"florist reads bouquets", "GET", "/api/my/bouquets", "florist-token", 200},
		{"owner without users perm", "POST", "/api/admin/roles", "owner-token", 403},
		{"public endpoint", "GET", "/api/shops/1/bouquets", "", 200},
		{"internal not exposed", "GET", "/api/internal/verify", "", 404},
	}
	for _, c := range cases {
		if rec := do(h, c.method, c.path, c.token, ip, nil); rec.Code != c.want {
			t.Errorf("%s: want %d, got %d (%s)", c.name, c.want, rec.Code, rec.Body.String())
		}
	}
}

func TestForgedHeadersAreReplaced(t *testing.T) {
	be := fakeBackend(t)
	defer be.Close()
	h := newTestGateway(t, be.URL)
	// Клиент пытается выдать себя за магазин 2 — gateway заменяет заголовок на значение из сессии.
	rec := do(h, "GET", "/api/my/orders", "owner-token", "172.30.1.1", map[string]string{"X-Shop-ID": "2", "X-User-ID": "1"})
	if body := rec.Body.String(); !strings.Contains(body, "shop=1 user=7") {
		t.Fatalf("trusted headers not replaced: %s", body)
	}
	// На публичном маршруте поддельный заголовок просто удаляется.
	rec = do(h, "GET", "/api/shops/1/bouquets", "", "172.30.1.1", map[string]string{"X-Shop-ID": "2"})
	if body := rec.Body.String(); !strings.Contains(body, "shop= user=") {
		t.Fatalf("forged header passed: %s", body)
	}
}

func TestIPACL(t *testing.T) {
	be := fakeBackend(t)
	defer be.Close()
	h := newTestGateway(t, be.URL)

	if rec := do(h, "GET", "/api/shops/1/bouquets", "", "10.66.1.2", nil); rec.Code != 403 {
		t.Errorf("deny list: want 403, got %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/admin/users", "owner-token", "192.168.5.5", nil); rec.Code != 403 {
		t.Errorf("admin from foreign network: want 403, got %d", rec.Code)
	}
	if rec := do(h, "GET", "/api/admin/roles", "owner-token", "172.30.1.1", nil); rec.Code == 403 {
		t.Errorf("admin from allowed network must pass ACL, got 403: %s", rec.Body.String())
	}
	// Реальный IP передаётся сервисам.
	if rec := do(h, "GET", "/api/shops/1/bouquets", "", "203.0.113.9", nil); !strings.Contains(rec.Body.String(), "ip=203.0.113.9") {
		t.Errorf("X-Real-IP not propagated: %s", rec.Body.String())
	}
}
