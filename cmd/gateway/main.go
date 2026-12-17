// gateway: единственная точка входа в API (за WAF и HAProxy).
//   - маршрутизация запросов к сервисам;
//   - аутентификация: Bearer-токен → auth-service → пользователь и его права;
//   - авторизация (RBAC): у каждого маршрута есть требуемое право;
//   - ACL по IP: глобальный запрет адресов и доступ к /api/admin только из разрешённых сетей;
//   - проставление доверенных заголовков X-User-ID / X-Role / X-Shop-ID / X-Permissions.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"flowers/internal/platform"
)

// Заголовки, которые выставляет только gateway. Пришедшие от клиента — всегда удаляются.
var trustedHeaders = []string{"X-User-ID", "X-Role", "X-Shop-ID", "X-Permissions"}

var aclDenied = platform.NewCounter("flowers_acl_denied_total", "Запросы, отклонённые ACL по IP", "rule")
var rbacDenied = platform.NewCounter("flowers_rbac_denied_total", "Запросы, отклонённые RBAC", "permission")

type principal struct {
	ID          int64    `json:"id"`
	Username    string   `json:"username"`
	Role        string   `json:"role"`
	ShopID      *int64   `json:"shop_id"`
	Permissions []string `json:"permissions"`
}

func (p *principal) has(perm string) bool {
	for _, x := range p.Permissions {
		if x == perm {
			return true
		}
	}
	return false
}

type gw struct {
	catalog, order, notification, auth *url.URL
	client                             *http.Client
	log                                *slog.Logger
	denyNets, adminNets                []*net.IPNet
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
		catalog:      mustURL(platform.Env("CATALOG_URL", "http://haproxy:8081")),
		order:        mustURL(platform.Env("ORDER_URL", "http://order:8080")),
		notification: mustURL(platform.Env("NOTIFICATION_URL", "http://notification:8080")),
		auth:         mustURL(platform.Env("AUTH_URL", "http://auth:8080")),
		client:       &http.Client{Timeout: 3 * time.Second},
		log:          log,
		denyNets:     platform.ParseCIDRs(platform.Env("ACL_DENY_CIDRS", "")),
		adminNets:    platform.ParseCIDRs(platform.Env("ADMIN_ALLOW_CIDRS", "127.0.0.1/32")),
	}
	log.Info("acl loaded", "deny", platform.Env("ACL_DENY_CIDRS", ""), "admin_allow", platform.Env("ADMIN_ALLOW_CIDRS", "127.0.0.1/32"))

	r := platform.NewRouter("gateway", nil, stripTrustedHeaders, securityHeaders, g.ipACL)
	g.routes(r)
	platform.Serve(ctx, platform.Env("HTTP_ADDR", ":8080"), r, log)
}

// routes — вся таблица маршрутов с требуемыми правами в одном месте (удобно показывать на защите).
func (g *gw) routes(r chi.Router) {
	r.Route("/api", func(r chi.Router) {
		// --- публичные ---
		r.Get("/hello", g.helloAll)
		r.Get("/shops/nearby", g.proxy(g.catalog))
		r.Get("/shops/{id}", g.proxy(g.catalog))
		r.Get("/shops/{id}/bouquets", g.proxy(g.catalog))
		r.Post("/orders", g.proxy(g.order))
		r.Get("/orders/track/{code}", g.proxy(g.order))
		r.Post("/auth/login", g.proxy(g.auth))

		// --- любой вошедший пользователь ---
		r.With(g.authn).Post("/auth/logout", g.proxy(g.auth))
		r.With(g.authn).Get("/auth/me", g.proxy(g.auth))

		// --- кабинет магазина ---
		r.With(g.authn, need("shop:read")).Get("/my/shop", g.proxy(g.catalog))
		r.With(g.authn, need("bouquets:read")).Get("/my/bouquets", g.proxy(g.catalog))
		r.With(g.authn, need("bouquets:write")).Post("/my/bouquets", g.proxy(g.catalog))
		r.With(g.authn, need("bouquets:write")).Put("/my/bouquets/{id}", g.proxy(g.catalog))
		r.With(g.authn, need("bouquets:write")).Delete("/my/bouquets/{id}", g.proxy(g.catalog))
		r.With(g.authn, need("orders:read")).Get("/my/orders", g.proxy(g.order))
		r.With(g.authn, need("orders:update_status")).Patch("/my/orders/{id}/status", g.proxy(g.order))
		r.With(g.authn, need("notifications:read")).Get("/my/notifications", g.proxy(g.notification))

		// --- администрирование (дополнительно ограничено ACL по IP, см. ipACL) ---
		r.With(g.authn, needAny("users:manage", "staff:manage")).Get("/admin/users", g.proxy(g.auth))
		r.With(g.authn, needAny("users:manage", "staff:manage")).Post("/admin/users", g.proxy(g.auth))
		r.With(g.authn, needAny("users:manage", "staff:manage")).Patch("/admin/users/{id}", g.proxy(g.auth))
		r.With(g.authn, need("roles:read")).Get("/admin/roles", g.proxy(g.auth))
		r.With(g.authn, need("roles:read")).Get("/admin/permissions", g.proxy(g.auth))
		r.With(g.authn, need("users:manage")).Post("/admin/roles", g.proxy(g.auth))
		r.With(g.authn, need("users:manage")).Put("/admin/roles/{name}/permissions", g.proxy(g.auth))
	})
	// /internal/* и /metrics сервисов наружу не проксируются: таких маршрутов в /api нет → 404.
}

