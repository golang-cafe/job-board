package handler

import (
	"bytes"
	"database/sql"
	"image"
	"image/jpeg"
	_ "image/jpeg"
	_ "image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dgrijalva/jwt-go"
	"github.com/gorilla/mux"
	"github.com/gorilla/sessions"
	_ "github.com/lib/pq"
	"github.com/nfnt/resize"
	"github.com/segmentio/ksuid"

	"github.com/golang-cafe/job-board/internal/config"
	"github.com/golang-cafe/job-board/internal/database"
	"github.com/golang-cafe/job-board/internal/developer"
	"github.com/golang-cafe/job-board/internal/email"
	"github.com/golang-cafe/job-board/internal/middleware"
	"github.com/golang-cafe/job-board/internal/server"
)

// Integration tests for the backend image blur (#108). They need a
// PostgreSQL database with the site schema loaded and are skipped
// unless JOBBOARD_TEST_DATABASE_URL points at one, e.g.:
//
//	JOBBOARD_TEST_DATABASE_URL=postgres://user:pass@localhost/dbname \
//	    go test -vet=off ./internal/handler/ -run TestRetrieveMedia
func testServer(t *testing.T) (server.Server, *sql.DB, *sessions.CookieStore) {
	t.Helper()
	dsn := os.Getenv("JOBBOARD_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("JOBBOARD_TEST_DATABASE_URL not set, skipping media integration test")
	}
	conn, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Ping(); err != nil {
		t.Fatalf("cannot reach test database: %v", err)
	}
	t.Cleanup(func() { conn.Close() })

	jwtKey := []byte("media-test-jwt-key")
	store := sessions.NewCookieStore([]byte("media-test-session-secret"))
	cfg := config.Config{JwtSigningKey: jwtKey}
	svr := server.NewServer(cfg, conn, mux.NewRouter(), nil, email.Client{}, store)
	return svr, conn, store
}

func insertTestMedia(t *testing.T, conn *sql.DB, raw []byte, mediaType string) string {
	t.Helper()
	id, err := database.SaveMedia(conn, database.Media{Bytes: raw, MediaType: mediaType})
	if err != nil {
		t.Fatalf("save test media: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec(`DELETE FROM image WHERE id = $1`, id)
	})
	return id
}

func insertTestDeveloper(t *testing.T, conn *sql.DB, imageID string) {
	t.Helper()
	id := ksuid.New().String()
	_, err := conn.Exec(
		`INSERT INTO developer_profile (id, email, location, available, linkedin_url, hourly_rate, image_id, slug, created_at, updated_at, skills, name, bio)
		 VALUES ($1, $2, 'Berlin', true, 'https://www.linkedin.com/in/test', 50, $3, $4, NOW(), NOW(), 'Go', 'Test Dev', 'bio')`,
		id, "media-blur-test@example.com", imageID, "media-blur-test-"+id,
	)
	if err != nil {
		t.Fatalf("insert test developer: %v", err)
	}
	t.Cleanup(func() {
		conn.Exec(`DELETE FROM developer_profile WHERE id = $1`, id)
	})
}

func sessionCookie(t *testing.T, store *sessions.CookieStore, jwtKey []byte) *http.Cookie {
	t.Helper()
	claims := middleware.UserJWT{
		Email:       "media-blur-test@example.com",
		IsDeveloper: true,
		CreatedAt:   time.Now(),
		StandardClaims: jwt.StandardClaims{
			ExpiresAt: time.Now().Add(time.Hour).Unix(),
		},
	}
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(jwtKey)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	sess, err := store.Get(req, "____gc")
	if err != nil {
		t.Fatal(err)
	}
	sess.Values["jwt"] = token
	if err := sess.Save(req, rec); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("no session cookie issued")
	}
	return cookies[0]
}

