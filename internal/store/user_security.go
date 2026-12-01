package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// UserTOTP is a user's TOTP authenticator (table user_totp).
type UserTOTP struct {
	UserID      string
	SecretEnc   string // sealed secret, base64
	ConfirmedAt *time.Time
	LastStep    int64
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// GetUserTOTP returns the user's authenticator, or domain.ErrNotFound.
func (q *Q) GetUserTOTP(ctx context.Context, userID string) (*UserTOTP, error) {
	var (
		t                UserTOTP
		confirmed        sql.NullString
		created, updated string
	)
	err := q.db.QueryRowContext(ctx, `SELECT user_id, secret_enc, confirmed_at, last_step, created_at, updated_at
		FROM user_totp WHERE user_id = ?`, userID).Scan(&t.UserID, &t.SecretEnc, &confirmed, &t.LastStep, &created, &updated)
	if err != nil {
		return nil, mapErr(err, "two-factor authentication")
	}
	t.ConfirmedAt, t.CreatedAt, t.UpdatedAt = parseNullTS(confirmed), parseTS(created), parseTS(updated)
	return &t, nil
}

// PutPendingTOTP stores a new, unconfirmed authenticator for the user,
// replacing a pending one. It fails with domain.ErrConflict when a
// confirmed one exists.
func (q *Q) PutPendingTOTP(ctx context.Context, userID, secretEnc string, now time.Time) error {
	res, err := q.db.ExecContext(ctx, `INSERT INTO user_totp (user_id, secret_enc, confirmed_at, last_step, created_at, updated_at)
		VALUES (?, ?, NULL, 0, ?, ?)
		ON CONFLICT (user_id) DO UPDATE SET secret_enc = excluded.secret_enc, last_step = 0,
			created_at = excluded.created_at, updated_at = excluded.updated_at
		WHERE user_totp.confirmed_at IS NULL`, userID, secretEnc, ts(now), ts(now))
	if err != nil {
		return mapErr(err, "two-factor authentication")
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return domain.Conflictf("two-factor authentication is already enabled")
	}
	return nil
}

// ConfirmTOTP marks the pending authenticator as confirmed and records the
// step of the code that confirmed it.
func (q *Q) ConfirmTOTP(ctx context.Context, userID string, step int64, now time.Time) error {
	res, err := q.db.ExecContext(ctx, `UPDATE user_totp SET confirmed_at = ?, last_step = ?, updated_at = ?
		WHERE user_id = ? AND confirmed_at IS NULL AND last_step < ?`, ts(now), step, ts(now), userID, step)
	return mustAffect(res, err, "pending two-factor enrolment")
}

// UseTOTPStep records step as used. It returns false when the step (or a
// later one) was used already: the code is a replay.
func (q *Q) UseTOTPStep(ctx context.Context, userID string, step int64, now time.Time) (bool, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE user_totp SET last_step = ?, updated_at = ?
		WHERE user_id = ? AND confirmed_at IS NOT NULL AND last_step < ?`, step, ts(now), userID, step)
	if err != nil {
		return false, mapErr(err, "two-factor authentication")
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DeleteUserTOTP removes the authenticator and all recovery codes. It
// reports whether an authenticator (pending or confirmed) existed.
func (q *Q) DeleteUserTOTP(ctx context.Context, userID string) (bool, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM user_totp WHERE user_id = ?`, userID)
	if err != nil {
		return false, mapErr(err, "two-factor authentication")
	}
	if _, err := q.db.ExecContext(ctx, `DELETE FROM user_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return false, mapErr(err, "recovery code")
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ReplaceRecoveryCodes deletes the user's recovery codes and stores new ones
// (hashes).
func (q *Q) ReplaceRecoveryCodes(ctx context.Context, userID string, hashes []string, now time.Time) error {
	if _, err := q.db.ExecContext(ctx, `DELETE FROM user_recovery_codes WHERE user_id = ?`, userID); err != nil {
		return mapErr(err, "recovery code")
	}
	for _, h := range hashes {
		if _, err := q.db.ExecContext(ctx, `INSERT INTO user_recovery_codes (user_id, code_hash, created_at) VALUES (?, ?, ?)`,
			userID, h, ts(now)); err != nil {
			return mapErr(err, "recovery code")
		}
	}
	return nil
}

// UseRecoveryCode marks an unused recovery code as used and reports whether
// there was one.
func (q *Q) UseRecoveryCode(ctx context.Context, userID, hash string, now time.Time) (bool, error) {
	res, err := q.db.ExecContext(ctx, `UPDATE user_recovery_codes SET used_at = ?
		WHERE user_id = ? AND code_hash = ? AND used_at IS NULL`, ts(now), userID, hash)
	if err != nil {
		return false, mapErr(err, "recovery code")
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// CountRecoveryCodes returns how many unused recovery codes the user has.
func (q *Q) CountRecoveryCodes(ctx context.Context, userID string) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM user_recovery_codes WHERE user_id = ? AND used_at IS NULL`, userID).Scan(&n)
	return n, mapErr(err, "recovery code")
}

// SetMustChangePassword sets or clears the forced password change flag.
func (q *Q) SetMustChangePassword(ctx context.Context, userID string, must bool) error {
	res, err := q.db.ExecContext(ctx, `UPDATE users SET must_change_password = ? WHERE id = ?`, boolInt(must), userID)
	return mustAffect(res, err, "user")
}

// GetInstanceSetting decodes the JSON value of an instance setting into v.
// It reports false (leaving v untouched) when the setting is not stored.
func (q *Q) GetInstanceSetting(ctx context.Context, key string, v any) (bool, error) {
	var raw string
	err := q.db.QueryRowContext(ctx, `SELECT value FROM instance_settings WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, mapErr(err, "setting")
	}
	return true, json.Unmarshal([]byte(raw), v)
}

// PutInstanceSetting stores the JSON encoding of v under key.
func (q *Q) PutInstanceSetting(ctx context.Context, key string, v any) error {
	raw, err := toJSON(v)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO instance_settings (key, value, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`, key, raw, ts(domain.Now()))
	return mapErr(err, "setting")
}