// ---------- ACL по IP ----------

func (g *gw) ipACL(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			next.ServeHTTP(w, r) // /healthz, /metrics — служебные, их ACL не касается
			return
		}
		ip := net.ParseIP(platform.ClientIP(r))
		if ip != nil && platform.InCIDRs(ip, g.denyNets) {
			aclDenied.Inc("deny_list")
			platform.Error(w, http.StatusForbidden, "access from your IP is denied")
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/admin/") && (ip == nil || !platform.InCIDRs(ip, g.adminNets)) {
			aclDenied.Inc("admin_allow_list")
			platform.Error(w, http.StatusForbidden, "admin API is not available from your network")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- аутентификация и RBAC ----------

type ctxKey struct{}

func principalFrom(r *http.Request) *principal {
	p, _ := r.Context().Value(ctxKey{}).(*principal)
	return p
}

// authn: Authorization: Bearer <token> → sha256 → auth-service /internal/verify.
func (g *gw) authn(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		token = strings.TrimSpace(token)
		if !ok || token == "" {
			platform.Error(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		sum := sha256.Sum256([]byte(token))
		req, _ := http.NewRequestWithContext(r.Context(), http.MethodGet,
			g.auth.String()+"/internal/verify?token_hash="+hex.EncodeToString(sum[:]), nil)
		resp, err := g.client.Do(req)
		if err != nil {
			g.log.Error("auth backend unavailable", "err", err)
			platform.Error(w, http.StatusServiceUnavailable, "auth unavailable")
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusUnauthorized {
			platform.Error(w, http.StatusUnauthorized, "invalid or expired session")
			return
		}
		var p principal
		if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&p) != nil || p.ID <= 0 {
			platform.Error(w, http.StatusServiceUnavailable, "auth unavailable")
			return
		}
		r.Header.Set("X-User-ID", fmt.Sprint(p.ID))
		r.Header.Set("X-Role", p.Role)
		r.Header.Set("X-Permissions", strings.Join(p.Permissions, ","))
		if p.ShopID != nil {
			r.Header.Set("X-Shop-ID", fmt.Sprint(*p.ShopID))
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, &p)))
	})
}

// need — middleware: у пользователя должно быть право perm.
func need(perm string) func(http.Handler) http.Handler { return needAny(perm) }

// needAny — достаточно любого из перечисленных прав.
func needAny(perms ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := principalFrom(r)
			for _, perm := range perms {
				if p != nil && p.has(perm) {
					next.ServeHTTP(w, r)
					return
				}
			}
			rbacDenied.Inc(strings.Join(perms, "|"))
			platform.Error(w, http.StatusForbidden, "permission required: "+strings.Join(perms, " or "))
		})
	}
}

// ---------- прокси ----------

// proxy проксирует запрос в сервис, отрезая префикс /api и передавая реальный IP клиента.
func (g *gw) proxy(target *url.URL) http.HandlerFunc {
	rp := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(target)
			pr.Out.URL.Path = strings.TrimPrefix(pr.In.URL.Path, "/api")
			pr.Out.URL.RawPath = ""
			pr.SetXForwarded()
			pr.Out.Header.Set("X-Real-IP", platform.ClientIP(pr.In))
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			g.log.Error("upstream error", "target", target.Host, "path", r.URL.Path, "err", err)
			platform.Error(w, http.StatusBadGateway, "upstream "+target.Hostname()+" unavailable")
		},
	}
	return rp.ServeHTTP
}

// stripTrustedHeaders: клиент не может сам прислать X-User-ID, X-Shop-ID и т.п. — удаляем всегда.
func stripTrustedHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, h := range trustedHeaders {
			r.Header.Del(h)
		}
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

// helloAll опрашивает /hello всех сервисов (через HAProxy для catalog — ответ от одной из реплик).
func (g *gw) helloAll(w http.ResponseWriter, r *http.Request) {
	targets := map[string]*url.URL{"catalog": g.catalog, "order": g.order, "notification": g.notification, "auth": g.auth}
	host, _ := platform.Hostname()
	res := map[string]any{"gateway": map[string]string{"message": "hello from gateway", "host": host}}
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
