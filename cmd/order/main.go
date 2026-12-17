// order-service: оформление заказов, отслеживание по коду, смена статусов магазином.
// Каждое изменение публикуется событием в RabbitMQ (exchange "orders").
package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"flowers/internal/platform"
)

type Order struct {
	ID            int64     `json:"id"`
	TrackingCode  string    `json:"tracking_code"`
	ShopID        int64     `json:"shop_id"`
	BouquetID     *int64    `json:"bouquet_id"`
	BouquetName   string    `json:"bouquet_name"`
	PriceRub      int       `json:"price_rub"`
	CustomerName  string    `json:"customer_name"`
	CustomerPhone string    `json:"customer_phone"`
	Address       string    `json:"address"`
	DeliveryLat   float64   `json:"delivery_lat"`
	DeliveryLon   float64   `json:"delivery_lon"`
	DeliveryDate  string    `json:"delivery_date"`
	DeliverySlot  string    `json:"delivery_slot"`
	Comment       string    `json:"comment"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Event — сообщение в RabbitMQ.
type Event struct {
	EventID       string    `json:"event_id"`
	Type          string    `json:"type"`
	OrderID       int64     `json:"order_id"`
	ShopID        int64     `json:"shop_id"`
	TrackingCode  string    `json:"tracking_code"`
	Status        string    `json:"status"`
	CustomerPhone string    `json:"customer_phone"`
	BouquetName   string    `json:"bouquet_name"`
	At            time.Time `json:"at"`
}

// Разрешённые переходы статусов.
var transitions = map[string][]string{
	"new":        {"assembling", "cancelled"},
	"assembling": {"delivering", "cancelled"},
	"delivering": {"done"},
}

var slots = map[string]bool{"09-12": true, "12-15": true, "15-18": true, "18-21": true}

var phoneRe = regexp.MustCompile(`^\+?[0-9]{10,15}$`)

var (
	ordersCreated  = platform.NewCounter("flowers_orders_created_total", "Созданные заказы", "shop_id")
	ordersRejected = platform.NewCounter("flowers_orders_rejected_total", "Отклонённые заказы по причине", "reason")
	statusChanges  = platform.NewCounter("flowers_order_status_changes_total", "Смены статуса заказов", "status")
	publishErrors  = platform.NewCounter("flowers_publish_errors_total", "Ошибки публикации событий в RabbitMQ", "type")
)

func canTransition(from, to string) bool {
	for _, s := range transitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

type app struct {
	db         *sql.DB
	mq         *platform.Rabbit
	catalogURL string
	http       *http.Client
	log        *slog.Logger
}

func main() {
	log := platform.Logger("order")
	ctx, stop := platform.SignalContext()
	defer stop()

	db, err := platform.OpenDB(ctx, platform.Env("DATABASE_URL", "postgres://flowers:flowers@pgpool:5432/flowers?sslmode=disable"), log)
	if err != nil {
		log.Error("db", "err", err)
		return
	}
	defer db.Close()

	a := &app{
		db:         db,
		mq:         platform.NewRabbit(platform.Env("RABBIT_URLS", "amqp://flowers:flowers@rabbit-1:5672/"), log),
		catalogURL: platform.Env("CATALOG_URL", "http://haproxy:8081"),
		http:       &http.Client{Timeout: 3 * time.Second},
		log:        log,
	}
	if err := a.mq.Ping(); err != nil {
		log.Warn("rabbit not ready at start (will reconnect on publish)", "err", err)
	}

	r := platform.NewRouter("order", func(ctx context.Context) error {
		if err := db.PingContext(ctx); err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		if err := a.mq.Ping(); err != nil {
			return fmt.Errorf("rabbitmq: %w", err)
		}
		return nil
	})
	r.Post("/orders", a.createOrder)
	r.Get("/orders/track/{code}", a.track)
	r.Route("/my/orders", func(r chi.Router) {
		r.Use(requireShop)
		r.Get("/", a.myOrders)
		r.Patch("/{id}/status", a.changeStatus)
	})

	platform.Serve(ctx, platform.Env("HTTP_ADDR", ":8080"), r, log)
}

// ---------- создание заказа ----------

type orderInput struct {
	ShopID        int64   `json:"shop_id"`
	BouquetID     int64   `json:"bouquet_id"`
	CustomerName  string  `json:"customer_name"`
	CustomerPhone string  `json:"customer_phone"`
	Address       string  `json:"address"`
	Lat           float64 `json:"lat"`
	Lon           float64 `json:"lon"`
	DeliveryDate  string  `json:"delivery_date"` // YYYY-MM-DD
	DeliverySlot  string  `json:"delivery_slot"` // 09-12, 12-15, 15-18, 18-21
	Comment       string  `json:"comment"`
}

func (in *orderInput) validate(now time.Time) error {
	in.CustomerName = strings.TrimSpace(in.CustomerName)
	in.Address = strings.TrimSpace(in.Address)
	in.CustomerPhone = strings.NewReplacer(" ", "", "-", "", "(", "", ")", "").Replace(in.CustomerPhone)
	switch {
	case in.ShopID <= 0 || in.BouquetID <= 0:
		return errors.New("shop_id and bouquet_id are required")
	case in.CustomerName == "" || len(in.CustomerName) > 100:
		return errors.New("customer_name is required (max 100)")
	case !phoneRe.MatchString(in.CustomerPhone):
		return errors.New("customer_phone is invalid")
	case in.Address == "" || len(in.Address) > 300:
		return errors.New("address is required (max 300)")
	case !platform.ValidCoords(in.Lat, in.Lon):
		return errors.New("lat/lon are invalid")
	case !slots[in.DeliverySlot]:
		return errors.New("delivery_slot must be one of 09-12, 12-15, 15-18, 18-21")
	case len(in.Comment) > 500:
		return errors.New("comment too long")
	}
	d, err := time.Parse("2006-01-02", in.DeliveryDate)
	if err != nil {
		return errors.New("delivery_date must be YYYY-MM-DD")
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	if d.Before(today) || d.After(today.AddDate(0, 0, 30)) {
		return errors.New("delivery_date must be within the next 30 days")
	}
	return nil
}

type catalogBouquet struct {
	ID               int64   `json:"id"`
	ShopID           int64   `json:"shop_id"`
	Name             string  `json:"name"`
	PriceRub         int     `json:"price_rub"`
	InStock          bool    `json:"in_stock"`
	ShopLat          float64 `json:"shop_lat"`
	ShopLon          float64 `json:"shop_lon"`
	DeliveryRadiusKm float64 `json:"delivery_radius_km"`
}

var errNotFound = errors.New("not found")

func (a *app) fetchBouquet(ctx context.Context, id int64) (*catalogBouquet, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/internal/bouquets/%d", a.catalogURL, id), nil)
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, errNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("catalog returned %d", resp.StatusCode)
	}
	var b catalogBouquet
	return &b, json.NewDecoder(resp.Body).Decode(&b)
}

func (a *app) createOrder(w http.ResponseWriter, r *http.Request) {
	var in orderInput
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := in.validate(time.Now().UTC()); err != nil {
		platform.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	ctx := r.Context()

	// 1. Сверяемся с каталогом: букет существует, принадлежит магазину, в наличии, адрес в радиусе.
	b, err := a.fetchBouquet(ctx, in.BouquetID)
	switch {
	case errors.Is(err, errNotFound):
		ordersRejected.Inc("bouquet_not_found")
		platform.Error(w, http.StatusBadRequest, "bouquet not found")
		return
	case err != nil:
		a.log.Error("catalog unavailable", "err", err)
		platform.Error(w, http.StatusServiceUnavailable, "catalog unavailable")
		return
	case b.ShopID != in.ShopID:
		ordersRejected.Inc("wrong_shop")
		platform.Error(w, http.StatusBadRequest, "bouquet does not belong to this shop")
		return
	case !b.InStock:
		platform.Error(w, http.StatusConflict, "bouquet is out of stock")
		return
	}
	if d := platform.DistanceKm(in.Lat, in.Lon, b.ShopLat, b.ShopLon); d > b.DeliveryRadiusKm {
		ordersRejected.Inc("out_of_radius")
		platform.Error(w, http.StatusUnprocessableEntity,
			fmt.Sprintf("address is %.1f km away, shop delivers within %.1f km", d, b.DeliveryRadiusKm))
		return
	}

	// 2. Транзакция: вставка + публикация события. Если брокер недоступен — откат,
	//    чтобы не было «заказа, о котором никто не узнал».
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	defer tx.Rollback() //nolint:errcheck

	o := Order{}
	err = tx.QueryRowContext(ctx, `
		INSERT INTO orders (tracking_code, shop_id, bouquet_id, bouquet_name, price_rub,
		                    customer_name, customer_phone, address, delivery_lat, delivery_lon,
		                    delivery_date, delivery_slot, comment)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING id, tracking_code, status, created_at`,
		newTrackingCode(), in.ShopID, in.BouquetID, b.Name, b.PriceRub,
		in.CustomerName, in.CustomerPhone, in.Address, in.Lat, in.Lon,
		in.DeliveryDate, in.DeliverySlot, in.Comment).
		Scan(&o.ID, &o.TrackingCode, &o.Status, &o.CreatedAt)
	if err != nil {
		a.log.Error("insert order", "err", err)
		platform.Error(w, http.StatusServiceUnavailable, "database error")
		return
	}

	ev := Event{EventID: newEventID(), Type: "order.created", OrderID: o.ID, ShopID: in.ShopID,
		TrackingCode: o.TrackingCode, Status: o.Status, CustomerPhone: in.CustomerPhone,
		BouquetName: b.Name, At: time.Now().UTC()}
	if err := a.publish(ctx, ev); err != nil {
		publishErrors.Inc(ev.Type)
		a.log.Error("publish failed, order rolled back", "err", err)
		platform.Error(w, http.StatusServiceUnavailable, "message broker unavailable, try again later")
		return
	}
	if err := tx.Commit(); err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "database error")
		return
	}
	ordersCreated.Inc(strconv.FormatInt(in.ShopID, 10))
	a.log.Info("order created", "order_id", o.ID, "shop_id", in.ShopID)
	platform.JSON(w, http.StatusCreated, map[string]any{
		"id": o.ID, "tracking_code": o.TrackingCode, "status": o.Status,
	})
}

func (a *app) publish(ctx context.Context, ev Event) error {
	body, _ := json.Marshal(ev)
	return a.mq.Publish(ctx, ev.Type, body)
}

// ---------- отслеживание (покупатель без регистрации) ----------

func (a *app) track(w http.ResponseWriter, r *http.Request) {
	code := strings.ToUpper(chi.URLParam(r, "code"))
	if len(code) != 10 {
		platform.Error(w, http.StatusNotFound, "order not found")
		return
	}
	var res struct {
		ID           int64     `json:"id"`
		Status       string    `json:"status"`
		BouquetName  string    `json:"bouquet_name"`
		DeliveryDate string    `json:"delivery_date"`
		DeliverySlot string    `json:"delivery_slot"`
		UpdatedAt    time.Time `json:"updated_at"`
	}
	var date time.Time
	err := a.db.QueryRowContext(r.Context(), `
		SELECT id, status, bouquet_name, delivery_date, delivery_slot, updated_at
		FROM orders WHERE tracking_code = $1`, code).
		Scan(&res.ID, &res.Status, &res.BouquetName, &date, &res.DeliverySlot, &res.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		platform.Error(w, http.StatusNotFound, "order not found")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	res.DeliveryDate = date.Format("2006-01-02")
	platform.JSON(w, http.StatusOK, res)
}

// ---------- кабинет магазина ----------

type ctxKey struct{}

func requireShop(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(r.Header.Get("X-Shop-ID"), 10, 64)
		if err != nil || id <= 0 {
			platform.Error(w, http.StatusUnauthorized, "shop identity required")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	})
}

func shopID(r *http.Request) int64 { return r.Context().Value(ctxKey{}).(int64) }

func (a *app) myOrders(w http.ResponseWriter, r *http.Request) {
	q := `SELECT id, tracking_code, shop_id, bouquet_id, bouquet_name, price_rub, customer_name,
	             customer_phone, address, delivery_lat, delivery_lon, delivery_date, delivery_slot,
	             comment, status, created_at, updated_at
	      FROM orders WHERE shop_id = $1`
	args := []any{shopID(r)}
	if st := r.URL.Query().Get("status"); st != "" {
		q += ` AND status = $2`
		args = append(args, st)
	}
	q += ` ORDER BY created_at DESC LIMIT 200`
	rows, err := a.db.QueryContext(r.Context(), q, args...)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	defer rows.Close()
	list := []Order{}
	for rows.Next() {
		var o Order
		var date time.Time
		if err := rows.Scan(&o.ID, &o.TrackingCode, &o.ShopID, &o.BouquetID, &o.BouquetName, &o.PriceRub,
			&o.CustomerName, &o.CustomerPhone, &o.Address, &o.DeliveryLat, &o.DeliveryLon, &date,
			&o.DeliverySlot, &o.Comment, &o.Status, &o.CreatedAt, &o.UpdatedAt); err != nil {
			platform.Error(w, http.StatusInternalServerError, "db error")
			return
		}
		o.DeliveryDate = date.Format("2006-01-02")
		list = append(list, o)
	}
	platform.JSON(w, http.StatusOK, list)
}

func (a *app) changeStatus(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		platform.Error(w, http.StatusBadRequest, "invalid id")
		return
	}
	var in struct {
		Status string `json:"status"`
	}
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	defer tx.Rollback() //nolint:errcheck

	var cur, code, phone, bouquet string
	// shop_id в WHERE: чужой заказ выглядит как несуществующий (404), а не 403 —
	// так нельзя перебором узнать, какие id заказов существуют у других магазинов.
	err = tx.QueryRowContext(ctx, `
		SELECT status, tracking_code, customer_phone, bouquet_name
		FROM orders WHERE id = $1 AND shop_id = $2 FOR UPDATE`, id, shopID(r)).
		Scan(&cur, &code, &phone, &bouquet)
	if errors.Is(err, sql.ErrNoRows) {
		platform.Error(w, http.StatusNotFound, "order not found")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	if !canTransition(cur, in.Status) {
		platform.Error(w, http.StatusConflict, fmt.Sprintf("cannot change status %s -> %s", cur, in.Status))
		return
	}
	if _, err := tx.ExecContext(ctx, `UPDATE orders SET status=$1, updated_at=now() WHERE id=$2`, in.Status, id); err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	ev := Event{EventID: newEventID(), Type: "order.status_changed", OrderID: id, ShopID: shopID(r),
		TrackingCode: code, Status: in.Status, CustomerPhone: phone, BouquetName: bouquet, At: time.Now().UTC()}
	if err := a.publish(ctx, ev); err != nil {
		publishErrors.Inc(ev.Type)
		a.log.Error("publish failed, status change rolled back", "err", err)
		platform.Error(w, http.StatusServiceUnavailable, "message broker unavailable, try again later")
		return
	}
	if err := tx.Commit(); err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "database error")
		return
	}
	statusChanges.Inc(in.Status)
	platform.JSON(w, http.StatusOK, map[string]any{"id": id, "status": in.Status})
}

// ---------- helpers ----------

// newTrackingCode — 10 символов без похожих (0/O, 1/I), криптостойкий генератор.
func newTrackingCode() string {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, 10)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}

func newEventID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
