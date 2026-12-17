package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// Exchange — topic-exchange для событий заказов.
	Exchange = "orders"
	// NotificationsQueue — quorum-очередь сервиса уведомлений (реплицируется на все ноды).
	NotificationsQueue = "notifications.q"
)

// Rabbit — подключение к кластеру RabbitMQ с автоматическим переподключением
// к следующей живой ноде.
type Rabbit struct {
	urls []string
	log  *slog.Logger

	mu   sync.Mutex
	conn *amqp.Connection
	ch   *amqp.Channel
	next int
}

// NewRabbit принимает список URL через запятую: amqp://u:p@rabbit-1:5672/,amqp://...
func NewRabbit(urlsCSV string, log *slog.Logger) *Rabbit {
	var urls []string
	for _, u := range strings.Split(urlsCSV, ",") {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	return &Rabbit{urls: urls, log: log}
}

// connectLocked перебирает ноды по кругу, пока не подключится.
// Вызывать под r.mu.
func (r *Rabbit) connectLocked() error {
	if r.conn != nil && !r.conn.IsClosed() && r.ch != nil && !r.ch.IsClosed() {
		return nil
	}
	var lastErr error
	for i := 0; i < len(r.urls); i++ {
		u := r.urls[r.next%len(r.urls)]
		r.next++
		conn, err := amqp.DialConfig(u, amqp.Config{Dial: amqp.DefaultDial(3 * time.Second), Heartbeat: 5 * time.Second})
		if err != nil {
			lastErr = err
			r.log.Warn("rabbit dial failed", "url", redact(u), "err", err)
			continue
		}
		ch, err := conn.Channel()
		if err != nil {
			conn.Close()
			lastErr = err
			continue
		}
		if err := ch.Confirm(false); err != nil { // publisher confirms
			conn.Close()
			lastErr = err
			continue
		}
		if err := declareTopology(ch); err != nil {
			conn.Close()
			lastErr = err
			continue
		}
		r.conn, r.ch = conn, ch
		r.log.Info("rabbit connected", "url", redact(u))
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("no rabbit urls configured")
	}
	return lastErr
}

func declareTopology(ch *amqp.Channel) error {
	if err := ch.ExchangeDeclare(Exchange, "topic", true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare exchange: %w", err)
	}
	args := amqp.Table{"x-queue-type": "quorum"}
	if _, err := ch.QueueDeclare(NotificationsQueue, true, false, false, false, args); err != nil {
		return fmt.Errorf("declare queue: %w", err)
	}
	if err := ch.QueueBind(NotificationsQueue, "order.*", Exchange, false, nil); err != nil {
		return fmt.Errorf("bind queue: %w", err)
	}
	return nil
}

// Publish публикует persistent-сообщение и ждёт подтверждения брокера (publisher confirm).
// При ошибке один раз переподключается и пробует снова.
func (r *Rabbit) Publish(ctx context.Context, routingKey string, body []byte) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	var err error
	for attempt := 0; attempt < 2; attempt++ {
		if err = r.connectLocked(); err != nil {
			continue
		}
		var conf *amqp.DeferredConfirmation
		conf, err = r.ch.PublishWithDeferredConfirmWithContext(ctx, Exchange, routingKey, true, false, amqp.Publishing{
			ContentType:  "application/json",
			DeliveryMode: amqp.Persistent,
			Timestamp:    time.Now(),
			Body:         body,
		})
		if err == nil {
			cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			var ok bool
			ok, err = conf.WaitContext(cctx)
			cancel()
			if err == nil && ok {
				return nil
			}
			if err == nil {
				err = errors.New("broker nacked message")
			}
		}
		r.log.Warn("publish failed, reconnecting", "err", err)
		r.closeLocked()
	}
	return fmt.Errorf("publish %s: %w", routingKey, err)
}

func (r *Rabbit) closeLocked() {
	if r.ch != nil {
		_ = r.ch.Close()
	}
	if r.conn != nil {
		_ = r.conn.Close()
	}
	r.ch, r.conn = nil, nil
}

// Ping проверяет, что соединение живо (для /healthz).
func (r *Rabbit) Ping() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.connectLocked()
}

// Consume бесконечно читает очередь, переподключаясь при обрыве.
// handler возвращает nil → ack, ошибку → nack с повторной доставкой.
func (r *Rabbit) Consume(ctx context.Context, queue string, handler func(context.Context, amqp.Delivery) error) {
	for ctx.Err() == nil {
		r.mu.Lock()
		err := r.connectLocked()
		var ch *amqp.Channel
		if err == nil {
			ch, err = r.conn.Channel() // отдельный канал для потребителя
		}
		r.mu.Unlock()
		if err != nil {
			r.log.Warn("consumer connect failed", "err", err)
			sleep(ctx, 2*time.Second)
			continue
		}
		_ = ch.Qos(10, 0, false)
		msgs, err := ch.Consume(queue, "", false, false, false, false, nil)
		if err != nil {
			r.log.Warn("consume failed", "err", err)
			_ = ch.Close()
			r.mu.Lock()
			r.closeLocked()
			r.mu.Unlock()
			sleep(ctx, 2*time.Second)
			continue
		}
		r.log.Info("consuming", "queue", queue)
		r.drain(ctx, msgs, handler)
		_ = ch.Close()
		r.mu.Lock()
		r.closeLocked()
		r.mu.Unlock()
		if ctx.Err() == nil {
			r.log.Warn("consumer channel closed, reconnecting")
			sleep(ctx, time.Second)
		}
	}
}

func (r *Rabbit) drain(ctx context.Context, msgs <-chan amqp.Delivery, handler func(context.Context, amqp.Delivery) error) {
	for {
		select {
		case <-ctx.Done():
			return
		case d, ok := <-msgs:
			if !ok {
				return
			}
			if err := handler(ctx, d); err != nil {
				r.log.Error("handler failed, requeue", "err", err)
				_ = d.Nack(false, true)
				sleep(ctx, time.Second)
				continue
			}
			_ = d.Ack(false)
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// redact убирает пароль из URL для логов.
func redact(u string) string {
	if at := strings.LastIndex(u, "@"); at > 0 {
		if s := strings.Index(u, "://"); s > 0 {
			return u[:s+3] + "***" + u[at:]
		}
	}
	return u
}
