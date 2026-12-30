package auth

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// newPreferencesTestDB opens TEST_DATABASE_URL in an isolated schema and
// applies the real system migration. It is skipped unless the variable points
// to a disposable database:
//
//	TEST_DATABASE_URL=postgres://postgres:pass@127.0.0.1:15432/postgres?sslmode=disable \
//	go test ./internal/modules/auth -run TestPreferences -v
func newPreferencesTestDB(t *testing.T) (*sql.DB, *Handler, int64) {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL no seteado: tests de preferencias omitidos")
	}
	const schema = "auth_prefs_test"
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	t.Cleanup(func() { admin.Close() })
	if _, err := admin.Exec(`DROP SCHEMA IF EXISTS ` + schema + ` CASCADE; CREATE SCHEMA ` + schema); err != nil {
		t.Fatalf("reset schema: %v", err)
	}

	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatalf("parse dsn: %v", err)
	}
	q := u.Query()
	q.Set("options", "-csearch_path="+schema)
	u.RawQuery = q.Encode()
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatalf("sql.Open schema: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	raw, err := os.ReadFile("../../../migrations/system/00001_system.sql")
	if err != nil {
		t.Fatalf("migración system: %v", err)
	}
	ddl := string(raw)
	if i := strings.Index(ddl, "-- +goose Down"); i >= 0 {
		ddl = ddl[:i]
	}
	var stmt strings.Builder
	for _, line := range strings.Split(ddl, "\n") {
		line = strings.TrimRight(line, "\r")
		if strings.HasPrefix(strings.TrimSpace(line), "--") || strings.TrimSpace(line) == "" {
			continue
		}
		stmt.WriteString(line + "\n")
	}
	if _, err := db.Exec(stmt.String()); err != nil {
		t.Fatalf("aplicando migración system: %v", err)
	}

	store := NewStore(db)
	user, err := store.CreateUser("pref-test", "hash", "Pref", "Test", "pref-test", "pref@example.com", 3)
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}
	svc := NewService(store, "secret")
	return db, NewHandler(svc), user.ID
}

// preferencesRouter mounts the real handlers behind a middleware that sets the
// authenticated user id, as the API auth middleware does.
func preferencesRouter(h *Handler, userID int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	withUser := func(c *gin.Context) {
		c.Set("userID", userID)
		c.Next()
	}
	r.GET("/user/preferences/notifications", withUser, h.GetNotifications)
	r.PUT("/user/preferences/notifications", withUser, h.UpdateNotifications)
	r.GET("/user/preferences/guide", withUser, h.GetGuide)
	r.PUT("/user/preferences/guide", withUser, h.UpdateGuide)
	r.GET("/user/preferences/theme", withUser, h.GetTheme)
	r.POST("/user/preferences/theme", withUser, h.UpdateTheme)
	r.PUT("/user/profile/avatar", withUser, h.UpdateAvatar)
	r.GET("/auth/profile", withUser, h.GetProfile)
	return r
}

func doPreferencesRequest(t *testing.T, r *gin.Engine, method, path, body string) map[string]any {
	t.Helper()
	var reader *bytes.Reader
	if body != "" {
		reader = bytes.NewReader([]byte(body))
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("%s %s = %d: %s", method, path, w.Code, w.Body.String())
	}
	var res struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("%s %s: respuesta inválida: %v", method, path, err)
	}
	return res.Data
}

// Con preferences vacío, guardar notificaciones debe persistir enabled, GET
// debe devolverlo y la preferencia de la guía no se debe pisar (ni al revés).
func TestPreferencesEmptySaveGetAndNoOverwrite(t *testing.T) {
	db, h, userID := newPreferencesTestDB(t)
	r := preferencesRouter(h, userID)

	// Valores por defecto con preferences vacío.
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/notifications", ""); got["enabled"] != true {
		t.Fatalf("notifications por defecto = %v, se esperaba true", got["enabled"])
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/guide", ""); got["hidden"] != false {
		t.Fatalf("guide por defecto = %v, se esperaba false", got["hidden"])
	}

	// Guardar notificaciones sobre preferences vacío.
	doPreferencesRequest(t, r, http.MethodPut, "/user/preferences/notifications", `{"enabled":false}`)
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/notifications", ""); got["enabled"] != false {
		t.Fatalf("notifications tras guardar false = %v, se esperaba false", got["enabled"])
	}
	assertPrefsJSON(t, db, userID, `{"notifications": {"enabled": false}}`)

	// Guardar guía no debe pisar notificaciones.
	doPreferencesRequest(t, r, http.MethodPut, "/user/preferences/guide", `{"hidden":true}`)
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/guide", ""); got["hidden"] != true {
		t.Fatalf("guide tras guardar true = %v, se esperaba true", got["hidden"])
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/notifications", ""); got["enabled"] != false {
		t.Fatalf("notifications pisada al guardar guide = %v, se esperaba false", got["enabled"])
	}

	// Guardar notificaciones no debe pisar la guía.
	doPreferencesRequest(t, r, http.MethodPut, "/user/preferences/notifications", `{"enabled":true}`)
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/notifications", ""); got["enabled"] != true {
		t.Fatalf("notifications tras guardar true = %v, se esperaba true", got["enabled"])
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/guide", ""); got["hidden"] != true {
		t.Fatalf("guide pisada al guardar notifications = %v, se esperaba true", got["hidden"])
	}
	var prefs string
	if err := db.QueryRow(`SELECT preferences::text FROM users WHERE id = $1`, userID).Scan(&prefs); err != nil {
		t.Fatalf("leer preferences: %v", err)
	}
	if !strings.Contains(prefs, `"guide"`) || !strings.Contains(prefs, `"notifications"`) {
		t.Fatalf("preferences perdió una clave: %s", prefs)
	}
}

