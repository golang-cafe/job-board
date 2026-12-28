package handler

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dgrijalva/jwt-go"
	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/email"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
	"github.com/gorilla/mux"
	"github.com/gorilla/sessions"
)

type testCVStore struct {
	profile, actor string
	data           []byte
	err            error
}

func (s *testCVStore) SaveCV(_ context.Context, profile, actor string, data []byte) error {
	s.profile, s.actor, s.data = profile, actor, data
	return s.err
}

func (s *testCVStore) DownloadCV(_ context.Context, profile, actor string) ([]byte, error) {
	s.profile, s.actor = profile, actor
	return s.data, s.err
}

func cvCookie(t *testing.T, svr server.Server, role, actor string) *http.Cookie {
	t.Helper()
	r := httptest.NewRequest("GET", "/", nil)
	w := httptest.NewRecorder()
	sess, err := svr.SessionStore.Get(r, "____gc")
	if err != nil {
		t.Fatal(err)
	}
	claims := middleware.UserJWT{UserID: actor, Email: "test@example.org", Type: role}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(svr.GetJWTSigningKey())
	if err != nil {
		t.Fatal(err)
	}
	sess.Values["jwt"] = token
	if err := sess.Save(r, w); err != nil {
		t.Fatal(err)
	}
	return w.Result().Cookies()[0]
}

func TestDeveloperCV(t *testing.T) {
	svr := server.NewServer(config.Config{JwtSigningKey: []byte("test signing key")}, nil, mux.NewRouter(), nil, email.Client{}, sessions.NewCookieStore([]byte("test cookie key")))
	pdf := []byte("%PDF-1.5\nexample\n%%EOF\n")
	limit := make([]byte, maxCVSize)
	copy(limit, pdf)
	copy(limit[len(limit)-5:], "%%EOF")
	failure := errors.New("store unavailable")
	for _, tc := range []struct {
		name, method, role string
		body               []byte
		err                error
		status             int
	}{
		{"guest upload", "PUT", "", pdf, nil, 401},
		{"guest download", "GET", "", nil, nil, 401},
		{"recruiter upload", "PUT", "recruiter", pdf, nil, 403},
		{"developer download", "GET", "developer", nil, nil, 403},
		{"empty", "PUT", "developer", nil, nil, 400},
		{"wrong signature", "PUT", "developer", []byte("text %%EOF"), nil, 400},
		{"truncated", "PUT", "developer", []byte("%PDF-1.5\n"), nil, 400},
		{"wrong media type", "PUT", "developer", pdf, nil, 415},
		{"too large", "PUT", "developer", make([]byte, maxCVSize+1), nil, 413},
		{"stream too large", "PUT", "developer", make([]byte, maxCVSize+1), nil, 413},
		{"another profile", "PUT", "developer", pdf, sql.ErrNoRows, 403},
		{"failed upload", "PUT", "developer", pdf, failure, 500},
		{"maximum size", "PUT", "developer", limit, nil, 204},
		{"missing", "GET", "recruiter", nil, sql.ErrNoRows, 404},
		{"failed audit", "GET", "admin", nil, failure, 500},
		{"recruiter download", "GET", "recruiter", nil, nil, 200},
		{"admin download", "GET", "admin", nil, nil, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := &testCVStore{err: tc.err}
			if tc.method == "GET" {
				store.data = pdf
			}
			r := httptest.NewRequest(tc.method, "/x/developer/test/cv", bytes.NewReader(tc.body))
			r = mux.SetURLVars(r, map[string]string{"id": "test"})
			if tc.role != "" {
				r.AddCookie(cvCookie(t, svr, tc.role, "actor"))
			}
			if tc.status != 415 {
				r.Header.Set("Content-Type", "application/pdf")
			}
			if tc.name == "stream too large" {
				r.ContentLength = -1
			}
			w := httptest.NewRecorder()
			DeveloperCVHandler(svr, store)(w, r)
			if w.Code != tc.status {
				t.Fatalf("got %d, want %d", w.Code, tc.status)
			}
			if tc.err != nil || w.Code < 300 {
				if store.profile != "test" || store.actor != "actor" {
					t.Fatal("unexpected profile or session user")
				}
			} else if store.actor != "" {
				t.Fatal("rejected request reached the store")
			}
			if w.Code == 204 && !bytes.Equal(store.data, tc.body) {
				t.Fatal("upload changed")
			}
			if w.Code == 200 {
				h := w.Header()
				if !bytes.Equal(w.Body.Bytes(), pdf) || h.Get("Content-Type") != "application/pdf" ||
					h.Get("Content-Disposition") != `attachment; filename="developer-cv.pdf"` ||
					h.Get("Cache-Control") != "private, no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
					t.Fatal("incorrect download")
				}
			} else if w.Body.Len() != 0 {
				t.Fatal("unexpected response data")
			}
		})
	}
}
