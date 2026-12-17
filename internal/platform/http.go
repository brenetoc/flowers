package platform

import (
	"log/slog"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

var (
	httpRequests = NewCounter("http_requests_total",
		"Количество обработанных HTTP-запросов", "service", "method", "route", "code")
	httpDuration = NewHistogram("http_request_duration_seconds",
		"Время обработки HTTP-запроса", DefaultLatencyBuckets, "service", "method", "route")
	startedAt = time.Now()
)

func init() {
	NewGaugeFunc("process_uptime_seconds", "Время работы процесса", func() float64 {
		return time.Since(startedAt).Seconds()
	})
}

// instanceHeader добавляет к ответу X-Instance: <сервис>/<контейнер> — видно, какая реплика ответила.
func instanceHeader(service, host string) func(http.Handler) http.Handler {
	v := service + "/" + host
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("X-Instance", v)
			next.ServeHTTP(w, r)
		})
	}
}

// observe — метрики (счётчик и время) + структурированный access-лог одной строкой key=value.
// Уровень записи зависит от кода ответа: 5xx → ERROR, 401/403/429 → WARN, остальное → INFO.
// По этим уровням строятся алерты в Graylog.
func observe(service string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
			next.ServeHTTP(ww, r)

			route := "unmatched"
			if rc := chi.RouteContext(r.Context()); rc != nil && rc.RoutePattern() != "" {
				route = rc.RoutePattern()
			}
			status := ww.Status()
			if status == 0 {
				status = http.StatusOK
			}
			dur := time.Since(start)
			httpRequests.Inc(service, r.Method, route, strconv.Itoa(status))
			httpDuration.Observe(dur.Seconds(), service, r.Method, route)

			if route == "/healthz" || route == "/metrics" {
				return // не засоряем логи служебными запросами
			}
			level := slog.LevelInfo
			switch {
			case status >= 500:
				level = slog.LevelError
			case status == 401 || status == 403 || status == 429:
				level = slog.LevelWarn
			}
			slog.Log(r.Context(), level, "http",
				"method", r.Method, "path", r.URL.Path, "route", route, "status", status,
				"dur_ms", dur.Milliseconds(), "client_ip", ClientIP(r),
				"user_id", r.Header.Get("X-User-ID"), "req_id", middleware.GetReqID(r.Context()))
		})
	}
}

// trustedProxies — подсети, откуда приходят запросы от наших же прокси (WAF/HAProxy/gateway).
// Только им разрешено сообщать реальный IP клиента в заголовке X-Real-IP.
var trustedProxies = parseCIDRs(Env("TRUSTED_PROXIES", "172.30.1.0/24,172.30.2.0/24"))

// ClientIP возвращает IP клиента. X-Real-IP учитывается, только если запрос пришёл от доверенного прокси,
// иначе берётся адрес TCP-соединения (подделать его нельзя).
func ClientIP(r *http.Request) string {
	peer, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		peer = r.RemoteAddr
	}
	if ip := net.ParseIP(peer); ip != nil && InCIDRs(ip, trustedProxies) {
		if real := net.ParseIP(strings.TrimSpace(r.Header.Get("X-Real-IP"))); real != nil {
			return real.String()
		}
	}
	return peer
}

func parseCIDRs(csv string) []*net.IPNet {
	var out []*net.IPNet
	for _, s := range strings.Split(csv, ",") {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			if strings.Contains(s, ":") {
				s += "/128"
			} else {
				s += "/32"
			}
		}
		if _, n, err := net.ParseCIDR(s); err == nil {
			out = append(out, n)
		} else {
			slog.Warn("bad CIDR ignored", "value", s)
		}
	}
	return out
}

// ParseCIDRs — публичная обёртка для списков ACL.
func ParseCIDRs(csv string) []*net.IPNet { return parseCIDRs(csv) }

// InCIDRs проверяет, входит ли IP в одну из подсетей.
func InCIDRs(ip net.IP, nets []*net.IPNet) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}
