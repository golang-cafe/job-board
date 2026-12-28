package developer

import "context"

// SaveCV replaces the PDF only if the signed-in developer still owns the profile.
func (r *Repository) SaveCV(ctx context.Context, profileID, userID string, pdf []byte) error {
	var id string
	return r.db.QueryRowContext(ctx, `
        UPDATE developer_profile AS d
        SET cv = $3, updated_at = now()
        FROM users AS u
        WHERE d.id = $1 AND u.id = $2 AND u.user_type = 'developer'
          AND d.email = u.email
        RETURNING d.id`, profileID, userID, pdf).Scan(&id)
}

// DownloadCV records and returns the same bytes even if the owner uploads a
// replacement concurrently. A denied or missing download creates no record.
func (r *Repository) DownloadCV(ctx context.Context, profileID, userID string) ([]byte, error) {
	var pdf []byte
	err := r.db.QueryRowContext(ctx, `
        INSERT INTO developer_profile_cv_download (developer_profile_id, cv, user_id)
        SELECT d.id, d.cv, u.id
        FROM developer_profile AS d JOIN users AS u ON u.id = $2
        WHERE d.id = $1 AND d.cv IS NOT NULL
          AND (u.user_type = 'admin' OR (
            u.user_type = 'recruiter' AND EXISTS (
                SELECT 1 FROM recruiter_profile AS r
                WHERE r.email = u.email AND r.plan_expired_at > (now() AT TIME ZONE 'UTC')
            )
          ))
        RETURNING cv`, profileID, userID).Scan(&pdf)
	return pdf, err
}
