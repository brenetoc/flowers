// auth-service: пользователи, роли и права (RBAC), вход по паролю, сессии в Redis.
//
// Токен сессии — 32 случайных байта. В Redis хранится только sha256 от токена,
// поэтому утечка Redis не даёт готовых токенов. Выход из системы и блокировка
// пользователя мгновенно отзывают его сессии.
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"

	"flowers/internal/platform"
)

const (
	sessionTTL      = 8 * time.Hour
	maxLoginFails   = 5
	loginFailWindow = 15 * time.Minute
	minPasswordLen  = 10
)

var (
	usernameRe = regexp.MustCompile(`^[a-z0-9_.-]{3,32}$`)
	roleNameRe = regexp.MustCompile(`^[a-z_]{3,32}$`)

	loginTotal = platform.NewCounter("flowers_auth_logins_total", "Попытки входа по результату", "result")
	// dummyHash — чтобы время ответа для несуществующего пользователя совпадало с неверным паролем.
	dummyHash, _ = platform.HashPassword("dummy-password-for-timing")
)

type User struct {
	ID          int64      `json:"id"`
	Username    string     `json:"username"`
	Role        string     `json:"role"`
	ShopID      *int64     `json:"shop_id"`
	IsActive    bool       `json:"is_active"`
	CreatedAt   time.Time  `json:"created_at"`
	LastLoginAt *time.Time `json:"last_login_at"`
	Permissions []string   `json:"permissions,omitempty"`
}

type app struct {
	db  *sql.DB
	rdb *redis.Client
	log *slog.Logger
}

func main() {
	log := platform.Logger("auth")
	ctx, stop := platform.SignalContext()
	defer stop()

	db, err := platform.OpenDB(ctx, platform.Env("DATABASE_URL", "postgres://flowers:flowers@pgpool:5432/flowers?sslmode=disable"), log)
	if err != nil {
		log.Error("db", "err", err)
		return
	}
	defer db.Close()
	rdb := redis.NewClient(&redis.Options{
		Addr: platform.Env("REDIS_ADDR", "redis:6379"), Password: platform.Env("REDIS_PASSWORD", ""),
		DialTimeout: 2 * time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second,
	})
	defer rdb.Close()

	a := &app{db: db, rdb: rdb, log: log}
	a.bootstrap(ctx)

	r := platform.NewRouter("auth", func(ctx context.Context) error {
		if err := db.PingContext(ctx); err != nil {
			return fmt.Errorf("postgres: %w", err)
		}
		return rdb.Ping(ctx).Err()
	})
	r.Post("/auth/login", a.login)
	r.Post("/auth/logout", a.logout)
	r.Get("/auth/me", a.me)
	r.Get("/internal/verify", a.verify)

	// Администрирование. Право доступа к маршруту проверяет gateway (users:manage или staff:manage),
	// а границы действий (свой магазин, только флористы) — этот сервис.
	r.Route("/admin", func(r chi.Router) {
		r.Get("/users", a.listUsers)
		r.Post("/users", a.createUser)
		r.Patch("/users/{id}", a.updateUser)
		r.Get("/roles", a.listRoles)
		r.Post("/roles", a.createRole)
		r.Put("/roles/{name}/permissions", a.setRolePermissions)
		r.Get("/permissions", a.listPermissions)
	})

	platform.Serve(ctx, platform.Env("HTTP_ADDR", ":8080"), r, log)
}

// ---------- bootstrap ----------