func getMedia(t *testing.T, svr server.Server, devRepo *developer.Repository, mediaID string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	router := mux.NewRouter()
	router.HandleFunc("/x/s/m/{id}", RetrieveMediaPageHandler(svr, devRepo)).Methods(http.MethodGet)
	req := httptest.NewRequest(http.MethodGet, "/x/s/m/"+mediaID+"?w=100&h=100", nil)
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func TestRetrieveMediaBlursDeveloperImageForGuestsOnly(t *testing.T) {
	svr, conn, store := testServer(t)
	devRepo := developer.NewRepository(conn)

	raw, err := os.ReadFile(filepath.Join("..", "imagemeta", "testdata", "face-portrait.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	devImageID := insertTestMedia(t, conn, raw, "image/jpeg")
	insertTestDeveloper(t, conn, devImageID)
	otherImageID := insertTestMedia(t, conn, raw, "image/jpeg")

	// guest requesting a developer profile picture: blurred variant,
	// never the original bytes, and not shared-cacheable
	guest := getMedia(t, svr, devRepo, devImageID, nil)
	if guest.Code != http.StatusOK {
		t.Fatalf("guest status = %d, want 200", guest.Code)
	}
	if bytes.Equal(guest.Body.Bytes(), raw) {
		t.Error("guest received the original image bytes")
	}
	if cc := guest.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Errorf("guest Cache-Control = %q, want private, no-store", cc)
	}
	guestImg, _, err := image.Decode(bytes.NewReader(guest.Body.Bytes()))
	if err != nil {
		t.Fatalf("guest response is not a decodable image: %v", err)
	}
	origImg, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if ratio := pixelDiffRatio(resizeTo(origImg, guestImg.Bounds()), guestImg); ratio < 0.2 {
		t.Errorf("expected blurred guest image to differ substantially from the original, diff ratio %.3f", ratio)
	}

	// logged in user requesting the same URL: the original image
	cookie := sessionCookie(t, store, svr.GetJWTSigningKey())
	loggedIn := getMedia(t, svr, devRepo, devImageID, cookie)
	if loggedIn.Code != http.StatusOK {
		t.Fatalf("logged in status = %d, want 200", loggedIn.Code)
	}
	if bytes.Equal(loggedIn.Body.Bytes(), guest.Body.Bytes()) {
		t.Error("logged in user received the same bytes as the guest (blurred) response")
	}

	// guest requesting an image that is not a developer profile
	// picture: served unmodified
	other := getMedia(t, svr, devRepo, otherImageID, nil)
	if other.Code != http.StatusOK {
		t.Fatalf("other image status = %d, want 200", other.Code)
	}
	otherImg, _, err := image.Decode(bytes.NewReader(other.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	if ratio := pixelDiffRatio(resizeTo(origImg, otherImg.Bounds()), otherImg); ratio > 0.01 {
		t.Errorf("non profile image was modified for a guest, diff ratio %.3f", ratio)
	}
}

func TestValidateProfileImageHasFace(t *testing.T) {
	svr, conn, _ := testServer(t)

	faceRaw, err := os.ReadFile(filepath.Join("..", "imagemeta", "testdata", "face-portrait.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	faceID := insertTestMedia(t, conn, faceRaw, "image/jpeg")
	if verr := validateProfileImageHasFace(svr, faceID); verr != nil {
		t.Errorf("expected face image to pass validation, got %v", verr)
	}

	logoRaw, err := os.ReadFile(filepath.Join("..", "imagemeta", "testdata", "noface-logo.png"))
	if err != nil {
		t.Fatal(err)
	}
	logoID := insertTestMedia(t, conn, logoRaw, "image/png")
	if verr := validateProfileImageHasFace(svr, logoID); verr != errNoFaceInProfileImage {
		t.Errorf("expected errNoFaceInProfileImage for logo image, got %v", verr)
	}

	if verr := validateProfileImageHasFace(svr, "does-not-exist"); verr == nil {
		t.Error("expected error for unknown media id")
	}
}

// resizeTo resizes img to the given bounds and round-trips it
// through a jpeg encode/decode, exactly what the media handler does
// when serving a resized image, so handler output can be compared
// pixel by pixel against the stored original at the served size.
func resizeTo(img image.Image, bounds image.Rectangle) image.Image {
	resized := resize.Resize(uint(bounds.Dx()), uint(bounds.Dy()), img, resize.Lanczos3)
	buf := new(bytes.Buffer)
	if err := jpeg.Encode(buf, resized, nil); err != nil {
		return resized
	}
	roundTripped, _, err := image.Decode(buf)
	if err != nil {
		return resized
	}
	return roundTripped
}

// pixelDiffRatio returns the fraction of pixels that differ by more
// than a small tolerance (2/255 per channel), so jpeg re-encoding
// noise does not count as a difference while a real blur does. Both
// images must have the same bounds.
func pixelDiffRatio(a, b image.Image) float64 {
	bounds := a.Bounds()
	diff, total := 0, 0
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			ar, ag, ab, _ := a.At(x, y).RGBA()
			br, bg, bb, _ := b.At(x, y).RGBA()
			if channelDiff(ar>>8, br>>8) > 2 || channelDiff(ag>>8, bg>>8) > 2 || channelDiff(ab>>8, bb>>8) > 2 {
				diff++
			}
			total++
		}
	}
	if total == 0 {
		return 0
	}
	return float64(diff) / float64(total)
}

func channelDiff(a, b uint32) uint32 {
	if a > b {
		return a - b
	}
	return b - a
}
