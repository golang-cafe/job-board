package developer

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	_ "github.com/lib/pq"
)

func TestProfileCVPostgres(t *testing.T) {
	dsn := os.Getenv("JOB_TEST_DSN")
	if dsn == "" {
		t.Skip("set JOB_TEST_DSN to run the PostgreSQL CV test")
	}
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	// Keep the repository on the session that owns the temporary tables.
	db.SetMaxOpenConns(1)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = db.ExecContext(ctx, `
		SET search_path TO pg_temp;
		SET TIME ZONE 'Asia/Tokyo';
		CREATE TEMP TABLE users (id text PRIMARY KEY, email text, user_type text);
		CREATE TEMP TABLE developer_profile (id text PRIMARY KEY, email text, cv bytea, updated_at timestamp);
		CREATE TEMP TABLE recruiter_profile (email text, plan_expired_at timestamp);
		CREATE TEMP TABLE developer_profile_cv_download (
			developer_profile_id text NOT NULL, cv bytea NOT NULL, user_id text NOT NULL,
			downloaded_at timestamptz NOT NULL DEFAULT now()
		);
		INSERT INTO developer_profile (id, email) VALUES ('profile', 'owner@example.com');
		INSERT INTO users VALUES
			('owner', 'owner@example.com', 'developer'),
			('other', 'other@example.com', 'developer'),
			('active', 'active@example.com', 'recruiter'),
			('expired', 'expired@example.com', 'recruiter'),
			('no-plan', 'none@example.com', 'recruiter'),
			('admin', 'owner@example.com', 'admin');
		INSERT INTO recruiter_profile VALUES
			('active@example.com', (now() AT TIME ZONE 'UTC') + interval '1 hour'),
			('expired@example.com', (now() AT TIME ZONE 'UTC') - interval '1 hour');
	`)
	if err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	deny := func(profile, user string) {
		t.Helper()
		if got, err := repo.DownloadCV(ctx, profile, user); err != sql.ErrNoRows || got != nil {
			t.Fatalf("download %s by %s: got %q, %v, want no rows", profile, user, got, err)
		}
	}
	deny("profile", "active") // No upload yet.
	first, second := []byte("%PDF-1.7\n\x00\xff\n%%EOF"), []byte("%PDF-1.7\nversion 2\n%%EOF")
	if err := repo.SaveCV(ctx, "profile", "owner", first); err != nil {
		t.Fatal(err)
	}
	for _, user := range []string{"other", "admin"} {
		if err := repo.SaveCV(ctx, "profile", user, second); err != sql.ErrNoRows {
			t.Fatalf("upload by %s: got %v, want no rows", user, err)
		}
	}
	deny("missing", "admin")
	for _, user := range []string{"owner", "other", "expired", "no-plan", "unknown"} {
		deny("profile", user)
	}
	var start time.Time
	var count int
	if err := db.QueryRowContext(ctx, "SELECT now(), count(*) FROM developer_profile_cv_download").Scan(&start, &count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("denied downloads created %d records", count)
	}
	if got, err := repo.DownloadCV(ctx, "profile", "active"); err != nil || !bytes.Equal(got, first) {
		t.Fatalf("active recruiter: got %q, %v, want first CV", got, err)
	}
	if err := repo.SaveCV(ctx, "profile", "owner", second); err != nil {
		t.Fatal(err)
	}
	if got, err := repo.DownloadCV(ctx, "profile", "admin"); err != nil || !bytes.Equal(got, second) {
		t.Fatalf("admin: got %q, %v, want replacement CV", got, err)
	}
	// The replacement separates the two download windows on the database clock.
	var changed time.Time
	err = db.QueryRowContext(ctx, "SELECT updated_at::timestamptz FROM developer_profile WHERE id = 'profile'").Scan(&changed)
	if err != nil {
		t.Fatal(err)
	}
	var original, replacement int
	err = db.QueryRowContext(ctx, `
		SELECT count(*),
			count(*) FILTER (WHERE developer_profile_id = 'profile' AND user_id = 'active'
				AND cv = $1 AND downloaded_at BETWEEN $3 AND $4),
			count(*) FILTER (WHERE developer_profile_id = 'profile' AND user_id = 'admin'
				AND cv = $2 AND downloaded_at BETWEEN $4 AND now())
		FROM developer_profile_cv_download`,
		first, second, start, changed).Scan(&count, &original, &replacement)
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || original != 1 || replacement != 1 {
		t.Fatalf("download snapshots: total=%d original=%d replacement=%d", count, original, replacement)
	}
}