// bootstrap создаёт администратора и (если задан DEMO_PASSWORD) демо-пользователей магазинов.
func (a *app) bootstrap(ctx context.Context) {
	type seed struct {
		name, role string
		shop       int64
		pass       string
	}
	admin := platform.Env("ADMIN_PASSWORD", "")
	demo := platform.Env("DEMO_PASSWORD", "")
	seeds := []seed{{"admin", "platform_admin", 0, admin}}
	if demo != "" {
		seeds = append(seeds,
			seed{"arbat_owner", "shop_owner", 1, demo},
			seed{"arbat_florist", "florist", 1, demo},
			seed{"sokol_owner", "shop_owner", 2, demo},
			seed{"taganka_owner", "shop_owner", 3, demo},
			seed{"yugozapad_owner", "shop_owner", 4, demo},
		)
	}
	for _, s := range seeds {
		if len(s.pass) < minPasswordLen {
			a.log.Error("bootstrap: password too short or empty, user skipped", "user", s.name, "min_len", minPasswordLen)
			continue
		}
		var exists bool
		if err := a.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE username=$1)`, s.name).Scan(&exists); err != nil {
			a.log.Error("bootstrap", "err", err)
			return
		}
		if exists {
			continue
		}
		hash, _ := platform.HashPassword(s.pass)
		var shop any
		if s.shop > 0 {
			shop = s.shop
		}
		if _, err := a.db.ExecContext(ctx, `INSERT INTO users (username, password_hash, role, shop_id) VALUES ($1,$2,$3,$4)
			ON CONFLICT (username) DO NOTHING`, s.name, hash, s.role, shop); err != nil {
			a.log.Error("bootstrap insert", "user", s.name, "err", err)
			continue
		}
		a.log.Info("bootstrap: user created", "user", s.name, "role", s.role)
	}
}

// ---------- сессии ----------

func hashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

func newToken() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func bearer(r *http.Request) string {
	t, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return ""
	}
	return strings.TrimSpace(t)
}

func (a *app) loadUser(ctx context.Context, id int64) (*User, error) {
	u := &User{}
	err := a.db.QueryRowContext(ctx, `
		SELECT u.id, u.username, u.role, u.shop_id, u.is_active, u.created_at, u.last_login_at,
		       COALESCE(array_agg(rp.permission ORDER BY rp.permission) FILTER (WHERE rp.permission IS NOT NULL), '{}')
		FROM users u LEFT JOIN role_permissions rp ON rp.role = u.role
		WHERE u.id = $1
		GROUP BY u.id`, id).
		Scan(&u.ID, &u.Username, &u.Role, &u.ShopID, &u.IsActive, &u.CreatedAt, &u.LastLoginAt, pq.Array(&u.Permissions))
	if err != nil {
		return nil, err
	}
	return u, nil
}

// revokeSessions удаляет все сессии пользователя (при блокировке, смене пароля или роли).
func (a *app) revokeSessions(ctx context.Context, userID int64) {
	key := fmt.Sprintf("user_sessions:%d", userID)
	hashes, _ := a.rdb.SMembers(ctx, key).Result()
	pipe := a.rdb.TxPipeline()
	for _, h := range hashes {
		pipe.Del(ctx, "sess:"+h)
	}
	pipe.Del(ctx, key)
	_, _ = pipe.Exec(ctx)
	a.log.Info("sessions revoked", "user_id", userID, "count", len(hashes))
}

// ---------- вход / выход ----------

func (a *app) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	ctx := r.Context()
	ip := platform.ClientIP(r)

	// Защита от перебора: не больше maxLoginFails неудач на логин за 15 минут.
	failKey := "loginfail:" + in.Username
	if n, _ := a.rdb.Get(ctx, failKey).Int(); n >= maxLoginFails {
		loginTotal.Inc("locked")
		a.log.Warn("auth locked", "username", in.Username, "client_ip", ip, "fails", n)
		platform.Error(w, http.StatusTooManyRequests, "too many failed attempts, try again later")
		return
	}

	var (
		id       int64
		hash     string
		isActive bool
	)
	err := a.db.QueryRowContext(ctx, `SELECT id, password_hash, is_active FROM users WHERE username=$1`, in.Username).
		Scan(&id, &hash, &isActive)
	if errors.Is(err, sql.ErrNoRows) {
		hash = dummyHash
	} else if err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	ok, _ := platform.CheckPassword(in.Password, hash)
	if !ok || err != nil || !isActive {
		n, _ := a.rdb.Incr(ctx, failKey).Result()
		a.rdb.Expire(ctx, failKey, loginFailWindow)
		loginTotal.Inc("failed")
		reason := "bad credentials"
		if ok && err == nil && !isActive {
			reason = "user disabled"
		}
		a.log.Warn("auth failed", "username", in.Username, "client_ip", ip, "fails", n, "reason", reason)
		platform.Error(w, http.StatusUnauthorized, "invalid username or password")
		return
	}

	a.rdb.Del(ctx, failKey)
	token := newToken()
	th := hashToken(token)
	pipe := a.rdb.TxPipeline()
	pipe.Set(ctx, "sess:"+th, id, sessionTTL)
	pipe.SAdd(ctx, fmt.Sprintf("user_sessions:%d", id), th)
	pipe.Expire(ctx, fmt.Sprintf("user_sessions:%d", id), sessionTTL)
	if _, err := pipe.Exec(ctx); err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "session store unavailable")
		return
	}
	_, _ = a.db.ExecContext(ctx, `UPDATE users SET last_login_at=now() WHERE id=$1`, id)
	u, _ := a.loadUser(ctx, id)
	loginTotal.Inc("success")
	a.log.Info("auth success", "username", in.Username, "user_id", id, "client_ip", ip)
	platform.JSON(w, http.StatusOK, map[string]any{
		"token": token, "expires_at": time.Now().Add(sessionTTL).UTC(), "user": u,
	})
}

func (a *app) logout(w http.ResponseWriter, r *http.Request) {
	t := bearer(r)
	if t == "" {
		platform.Error(w, http.StatusUnauthorized, "missing bearer token")
		return
	}
	th := hashToken(t)
	ctx := r.Context()
	if id, err := a.rdb.Get(ctx, "sess:"+th).Int64(); err == nil {
		a.rdb.SRem(ctx, fmt.Sprintf("user_sessions:%d", id), th)
	}
	a.rdb.Del(ctx, "sess:"+th)
	w.WriteHeader(http.StatusNoContent)
}

func (a *app) me(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.Header.Get("X-User-ID"), 10, 64)
	if err != nil {
		platform.Error(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	u, err := a.loadUser(r.Context(), id)
	if err != nil {
		platform.Error(w, http.StatusNotFound, "user not found")
		return
	}
	platform.JSON(w, http.StatusOK, u)
}

// verify — для gateway: по sha256(token) возвращает пользователя и его права.
func (a *app) verify(w http.ResponseWriter, r *http.Request) {
	th := strings.ToLower(r.URL.Query().Get("token_hash"))
	if len(th) != 64 {
		platform.Error(w, http.StatusBadRequest, "token_hash required")
		return
	}
	ctx := r.Context()
	id, err := a.rdb.Get(ctx, "sess:"+th).Int64()
	if errors.Is(err, redis.Nil) {
		platform.Error(w, http.StatusUnauthorized, "session expired or revoked")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "session store unavailable")
		return
	}
	u, err := a.loadUser(ctx, id)
	if err != nil || !u.IsActive {
		platform.Error(w, http.StatusUnauthorized, "user disabled")
		return
	}
	platform.JSON(w, http.StatusOK, u)
}

// ---------- администрирование ----------

type actor struct {
	id     int64
	role   string
	shopID int64
	perms  map[string]bool
}

func actorFrom(r *http.Request) (*actor, bool) {
	id, err := strconv.ParseInt(r.Header.Get("X-User-ID"), 10, 64)
	if err != nil || id <= 0 {
		return nil, false
	}
	a := &actor{id: id, role: r.Header.Get("X-Role"), perms: map[string]bool{}}
	a.shopID, _ = strconv.ParseInt(r.Header.Get("X-Shop-ID"), 10, 64)
	for _, p := range strings.Split(r.Header.Get("X-Permissions"), ",") {
		if p = strings.TrimSpace(p); p != "" {
			a.perms[p] = true
		}
	}
	return a, true
}

func (a *app) listUsers(w http.ResponseWriter, r *http.Request) {
	act, ok := actorFrom(r)
	if !ok {
		platform.Error(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	q := `SELECT id, username, role, shop_id, is_active, created_at, last_login_at FROM users`
	var args []any
	switch {
	case act.perms["users:manage"]:
	case act.perms["staff:manage"] && act.shopID > 0:
		q += ` WHERE shop_id = $1`
		args = append(args, act.shopID)
	default:
		platform.Error(w, http.StatusForbidden, "forbidden")
		return
	}
	rows, err := a.db.QueryContext(r.Context(), q+` ORDER BY id`, args...)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	defer rows.Close()
	list := []User{}
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.ShopID, &u.IsActive, &u.CreatedAt, &u.LastLoginAt); err != nil {
			platform.Error(w, http.StatusInternalServerError, "db error")
			return
		}
		list = append(list, u)
	}
	platform.JSON(w, http.StatusOK, list)
}

func (a *app) roleInfo(ctx context.Context, role string) (exists, needsShop bool, err error) {
	err = a.db.QueryRowContext(ctx, `SELECT needs_shop FROM roles WHERE name=$1`, role).Scan(&needsShop)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	return err == nil, needsShop, err
}

func (a *app) createUser(w http.ResponseWriter, r *http.Request) {
	act, ok := actorFrom(r)
	if !ok {
		platform.Error(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
		ShopID   *int64 `json:"shop_id"`
	}
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	in.Username = strings.ToLower(strings.TrimSpace(in.Username))
	if !usernameRe.MatchString(in.Username) {
		platform.Error(w, http.StatusBadRequest, "username: 3-32 chars a-z 0-9 _ . -")
		return
	}
	if len(in.Password) < minPasswordLen {
		platform.Error(w, http.StatusBadRequest, fmt.Sprintf("password must be at least %d chars", minPasswordLen))
		return
	}
	// Владелец магазина может создавать только флористов своего магазина.
	if !act.perms["users:manage"] {
		if !act.perms["staff:manage"] || act.shopID == 0 {
			platform.Error(w, http.StatusForbidden, "forbidden")
			return
		}
		if in.Role != "florist" {
			platform.Error(w, http.StatusForbidden, "shop owner can create only florists")
			return
		}
		in.ShopID = &act.shopID
	}
	exists, needsShop, err := a.roleInfo(r.Context(), in.Role)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	if !exists {
		platform.Error(w, http.StatusBadRequest, "unknown role")
		return
	}
	if needsShop && in.ShopID == nil {
		platform.Error(w, http.StatusBadRequest, "role requires shop_id")
		return
	}
	if !needsShop {
		in.ShopID = nil
	}
	hash, _ := platform.HashPassword(in.Password)
	var id int64
	err = a.db.QueryRowContext(r.Context(), `
		INSERT INTO users (username, password_hash, role, shop_id, created_by) VALUES ($1,$2,$3,$4,$5) RETURNING id`,
		in.Username, hash, in.Role, in.ShopID, act.id).Scan(&id)
	var pqErr *pq.Error
	if errors.As(err, &pqErr) && pqErr.Code == "23505" {
		platform.Error(w, http.StatusConflict, "username already exists")
		return
	}
	if errors.As(err, &pqErr) && pqErr.Code == "23503" {
		platform.Error(w, http.StatusBadRequest, "shop not found")
		return
	}
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	a.log.Info("user created", "actor_id", act.id, "user_id", id, "username", in.Username, "role", in.Role)
	u, _ := a.loadUser(r.Context(), id)
	platform.JSON(w, http.StatusCreated, u)
}

func (a *app) updateUser(w http.ResponseWriter, r *http.Request) {
	act, ok := actorFrom(r)
	if !ok {
		platform.Error(w, http.StatusUnauthorized, "not authenticated")
		return
	}
	id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid id")
		return
	}
	var in struct {
		Role     *string `json:"role"`
		IsActive *bool   `json:"is_active"`
		Password *string `json:"password"`
		ShopID   *int64  `json:"shop_id"`
	}
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	ctx := r.Context()
	target, err := a.loadUser(ctx, id)
	if err != nil {
		platform.Error(w, http.StatusNotFound, "user not found")
		return
	}
	if id == act.id && (in.Role != nil || (in.IsActive != nil && !*in.IsActive)) {
		platform.Error(w, http.StatusBadRequest, "you cannot change your own role or disable yourself")
		return
	}
	if !act.perms["users:manage"] {
		// Владелец: только флористы своего магазина, роль менять нельзя.
		if !act.perms["staff:manage"] || target.ShopID == nil || *target.ShopID != act.shopID || target.Role != "florist" {
			platform.Error(w, http.StatusNotFound, "user not found")
			return
		}
		if in.Role != nil || in.ShopID != nil {
			platform.Error(w, http.StatusForbidden, "shop owner cannot change roles")
			return
		}
	}
	role, shop := target.Role, target.ShopID
	if in.Role != nil {
		role = *in.Role
	}
	if in.ShopID != nil {
		shop = in.ShopID
	}
	exists, needsShop, err := a.roleInfo(ctx, role)
	if err != nil || !exists {
		platform.Error(w, http.StatusBadRequest, "unknown role")
		return
	}
	if needsShop && shop == nil {
		platform.Error(w, http.StatusBadRequest, "role requires shop_id")
		return
	}
	if !needsShop {
		shop = nil
	}
	active := target.IsActive
	if in.IsActive != nil {
		active = *in.IsActive
	}
	hashSQL, args := "", []any{role, shop, active, id}
	if in.Password != nil {
		if len(*in.Password) < minPasswordLen {
			platform.Error(w, http.StatusBadRequest, fmt.Sprintf("password must be at least %d chars", minPasswordLen))
			return
		}
		h, _ := platform.HashPassword(*in.Password)
		hashSQL = ", password_hash=$5"
		args = append(args, h)
	}
	if _, err := a.db.ExecContext(ctx, `UPDATE users SET role=$1, shop_id=$2, is_active=$3, updated_at=now()`+hashSQL+` WHERE id=$4`, args...); err != nil {
		platform.Error(w, http.StatusBadRequest, "update failed")
		return
	}
	// Любое изменение прав или пароля — повод отозвать старые сессии.
	if in.Role != nil || in.ShopID != nil || in.Password != nil || (in.IsActive != nil && !*in.IsActive) {
		a.revokeSessions(ctx, id)
	}
	a.log.Info("user updated", "actor_id", act.id, "user_id", id, "role", role, "is_active", active, "password_changed", in.Password != nil)
	u, _ := a.loadUser(ctx, id)
	platform.JSON(w, http.StatusOK, u)
}

type roleOut struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	IsBuiltin   bool     `json:"is_builtin"`
	NeedsShop   bool     `json:"needs_shop"`
	Permissions []string `json:"permissions"`
}

func (a *app) listRoles(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `
		SELECT ro.name, ro.description, ro.is_builtin, ro.needs_shop,
		       COALESCE(array_agg(rp.permission ORDER BY rp.permission) FILTER (WHERE rp.permission IS NOT NULL), '{}')
		FROM roles ro LEFT JOIN role_permissions rp ON rp.role = ro.name
		GROUP BY ro.name ORDER BY ro.name`)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	defer rows.Close()
	list := []roleOut{}
	for rows.Next() {
		var ro roleOut
		if err := rows.Scan(&ro.Name, &ro.Description, &ro.IsBuiltin, &ro.NeedsShop, pq.Array(&ro.Permissions)); err != nil {
			platform.Error(w, http.StatusInternalServerError, "db error")
			return
		}
		list = append(list, ro)
	}
	platform.JSON(w, http.StatusOK, list)
}

func (a *app) listPermissions(w http.ResponseWriter, r *http.Request) {
	rows, err := a.db.QueryContext(r.Context(), `SELECT code, description FROM permissions ORDER BY code`)
	if err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	defer rows.Close()
	type perm struct {
		Code        string `json:"code"`
		Description string `json:"description"`
	}
	list := []perm{}
	for rows.Next() {
		var p perm
		_ = rows.Scan(&p.Code, &p.Description)
		list = append(list, p)
	}
	platform.JSON(w, http.StatusOK, list)
}

func (a *app) setPerms(ctx context.Context, tx *sql.Tx, role string, perms []string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM role_permissions WHERE role=$1`, role); err != nil {
		return err
	}
	for _, p := range perms {
		if _, err := tx.ExecContext(ctx, `INSERT INTO role_permissions (role, permission) VALUES ($1,$2)`, role, p); err != nil {
			return fmt.Errorf("unknown permission %q", p)
		}
	}
	return nil
}

