// Package platform — общий код для всех сервисов: конфиг, HTTP-хелперы,
// подключение к Postgres с ретраями, запуск HTTP-сервера с graceful shutdown.
package platform

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	_ "github.com/lib/pq" // драйвер postgres для database/sql
)

// Env возвращает переменную окружения или значение по умолчанию.
func Env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// Logger — структурный логгер с именем сервиса в каждой строке.
func Logger(service string) *slog.Logger {
	l := slog.New(slog.NewTextHandler(os.Stdout, nil)).With("service", service)
	slog.SetDefault(l)
	return l
}

// JSON пишет ответ в формате JSON.
func JSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// Error пишет ошибку в формате {"error": "..."}.
func Error(w http.ResponseWriter, status int, msg string) {
	JSON(w, status, map[string]string{"error": msg})
}

// Decode читает JSON из тела запроса (не больше 1 МБ, без лишних полей).
func Decode(r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

// NewRouter — chi-роутер со стандартными middleware и эндпоинтами /hello и /healthz.
// extra — дополнительные middleware сервиса (в chi их нужно подключить до объявления маршрутов).
func NewRouter(service string, health func(ctx context.Context) error, extra ...func(http.Handler) http.Handler) *chi.Mux {
	host, _ := os.Hostname()
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// middleware.RealIP намеренно НЕ используется: он доверяет X-Forwarded-For от кого угодно,
	// и клиент мог бы подделать свой IP. Реальный IP клиента определяет ClientIP().
	r.Use(instanceHeader(service, host))
	r.Use(observe(service))
	r.Use(middleware.Recoverer)
	r.Use(middleware.Timeout(15 * time.Second))
	r.Use(extra...)

	r.Method(http.MethodGet, "/metrics", MetricsHandler())
	r.Get("/hello", func(w http.ResponseWriter, _ *http.Request) {
		JSON(w, http.StatusOK, map[string]string{"message": "hello from " + service, "host": host})
	})
	r.Get("/healthz", func(w http.ResponseWriter, r *http.Request) {
		if health != nil {
			if err := health(r.Context()); err != nil {
				Error(w, http.StatusServiceUnavailable, err.Error())
				return
			}
		}
		JSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	return r
}

// OpenDB подключается к Postgres (через pgpool) и ждёт, пока БД станет доступна.
func OpenDB(ctx context.Context, dsn string, log *slog.Logger) (*sql.DB, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	// Короткая жизнь соединения: после failover старые соединения быстро заменятся новыми.
	db.SetConnMaxLifetime(2 * time.Minute)

	for attempt := 1; ; attempt++ {
		pingCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		err = db.PingContext(pingCtx)
		cancel()
		if err == nil {
			log.Info("postgres connected")
			return db, nil
		}
		log.Warn("postgres not ready, retrying", "attempt", attempt, "err", err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

// Serve запускает HTTP-сервер и корректно останавливает его по SIGINT/SIGTERM.
func Serve(ctx context.Context, addr string, h http.Handler, log *slog.Logger) {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		log.Info("listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Error("server error", "err", err)
			os.Exit(1)
		}
	}()
	<-ctx.Done()
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(shCtx)
	log.Info("stopped")
}

// SignalContext — контекст, который отменяется по SIGINT/SIGTERM.
func SignalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

// Hostname — имя контейнера (в Docker совпадает с его ID).
func Hostname() (string, error) { return os.Hostname() }
