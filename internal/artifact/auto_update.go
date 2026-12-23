package artifact

import (
	"context"
	"errors"
	"time"

	account "kamacu/internal/kamacuaccount"
)

// Wake-ups can coalesce. The database, not the channel, tracks what needs
// sending. Publishing never waits for a cloud request.
func (s *Service) wakeSharing() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Run follows committed replacements only for the signed-in scope. A restart
// or a later sign-in picks up the latest outstanding revision. No timer or
// network failure can create a new link.
func (s *Sharing) Run(ctx context.Context) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.Artifacts.changed:
		case <-timer.C:
		}
		delay := time.Minute
		if s.syncNext(ctx) {
			// Leave room for explicit operations between multiple links.
			delay = 250 * time.Millisecond
		}
		timer.Reset(delay)
	}
}

// One instance at a time across signing in, signing out, revocation and
// manual or automatic updates. Never hold a SQLite transaction over HTTP.
func (s *Sharing) syncNext(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, err := s.signedIn(ctx, nil)
	if err != nil {
		return false
	}
	var edit ShareEdit
	scope := sess.scope()
	err = s.Artifacts.DB.QueryRowContext(ctx, `SELECT s.id,s.artifact_id,a.revision,s.remote_version
		FROM cloud_artifact_sources s JOIN artifacts a ON a.id=s.artifact_id AND a.task_id IS NULLIF(s.task_id,0)
		WHERE s.scope=? AND s.auto_update=1 AND a.revision<>s.revision AND s.retry_at<=?
		ORDER BY s.retry_at, a.updated_at, s.id LIMIT 1`, scope, time.Now().Unix()).
		Scan(&edit.ID, &edit.ArtifactID, &edit.Revision, &edit.Version)
	if err != nil {
		return false
	}
	if _, err = s.update(ctx, sess, edit, true); err == nil {
		return true
	}
	if ctx.Err() != nil || errors.Is(err, account.ErrLogin) {
		return false
	}
	if errors.Is(err, account.ErrMissing) {
		// Revoked from another device. Do not retry or recreate it.
		_, err = s.Artifacts.DB.ExecContext(ctx, "DELETE FROM cloud_artifact_sources WHERE scope=? AND id=?", scope, edit.ID)
		return err == nil
	}
	var daily dailyLimit
	if errors.As(err, &daily) && daily.reset.After(time.Now()) {
		// Avoid repeating a quota check for every pending link.
		_, _ = s.Artifacts.DB.ExecContext(ctx, `UPDATE cloud_artifact_sources AS s SET retry_at=?,sync_error=?
			WHERE scope=? AND auto_update=1 AND EXISTS (SELECT 1 FROM artifacts a WHERE a.id=s.artifact_id AND a.revision<>s.revision)`,
			daily.reset.Unix()+1, "Daily uploads used up. Automatic updates resume when the allowance resets.", scope)
		return false
	}
	// Persist only local, safe messages. Do not copy upstream responses or
	// filesystem paths into the database or MCP output.
	message, delay := "Update delayed. Kamacu will retry automatically.", 2*time.Minute
	switch {
	case errors.Is(err, account.ErrChanged):
		message, delay = "The remote copy changed. Review it and update this link manually.", 24*time.Hour
	case errors.Is(err, account.ErrQuota):
		message, delay = "Sharing limit reached. Free up space or retry later.", time.Hour
	case errors.Is(err, account.ErrPending), errors.Is(err, account.ErrUnknown):
		message = "Checking the last upload. Kamacu will retry automatically."
	case errors.Is(err, ErrShareChanged):
		delay = time.Second
	}
	// Do not defer a newer edit that arrived while this attempt was running.
	_, err = s.Artifacts.DB.ExecContext(ctx, `UPDATE cloud_artifact_sources SET retry_at=?,sync_error=?
		WHERE scope=? AND id=? AND auto_update=1 AND EXISTS (SELECT 1 FROM artifacts WHERE id=? AND revision=?)`,
		time.Now().Add(delay).Unix(), message, scope, edit.ID, edit.ArtifactID, edit.Revision)
	return err == nil
}
