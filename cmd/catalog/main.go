// catalog-service: магазины, поиск ближайших (Redis GEO), букеты (CRUD + кеш в Redis),
// проверка API-токенов магазинов для gateway.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"

	"flowers/internal/platform"
)

const (
	geoKey       = "geo:shops"
	bouquetsTTL  = 60 * time.Second
	authTTL      = 5 * time.Minute
	maxSearchKm  = 30.0
	defaultRadKm = 15.0
)

type Shop struct {
	ID               int64   `json:"id"`
	Name             string  `json:"name"`
	Address          string  `json:"address"`
	Lat              float64 `json:"lat"`
	Lon              float64 `json:"lon"`
	DeliveryRadiusKm float64 `json:"delivery_radius_km"`
	DistanceKm       float64 `json:"distance_km,omitempty"`
}

type Bouquet struct {
	ID          int64     `json:"id"`
	ShopID      int64     `json:"shop_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	PriceRub    int       `json:"price_rub"`
	InStock     bool      `json:"in_stock"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type app struct {
	db  *sql.DB
	rdb *redis.Client
	log *slog.Logger
}

func main() {
	log := platform.Logger("catalog")
	ctx, stop := platform.SignalContext()
	defer stop()

	db, err := platform.OpenDB(ctx, platform.Env("DATABASE_URL", "postgres://flowers:flowers@pgpool:5432/flowers?sslmode=disable"), log)
	if err != nil {
		log.Error("db", "err", err)
		return
	}
	defer db.Close()

	rdb := redis.NewClient(&redis.Options{
		Addr:        platform.Env("REDIS_ADDR", "redis:6379"),
		Password:    platform.Env("REDIS_PASSWORD", ""),
		DialTimeout: 2 * time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
	})
	defer rdb.Close()

	a := &app{db: db, rdb: rdb, log: log}
	if err := a.rebuildGeoIndex(ctx); err != nil {
		log.Warn("initial geo index build failed (will retry lazily)", "err", err)
	}

	r := platform.NewRouter("catalog", func(ctx context.Context) error {
		if err := db.PingContext(ctx); err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		if err := rdb.Ping(ctx).Err(); err != nil {
			return fmt.Errorf("redis: %w", err)
		}
		return nil
	})

	// Публичные эндпоинты (для покупателя).
	r.Get("/shops/nearby", a.nearby)
	r.Get("/shops/{id}", a.getShop)
	r.Get("/shops/{id}/bouquets", a.shopBouquets)

	// Внутренние эндпоинты (gateway и order-service; наружу gateway их не отдаёт).
	r.Get("/internal/auth", a.auth)
	r.Get("/internal/bouquets/{id}", a.internalBouquet)

	// Кабинет магазина: X-Shop-ID проставляет gateway после проверки токена.
	r.Route("/my", func(r chi.Router) {
		r.Use(requireShop)
		r.Get("/shop", a.myShop)
		r.Get("/bouquets", a.myBouquets)
		r.Post("/bouquets", a.createBouquet)
		r.Put("/bouquets/{id}", a.updateBouquet)
		r.Delete("/bouquets/{id}", a.deleteBouquet)
	})

	platform.Serve(ctx, platform.Env("HTTP_ADDR", ":8080"), r, log)
}

// ---------- магазины и гео-поиск ----------

func (a *app) loadShops(ctx context.Context, ids []int64) ([]Shop, error) {
	q := `SELECT id, name, address, lat, lon, delivery_radius_km FROM shops WHERE is_active`
	args := []any{}
	if ids != nil {
		q += ` AND id = ANY($1)`
		args = append(args, pq.Array(ids))
	}
	rows, err := a.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var res []Shop
	for rows.Next() {
		var s Shop
		if err := rows.Scan(&s.ID, &s.Name, &s.Address, &s.Lat, &s.Lon, &s.DeliveryRadiusKm); err != nil {
			return nil, err
		}
		res = append(res, s)
	}
	return res, rows.Err()
}

// rebuildGeoIndex перестраивает GEO-индекс в Redis из Postgres (источник правды — БД).
func (a *app) rebuildGeoIndex(ctx context.Context) error {
	shops, err := a.loadShops(ctx, nil)
	if err != nil {
		return err
	}
	pipe := a.rdb.TxPipeline()
	pipe.Del(ctx, geoKey)
	for _, s := range shops {
		pipe.GeoAdd(ctx, geoKey, &redis.GeoLocation{Name: strconv.FormatInt(s.ID, 10), Longitude: s.Lon, Latitude: s.Lat})
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	a.log.Info("geo index rebuilt", "shops", len(shops))
	return nil
}

func (a *app) nearby(w http.ResponseWriter, r *http.Request) {
	lat, err1 := strconv.ParseFloat(r.URL.Query().Get("lat"), 64)
	lon, err2 := strconv.ParseFloat(r.URL.Query().Get("lon"), 64)
	if err1 != nil || err2 != nil || !platform.ValidCoords(lat, lon) {
		platform.Error(w, http.StatusBadRequest, "lat/lon are required")
		return
	}
	radius := defaultRadKm
	if v, err := strconv.ParseFloat(r.URL.Query().Get("radius_km"), 64); err == nil && v > 0 && v <= maxSearchKm {
		radius = v
	}
	ctx := r.Context()

	source := "redis"
	shops, err := a.nearbyRedis(ctx, lat, lon, radius)
	if err != nil {
		// Redis недоступен — деградируем до расчёта по БД, но сервис продолжает работать.
		a.log.Warn("redis geo search failed, falling back to postgres", "err", err)
		source = "postgres"
		shops, err = a.nearbyDB(ctx, lat, lon, radius)
		if err != nil {
			platform.Error(w, http.StatusInternalServerError, "db error")
			return
		}
	}

	// Оставляем только магазины, которые реально доставляют в эту точку.
	res := make([]Shop, 0, len(shops))
	for _, s := range shops {
		if s.DistanceKm <= s.DeliveryRadiusKm {
			res = append(res, s)
		}
	}
	w.Header().Set("X-Geo-Source", source)
	platform.JSON(w, http.StatusOK, res)
}

func (a *app) nearbyRedis(ctx context.Context, lat, lon, radius float64) ([]Shop, error) {
	n, err := a.rdb.Exists(ctx, geoKey).Result()
	if err != nil {
		return nil, err
	}
	if n == 0 {
		a.log.Info("geo index is empty, rebuilding from postgres")
		if err := a.rebuildGeoIndex(ctx); err != nil {
			return nil, err
		}
	}
	locs, err := a.rdb.GeoSearchLocation(ctx, geoKey, &redis.GeoSearchLocationQuery{
		GeoSearchQuery: redis.GeoSearchQuery{Longitude: lon, Latitude: lat, Radius: radius, RadiusUnit: "km", Sort: "ASC"},
		WithDist:       true,
	}).Result()
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(locs))
	dist := map[int64]float64{}
	for _, l := range locs {
		id, _ := strconv.ParseInt(l.Name, 10, 64)
		ids = append(ids, id)
		dist[id] = l.Dist
	}
	if len(ids) == 0 {
		return nil, nil
	}
	shops, err := a.loadShops(ctx, ids)
	if err != nil {
		return nil, err
	}
	for i := range shops {
		shops[i].DistanceKm = round2(dist[shops[i].ID])
	}
	sort.Slice(shops, func(i, j int) bool { return shops[i].DistanceKm < shops[j].DistanceKm })
	return shops, nil
}

func (a *app) nearbyDB(ctx context.Context, lat, lon, radius float64) ([]Shop, error) {
	all, err := a.loadShops(ctx, nil)
	if err != nil {
		return nil, err
	}
	var res []Shop
	for _, s := range all {
		s.DistanceKm = round2(platform.DistanceKm(lat, lon, s.Lat, s.Lon))
		if s.DistanceKm <= radius {
			res = append(res, s)
		}
	}
	sort.Slice(res, func(i, j int) bool { return res[i].DistanceKm < res[j].DistanceKm })
	return res, nil
}

func (a *app) getShop(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	shops, err := a.loadShops(r.Context(), []int64{id})
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	if len(shops) == 0 {
		platform.Error(w, http.StatusNotFound, "shop not found")
		return
	}
	platform.JSON(w, http.StatusOK, shops[0])
}

// ---------- букеты с кешем ----------

func bouquetsKey(shopID int64) string { return fmt.Sprintf("bouquets:shop:%d", shopID) }

func (a *app) queryBouquets(ctx context.Context, shopID int64, onlyInStock bool) ([]Bouquet, error) {
	q := `SELECT id, shop_id, name, description, price_rub, in_stock, updated_at
	      FROM bouquets WHERE shop_id = $1`
	if onlyInStock {
		q += ` AND in_stock`
	}
	q += ` ORDER BY id`
	rows, err := a.db.QueryContext(ctx, q, shopID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	res := []Bouquet{}
	for rows.Next() {
		var b Bouquet
		if err := rows.Scan(&b.ID, &b.ShopID, &b.Name, &b.Description, &b.PriceRub, &b.InStock, &b.UpdatedAt); err != nil {
			return nil, err
		}
		res = append(res, b)
	}
	return res, rows.Err()
}

func (a *app) shopBouquets(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	key := bouquetsKey(id)

	// 1. Пробуем кеш.
	if cached, err := a.rdb.Get(ctx, key).Bytes(); err == nil {
		a.log.Info("cache HIT", "key", key)
		w.Header().Set("X-Cache", "HIT")
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(cached)
		return
	} else if !errors.Is(err, redis.Nil) {
		a.log.Warn("redis get failed", "err", err)
	}

	// 2. Промах — читаем из БД и кладём в кеш.
	a.log.Info("cache MISS", "key", key)
	list, err := a.queryBouquets(ctx, id, true)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	body, _ := json.Marshal(list)
	if err := a.rdb.Set(ctx, key, body, bouquetsTTL).Err(); err != nil {
		a.log.Warn("redis set failed", "err", err)
	}
	w.Header().Set("X-Cache", "MISS")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_, _ = w.Write(body)
}

func (a *app) invalidate(ctx context.Context, shopID int64) {
	if err := a.rdb.Del(ctx, bouquetsKey(shopID)).Err(); err != nil {
		a.log.Warn("cache invalidation failed", "err", err)
		return
	}
	a.log.Info("cache invalidated", "key", bouquetsKey(shopID))
}

// ---------- внутренние ----------

// auth: gateway присылает sha256(token) — сам токен по внутренней сети не ходит.
func (a *app) auth(w http.ResponseWriter, r *http.Request) {
	hash := strings.ToLower(r.URL.Query().Get("token_hash"))
	if len(hash) != 64 {
		platform.Error(w, http.StatusBadRequest, "token_hash required")
		return
	}
	ctx := r.Context()
	key := "auth:" + hash
	if v, err := a.rdb.Get(ctx, key).Int64(); err == nil {
		platform.JSON(w, http.StatusOK, map[string]int64{"shop_id": v})
		return
	}
	var id int64
	err := a.db.QueryRowContext(ctx, `SELECT id FROM shops WHERE api_token_hash = $1 AND is_active`, hash).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		platform.Error(w, http.StatusUnauthorized, "invalid token")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	_ = a.rdb.Set(ctx, key, id, authTTL).Err()
	platform.JSON(w, http.StatusOK, map[string]int64{"shop_id": id})
}

// internalBouquet — для order-service: букет + координаты и радиус магазина.
func (a *app) internalBouquet(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var resp struct {
		Bouquet
		ShopLat          float64 `json:"shop_lat"`
		ShopLon          float64 `json:"shop_lon"`
		DeliveryRadiusKm float64 `json:"delivery_radius_km"`
	}
	err := a.db.QueryRowContext(r.Context(), `
		SELECT b.id, b.shop_id, b.name, b.description, b.price_rub, b.in_stock, b.updated_at,
		       s.lat, s.lon, s.delivery_radius_km
		FROM bouquets b JOIN shops s ON s.id = b.shop_id
		WHERE b.id = $1 AND s.is_active`, id).
		Scan(&resp.ID, &resp.ShopID, &resp.Name, &resp.Description, &resp.PriceRub, &resp.InStock, &resp.UpdatedAt,
			&resp.ShopLat, &resp.ShopLon, &resp.DeliveryRadiusKm)
	if errors.Is(err, sql.ErrNoRows) {
		platform.Error(w, http.StatusNotFound, "bouquet not found")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	platform.JSON(w, http.StatusOK, resp)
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

func (a *app) myShop(w http.ResponseWriter, r *http.Request) {
	shops, err := a.loadShops(r.Context(), []int64{shopID(r)})
	if err != nil || len(shops) == 0 {
		platform.Error(w, http.StatusNotFound, "shop not found")
		return
	}
	platform.JSON(w, http.StatusOK, shops[0])
}

func (a *app) myBouquets(w http.ResponseWriter, r *http.Request) {
	list, err := a.queryBouquets(r.Context(), shopID(r), false)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	platform.JSON(w, http.StatusOK, list)
}

type bouquetInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	PriceRub    int    `json:"price_rub"`
	InStock     *bool  `json:"in_stock"`
}

func (in *bouquetInput) validate() error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 200 {
		return errors.New("name is required (max 200)")
	}
	if len(in.Description) > 2000 {
		return errors.New("description too long")
	}
	if in.PriceRub <= 0 || in.PriceRub > 1_000_000 {
		return errors.New("price_rub must be in 1..1000000")
	}
	if in.InStock == nil {
		t := true
		in.InStock = &t
	}
	return nil
}

func (a *app) createBouquet(w http.ResponseWriter, r *http.Request) {
	var in bouquetInput
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := in.validate(); err != nil {
		platform.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var b Bouquet
	err := a.db.QueryRowContext(r.Context(), `
		INSERT INTO bouquets (shop_id, name, description, price_rub, in_stock)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id, shop_id, name, description, price_rub, in_stock, updated_at`,
		shopID(r), in.Name, in.Description, in.PriceRub, *in.InStock).
		Scan(&b.ID, &b.ShopID, &b.Name, &b.Description, &b.PriceRub, &b.InStock, &b.UpdatedAt)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	a.invalidate(r.Context(), b.ShopID)
	platform.JSON(w, http.StatusCreated, b)
}

func (a *app) updateBouquet(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	var in bouquetInput
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	if err := in.validate(); err != nil {
		platform.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	var b Bouquet
	// shop_id в WHERE — магазин не может изменить чужой букет (защита от IDOR).
	err := a.db.QueryRowContext(r.Context(), `
		UPDATE bouquets SET name=$1, description=$2, price_rub=$3, in_stock=$4, updated_at=now()
		WHERE id=$5 AND shop_id=$6
		RETURNING id, shop_id, name, description, price_rub, in_stock, updated_at`,
		in.Name, in.Description, in.PriceRub, *in.InStock, id, shopID(r)).
		Scan(&b.ID, &b.ShopID, &b.Name, &b.Description, &b.PriceRub, &b.InStock, &b.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		platform.Error(w, http.StatusNotFound, "bouquet not found")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	a.invalidate(r.Context(), b.ShopID)
	platform.JSON(w, http.StatusOK, b)
}

func (a *app) deleteBouquet(w http.ResponseWriter, r *http.Request) {
	id, ok := idParam(w, r)
	if !ok {
		return
	}
	res, err := a.db.ExecContext(r.Context(), `DELETE FROM bouquets WHERE id=$1 AND shop_id=$2`, id, shopID(r))
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	if n, _ := res.RowsAffected(); n == 0 {
		platform.Error(w, http.StatusNotFound, "bouquet not found")
		return
	}
	a.invalidate(r.Context(), shopID(r))
	w.WriteHeader(http.StatusNoContent)
}

// ---------- helpers ----------

func idParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		platform.Error(w, http.StatusBadRequest, "invalid id")
		return 0, false
	}
	return id, true
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }
