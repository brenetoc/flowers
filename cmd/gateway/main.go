// gateway: единственная точка входа в API. Маршрутизирует запросы к сервисам,
// проверяет токен магазина и проставляет доверенный заголовок X-Shop-ID.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"flowers/internal/platform"
)

type gw struct {
	catalog, order, notification *url.URL
	client                       *http.Client
	log                          *slog.Logger
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

func main() {
	log := platform.Logger("gateway")
	ctx, stop := platform.SignalContext()
	defer stop()

	g := &gw{
		catalog:      mustURL(platform.Env("CATALOG_URL", "http://catalog:8080")),
		order:        mustURL(platform.Env("ORDER_URL", "http://order:8080")),
		notification: mustURL(platform.Env("NOTIFICATION_URL", "http://notification:8080")),
		client:       &http.Client{Timeout: 3 * time.Second},
		log:          log,
	}

	r := platform.NewRouter("gateway", nil, stripTrustedHeaders, securityHeaders)

	r.Route("/api", func(r chi.Router) {
		r.Get("/hello", g.helloAll)

		// Публичная часть — покупатель.
		r.Get("/shops/nearby", g.proxy(g.catalog))
		r.Get("/shops/{id}", g.proxy(g.catalog))
		r.Get("/shops/{id}/bouquets", g.proxy(g.catalog))
		r.Post("/orders", g.proxy(g.order))
		r.Get("/orders/track/{code}", g.proxy(g.order))

		// Кабинет магазина — только с токеном.
		r.Group(func(r chi.Router) {
			r.Use(g.shopAuth)
			r.Get("/my/shop", g.proxy(g.catalog))
			r.Get("/my/bouquets", g.proxy(g.catalog))
			r.Post("/my/bouquets", g.proxy(g.catalog))
			r.Put("/my/bouquets/{id}", g.proxy(g.catalog))
			r.Delete("/my/bouquets/{id}", g.proxy(g.catalog))
			r.Get("/my/orders", g.proxy(g.order))
			r.Patch("/my/orders/{id}/status", g.proxy(g.order))
			r.Get("/my/notifications", g.proxy(g.notification))
		})
	})
	// /internal/* наружу не проксируется вообще: такого маршрута в gateway нет → 404.

	platform.Serve(ctx, platform.Env("HTTP_ADDR", ":8080"), r, log)
}

// proxy проксирует запрос в сервис, отрезая префикс /api.
func (g *gw) proxy(target *url.URL) http.HandlerFunc {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/api")
			pr.Out.URL.RawPath = ""
			pr.SetXForwarded()
			if id := pr.In.Header.Get("X-Shop-ID"); id != "" {
				pr.Out.Header.Set("X-Shop-ID", id)
			}
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			g.log.Error("upstream error", "target", target.Host, "path", r.URL.Path, "err", err)
			platform.Error(w, http.StatusBadGateway, "upstream "+target.Hostname()+" unavailable")
		},
	}
	return rp.ServeHTTP
}

// stripTrustedHeaders: клиент не может сам прислать X-Shop-ID — удаляем всегда.
func stripTrustedHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Del("X-Shop-ID")
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

// shopAuth: Authorization: Bearer <token> → sha256 → catalog /internal/auth → X-Shop-ID.
func (g *gw) shopAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token = strings.TrimSpace(token)
		if !ok || token == "" {
			platform.Error(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		sum := sha256.Sum256([]byte(token))
		hash := hex.EncodeToString(sum[:])

		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet,
			g.catalog.String()+"/internal/auth?token_hash="+hash, nil)
		resp, err := g.client.Do(req)
		if err != nil {
			g.log.Error("auth backend unavailable", "err", err)
			platform.Error(w, http.StatusServiceUnavailable, "auth unavailable")
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			g.log.Warn("invalid shop token", "ip", r.RemoteAddr)
			platform.Error(w, http.StatusUnauthorized, "invalid token")
			return
		}
		if resp.StatusCode != http.StatusOK {
			platform.Error(w, http.StatusServiceUnavailable, "auth unavailable")
			return
		}
		var body struct {
			ShopID int64 `json:"shop_id"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil || body.ShopID <= 0 {
			platform.Error(w, http.StatusServiceUnavailable, "auth unavailable")
			return
		}
		r.Header.Set("X-Shop-ID", fmt.Sprint(body.ShopID))
		next.ServeHTTP(w, r)
	})
}

// helloAll опрашивает /hello всех сервисов — удобно для демонстрации этапа 2.
func (g *gw) helloAll(w http.ResponseWriter, r *http.Request) {
	targets := map[string]*url.URL{"catalog": g.catalog, "order": g.order, "notification": g.notification}
	res := map[string]any{"gateway": "hello from gateway"}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, u := range targets {
		wg.Add(1)
		go func(name string, u *url.URL) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String()+"/hello", nil)
			var v any = "unreachable"
			if resp, err := g.client.Do(req); err == nil {
				var m map[string]string
				if json.NewDecoder(resp.Body).Decode(&m) == nil {
					v = m
				}
				resp.Body.Close()
			} else {
				v = "unreachable: " + err.Error()
			}
			mu.Lock()
			res[name] = v
			mu.Unlock()
		}(name, u)
	}
	wg.Wait()
	platform.JSON(w, http.StatusOK, res)
}