// Con preferences vacío, tema y avatar se guardan y se leen por GET. Después
// de guardar guía y notificaciones, volver a guardar tema o avatar no las pisa.
func TestThemeAndAvatarPreferencesEmptySaveGetAndNoOverwrite(t *testing.T) {
	db, h, userID := newPreferencesTestDB(t)
	r := preferencesRouter(h, userID)

	// Valores por defecto del tema con preferences vacío.
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/theme", ""); got["palette"] != "violet" || got["mode"] != "light" {
		t.Fatalf("tema por defecto = %v, se esperaba violet/light", got)
	}

	// Guardar tema sobre preferences vacío y leerlo con GET.
	doPreferencesRequest(t, r, http.MethodPost, "/user/preferences/theme", `{"theme":{"palette":"emerald","mode":"dark"}}`)
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/theme", ""); got["palette"] != "emerald" || got["mode"] != "dark" {
		t.Fatalf("tema tras guardar = %v, se esperaba emerald/dark", got)
	}
	assertPrefsJSON(t, db, userID, `{"theme": {"palette": "emerald", "mode": "dark"}}`)

	// Guardar avatar sobre las mismas preferences y leerlo con GET /auth/profile.
	doPreferencesRequest(t, r, http.MethodPut, "/user/profile/avatar", `{"avatar_file_id":"file-123","avatar_url":"/serve/file-123.png"}`)
	profile := doPreferencesRequest(t, r, http.MethodGet, "/auth/profile", "")
	if profile["avatar_file_id"] != "file-123" || profile["avatar_url"] != "/serve/file-123.png" {
		t.Fatalf("avatar tras guardar = %v/%v, se esperaba file-123//serve/file-123.png", profile["avatar_file_id"], profile["avatar_url"])
	}

	// Ahora guardar guía y notificaciones.
	doPreferencesRequest(t, r, http.MethodPut, "/user/preferences/guide", `{"hidden":true}`)
	doPreferencesRequest(t, r, http.MethodPut, "/user/preferences/notifications", `{"enabled":false}`)

	// Volver a guardar tema no pisa guía ni notificaciones.
	doPreferencesRequest(t, r, http.MethodPost, "/user/preferences/theme", `{"theme":{"palette":"violet","mode":"light"}}`)
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/theme", ""); got["palette"] != "violet" || got["mode"] != "light" {
		t.Fatalf("tema actualizado = %v, se esperaba violet/light", got)
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/guide", ""); got["hidden"] != true {
		t.Fatalf("guide pisada al guardar tema = %v, se esperaba true", got["hidden"])
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/notifications", ""); got["enabled"] != false {
		t.Fatalf("notifications pisada al guardar tema = %v, se esperaba false", got["enabled"])
	}

	// Volver a guardar avatar no pisa tema, guía ni notificaciones.
	doPreferencesRequest(t, r, http.MethodPut, "/user/profile/avatar", `{"avatar_file_id":"file-456","avatar_url":"/serve/file-456.png"}`)
	profile = doPreferencesRequest(t, r, http.MethodGet, "/auth/profile", "")
	if profile["avatar_file_id"] != "file-456" || profile["avatar_url"] != "/serve/file-456.png" {
		t.Fatalf("avatar actualizado = %v/%v, se esperaba file-456//serve/file-456.png", profile["avatar_file_id"], profile["avatar_url"])
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/theme", ""); got["palette"] != "violet" || got["mode"] != "light" {
		t.Fatalf("tema pisado al guardar avatar = %v, se esperaba violet/light", got)
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/guide", ""); got["hidden"] != true {
		t.Fatalf("guide pisada al guardar avatar = %v, se esperaba true", got["hidden"])
	}
	if got := doPreferencesRequest(t, r, http.MethodGet, "/user/preferences/notifications", ""); got["enabled"] != false {
		t.Fatalf("notifications pisada al guardar avatar = %v, se esperaba false", got["enabled"])
	}

	var prefs string
	if err := db.QueryRow(`SELECT preferences::text FROM users WHERE id = $1`, userID).Scan(&prefs); err != nil {
		t.Fatalf("leer preferences: %v", err)
	}
	for _, key := range []string{`"theme"`, `"avatar_file_id"`, `"avatar_url"`, `"guide"`, `"notifications"`} {
		if !strings.Contains(prefs, key) {
			t.Fatalf("preferences perdió %s: %s", key, prefs)
		}
	}
}

func assertPrefsJSON(t *testing.T, db *sql.DB, userID int64, want string) {
	t.Helper()
	var got string
	if err := db.QueryRow(`SELECT preferences::text FROM users WHERE id = $1`, userID).Scan(&got); err != nil {
		t.Fatalf("leer preferences: %v", err)
	}
	// jsonb reordena claves y agrega espacios; se compara el valor semántico.
	var gotVal, wantVal any
	if err := json.Unmarshal([]byte(got), &gotVal); err != nil {
		t.Fatalf("preferences inválidas: %v (%s)", err, got)
	}
	if err := json.Unmarshal([]byte(want), &wantVal); err != nil {
		t.Fatalf("json esperado inválido: %v", err)
	}
	if !reflect.DeepEqual(gotVal, wantVal) {
		t.Fatalf("preferences = %s, se esperaba %s", got, want)
	}
}
