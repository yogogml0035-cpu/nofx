package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"nofx/auth"
	"nofx/manager"
	"nofx/store"

	"github.com/stretchr/testify/require"
)

func TestT13SingleUserRegisterFirstAllowedSecondForbidden(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "t13-register.db")
	st, err := store.New(dbPath)
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })

	origSecret := append([]byte(nil), auth.JWTSecret...)
	auth.SetJWTSecret("t13-register-test-secret-key-0123456789")
	t.Cleanup(func() { auth.JWTSecret = origSecret })

	tm := manager.NewTraderManager()
	srv := NewServer(tm, st, nil, 0)

	postRegister := func(email, password string) (*httptest.ResponseRecorder, map[string]any) {
		body, err := json.Marshal(map[string]string{
			"email": email, "password": password, "lang": "en",
		})
		require.NoError(t, err)
		req := httptest.NewRequest(http.MethodPost, "/api/register", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		srv.router.ServeHTTP(rec, req)
		var parsed map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &parsed)
		return rec, parsed
	}

	initialCount, err := st.User().Count()
	require.NoError(t, err)
	require.Equal(t, 0, initialCount)

	rec1, body1 := postRegister("first@example.com", "Str0ngPass123!")
	require.Equal(t, http.StatusOK, rec1.Code, rec1.Body.String())
	require.NotEmpty(t, body1["token"])
	require.NotEmpty(t, body1["user_id"])

	countAfterFirst, err := st.User().Count()
	require.NoError(t, err)
	require.Equal(t, 1, countAfterFirst)

	u, err := st.User().GetByEmail("first@example.com")
	require.NoError(t, err)
	require.Equal(t, body1["user_id"], u.ID)
	require.NotEmpty(t, u.PasswordHash)
	require.NotEqual(t, "Str0ngPass123!", u.PasswordHash)

	rec2, body2 := postRegister("second@example.com", "Str0ngPass123!")
	require.Equal(t, http.StatusForbidden, rec2.Code, rec2.Body.String())
	require.Equal(t, "System already initialized", body2["error"])

	rec3, _ := postRegister("first@example.com", "AnotherPass123!")
	require.Equal(t, http.StatusForbidden, rec3.Code, rec3.Body.String())

	finalCount, err := st.User().Count()
	require.NoError(t, err)
	require.Equal(t, 1, finalCount, "user table count must remain unchanged after rejected second registration")

	_, err = st.User().GetByEmail("second@example.com")
	require.Error(t, err, "second user row must not exist in database")
}
