// notification-service: читает события заказов из RabbitMQ и сохраняет уведомления.
// В MVP «отправка» — запись в таблицу notifications и в лог (вместо SMS/Telegram).
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"

	"flowers/internal/platform"
)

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

var statusText = map[string]string{
	"assembling": "собирается",
	"delivering": "передан курьеру",
	"done":       "доставлен",
	"cancelled":  "отменён",
}

// render превращает событие в уведомление: кому и что отправить.
func render(ev Event) (recipient, message string, ok bool) {
	switch ev.Type {
	case "order.created":
		return fmt.Sprintf("shop:%d", ev.ShopID),
			fmt.Sprintf("Новый заказ #%d: «%s». Код отслеживания %s.", ev.OrderID, ev.BouquetName, ev.TrackingCode), true
	case "order.status_changed":
		st, known := statusText[ev.Status]
		if !known {
			st = ev.Status
		}
		return "sms:" + maskPhone(ev.CustomerPhone),
			fmt.Sprintf("Ваш заказ %s («%s») %s.", ev.TrackingCode, ev.BouquetName, st), true
	}
	return "", "", false
}

// maskPhone — в логах и уведомлениях не храним телефон целиком.
func maskPhone(p string) string {
	if len(p) < 4 {
		return "****"
	}
	return "***" + p[len(p)-4:]
}

var notificationsSent = platform.NewCounter("flowers_notifications_total", "Обработанные события по типу и результату", "type", "result")

type app struct {
	db  *sql.DB
	mq  *platform.Rabbit
	log *slog.Logger
}

func main() {
	log := platform.Logger("notification")
	ctx, stop := platform.SignalContext()
	defer stop()

	db, err := platform.OpenDB(ctx, platform.Env("DATABASE_URL", "postgres://flowers:flowers@pgpool:5432/flowers?sslmode=disable"), log)
	if err != nil {
		log.Error("db", "err", err)
		return
	}
	defer db.Close()

	a := &app{db: db, mq: platform.NewRabbit(platform.Env("RABBIT_URLS", "amqp://flowers:flowers@rabbit-1:5672/"), log), log: log}
	go a.mq.Consume(ctx, platform.NotificationsQueue, a.handle)

	r := platform.NewRouter("notification", func(ctx context.Context) error { return db.PingContext(ctx) })
	r.Get("/my/notifications", a.myNotifications)
	platform.Serve(ctx, platform.Env("HTTP_ADDR", ":8080"), r, log)
}

func (a *app) handle(ctx context.Context, d amqp.Delivery) error {
	var ev Event
	if err := json.Unmarshal(d.Body, &ev); err != nil {
		a.log.Error("bad message, dropping", "err", err)
		return nil // «ядовитое» сообщение не возвращаем в очередь бесконечно
	}
	recipient, msg, ok := render(ev)
	if !ok {
		a.log.Warn("unknown event type, skipping", "type", ev.Type)
		return nil
	}
	// ON CONFLICT по event_id — идемпотентность: при повторной доставке дубля не будет.
	res, err := a.db.ExecContext(ctx, `
		INSERT INTO notifications (event_id, event_type, order_id, shop_id, recipient, message)
		VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (event_id) DO NOTHING`,
		ev.EventID, ev.Type, ev.OrderID, ev.ShopID, recipient, msg)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		notificationsSent.Inc(ev.Type, "duplicate")
		a.log.Info("duplicate event ignored", "event_id", ev.EventID)
		return nil
	}
	notificationsSent.Inc(ev.Type, "sent")
	a.log.Info("NOTIFY", "to", recipient, "message", msg)
	return nil
}

func (a *app) myNotifications(w http.ResponseWriter, r *http.Request) {
	shopID, err := strconv.ParseInt(r.Header.Get("X-Shop-ID"), 10, 64)
	if err != nil || shopID <= 0 {
		platform.Error(w, http.StatusUnauthorized, "shop identity required")
		return
	}
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT id, event_type, order_id, recipient, message, created_at
		FROM notifications WHERE shop_id = $1 ORDER BY id DESC LIMIT 50`, shopID)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	defer rows.Close()
	type item struct {
		ID        int64     `json:"id"`
		Type      string    `json:"type"`
		OrderID   int64     `json:"order_id"`
		Recipient string    `json:"recipient"`
		Message   string    `json:"message"`
		CreatedAt time.Time `json:"created_at"`
	}
	list := []item{}
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ID, &it.Type, &it.OrderID, &it.Recipient, &it.Message, &it.CreatedAt); err != nil {
			platform.Error(w, http.StatusInternalServerError, "db error")
			return
		}
		list = append(list, it)
	}
	platform.JSON(w, http.StatusOK, list)
}