// createRole — новая роль с набором прав (только администратор платформы).
func (a *app) createRole(w http.ResponseWriter, r *http.Request) {
	act, ok := actorFrom(r)
	if !ok || !act.perms["users:manage"] {
		platform.Error(w, http.StatusForbidden, "forbidden")
		return
	}
	var in struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		NeedsShop   bool     `json:"needs_shop"`
		Permissions []string `json:"permissions"`
	}
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	if !roleNameRe.MatchString(in.Name) || strings.TrimSpace(in.Description) == "" {
		platform.Error(w, http.StatusBadRequest, "name: 3-32 chars a-z and _, description required")
		return
	}
	// Нельзя создать роль, раздающую управление пользователями: это право только у platform_admin.
	for _, p := range in.Permissions {
		if p == "users:manage" {
			platform.Error(w, http.StatusForbidden, "users:manage can not be granted to custom roles")
			return
		}
	}
	ctx := r.Context()
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "db unavailable")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	if _, err := tx.ExecContext(ctx, `INSERT INTO roles (name, description, needs_shop) VALUES ($1,$2,$3)`, in.Name, in.Description, in.NeedsShop); err != nil {
		platform.Error(w, http.StatusConflict, "role already exists")
		return
	}
	if err := a.setPerms(ctx, tx, in.Name, in.Permissions); err != nil {
		platform.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	a.log.Info("role created", "actor_id", act.id, "role", in.Name, "permissions", strings.Join(in.Permissions, ","))
	w.WriteHeader(http.StatusCreated)
}

