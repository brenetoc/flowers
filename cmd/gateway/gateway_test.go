package main

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// Клиент присылает поддельный X-Shop-ID и неверный токен — запрос не должен дойти до сервиса.
func TestForgedShopHeaderIsRejected(t *testing.T) {
	catalog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/auth" {
			if r.URL.Query().Get("token_hash") == "4e0a0ca5d1b3bcc9e8c0b1f4ad7d8b5a1f88a6e0d3c3a1b5d4f8c9a0e1b2c3d4" {
				w.Write([]byte(`{"shop_id":7}`))
				return
			}
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(r.Header.Get("X-Shop-ID")))
	}))
	defer catalog.Close()

	u, _ := url.Parse(catalog.URL)
	g := &gw{catalog: u, client: &http.Client{Timeout: time.Second}, log: slog.Default()}
	h := stripTrustedHeaders(g.shopAuth(g.proxy(u)))

	// 1. Без токена → 401.
	req := httptest.NewRequest(http.MethodGet, "/api/my/bouquets", nil)
	req.Header.Set("X-Shop-ID", "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no token: want 401, got %d", rec.Code)
	}

	// 2. Неверный токен + поддельный заголовок → 401.
	req = httptest.NewRequest(http.MethodGet, "/api/my/bouquets", nil)
	req.Header.Set("X-Shop-ID", "1")
	req.Header.Set("Authorization", "Bearer wrong")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad token: want 401, got %d", rec.Code)
	}
}

func TestStripTrustedHeaders(t *testing.T) {
	var got string
	h := stripTrustedHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Get("X-Shop-ID")
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/orders", nil)
	req.Header.Set("X-Shop-ID", "42")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if got != "" {
		t.Fatalf("X-Shop-ID must be stripped, got %q", got)
	}
}