// setRolePermissions — заменить набор прав роли (встроенную platform_admin менять нельзя).
func (a *app) setRolePermissions(w http.ResponseWriter, r *http.Request) {
	act, ok := actorFrom(r)
	if !ok || !act.perms["users:manage"] {
		platform.Error(w, http.StatusForbidden, "forbidden")
		return
	}
	role := chi.URLParam(r, "name")
	if role == "platform_admin" {
		platform.Error(w, http.StatusForbidden, "platform_admin permissions are fixed")
		return
	}
	var in struct {
		Permissions []string `json:"permissions"`
	}
	if err := platform.Decode(r, &in); err != nil {
		platform.Error(w, http.StatusBadRequest, "invalid json")
		return
	}
	for _, p := range in.Permissions {
		if p == "users:manage" {
			platform.Error(w, http.StatusForbidden, "users:manage can not be granted")
			return
		}
	}
	ctx := r.Context()
	if exists, _, _ := a.roleInfo(ctx, role); !exists {
		platform.Error(w, http.StatusNotFound, "role not found")
		return
	}
	tx, err := a.db.BeginTx(ctx, nil)
	if err != nil {
		platform.Error(w, http.StatusServiceUnavailable, "db unavailable")
		return
	}
	defer tx.Rollback() //nolint:errcheck
	if err := a.setPerms(ctx, tx, role, in.Permissions); err != nil {
		platform.Error(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := tx.Commit(); err != nil {
		platform.Error(w, http.StatusInternalServerError, "db error")
		return
	}
	a.log.Info("role permissions changed", "actor_id", act.id, "role", role, "permissions", strings.Join(in.Permissions, ","))
	w.WriteHeader(http.StatusNoContent)
}
