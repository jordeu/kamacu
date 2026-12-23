package artifact

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	account "kamacu/internal/kamacuaccount"
)

// Only Create and an explicit request to copy a single link return a URL.
func (s *Sharing) Reveal(ctx context.Context, id string, expected *ShareTarget) (string, error) {
	sess, err := s.signedIn(ctx, expected)
	if err != nil {
		return "", err
	}
	token, err := s.client(sess.Server).Reveal(ctx, sess.Token, id)
	if err != nil {
		return "", s.accountError(sess, err)
	}
	if current, err := s.current(ctx); err != nil || current != sess {
		return "", ErrShareChanged
	}
	return sess.Server + account.LinkPath + token, nil
}

type dailyLimit struct{ reset time.Time }

func (l dailyLimit) Error() string { return account.ErrQuota.Error() }
func (l dailyLimit) Unwrap() error { return account.ErrQuota }

// Authenticate, check ownership and quota, then pin the revision again
// immediately before sending any bytes. The server repeats quota checks
// on the final ZIP, including the credit for a replaced snapshot.
func (s *Sharing) prepare(ctx context.Context, sess localSession, a Artifact, shareID, version string) ([]byte, error) {
	info, err := s.client(sess.Server).Account(ctx, sess.Token)
	if err != nil {
		return nil, s.accountError(sess, err)
	}
	q := info.Sharing
	if shareID != "" {
		var existing account.Link
		for _, link := range info.Shares {
			if link.ID == shareID {
				existing = link
				break
			}
		}
		switch {
		case existing.ID == "":
			return nil, account.ErrMissing
		case !existing.Confirmed || existing.Updating:
			return nil, account.ErrPending
		case existing.Version != version || !account.ValidVersion.MatchString(version):
			return nil, account.ErrChanged
		}
		q.Used.Bytes -= existing.Bytes
	} else if q.Used.Links >= q.Limits.Links {
		return nil, account.ErrQuota
	}
	if q.Used.Daily >= q.Limits.Daily {
		return nil, dailyLimit{q.ResetAt}
	}
	data, err := packSnapshot(ctx, filepath.Join(s.Artifacts.Root, "revisions", a.Revision))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > q.Limits.Bytes-q.Used.Bytes {
		return nil, account.ErrQuota
	}
	current, err := s.current(ctx)
	if err != nil || current != sess {
		return nil, ErrShareChanged
	}
	fresh, err := s.Artifacts.get(ctx, a.TaskID, a.ID)
	if err != nil {
		return nil, err
	}
	if fresh.Revision != a.Revision || fresh.Title != a.Title {
		return nil, ErrShareChanged
	}
	return data, nil
}

// ShareEdit names both sides of the action. Never allow a caller to point an
// existing share at an unrelated local file or at a different task.
type ShareEdit struct {
	ID         string `json:"-"`
	ArtifactID string `json:"artifact_id"`
	Revision   string `json:"revision"`
	Version    string `json:"version"`
}

func (s *Sharing) source(ctx context.Context, sess localSession, edit ShareEdit) (Artifact, bool, error) {
	if !account.ValidID.MatchString(edit.ID) || !account.ValidVersion.MatchString(edit.Version) || edit.Revision == "" {
		return Artifact{}, false, ErrShareChanged
	}
	var task int64
	var auto bool
	err := s.Artifacts.DB.QueryRowContext(ctx, `SELECT task_id, auto_update FROM cloud_artifact_sources
		WHERE scope=? AND id=? AND artifact_id=?`, sess.scope(), edit.ID, edit.ArtifactID).Scan(&task, &auto)
	if errors.Is(err, sql.ErrNoRows) {
		return Artifact{}, false, ErrNotFound
	}
	if err != nil {
		return Artifact{}, false, err
	}
	a, err := s.Artifacts.get(ctx, task, edit.ArtifactID)
	if err != nil {
		return Artifact{}, false, err
	}
	if a.Revision != edit.Revision {
		return Artifact{}, false, ErrShareChanged
	}
	return a, auto, nil
}

func (s *Sharing) SetAutoUpdate(ctx context.Context, edit ShareEdit, enabled bool, expected *ShareTarget) error {
	if !s.mu.TryLock() {
		return ErrSharingBusy
	}
	defer s.mu.Unlock()
	sess, err := s.signedIn(ctx, expected)
	if err != nil {
		return err
	}
	if _, _, err = s.source(ctx, sess, edit); err != nil {
		return err
	}
	result, err := s.Artifacts.DB.ExecContext(ctx, `UPDATE cloud_artifact_sources SET auto_update=?,sync_error='',retry_at=0
		WHERE scope=? AND id=? AND artifact_id=? AND (remote_version=? OR ?=0)`,
		enabled, sess.scope(), edit.ID, edit.ArtifactID, edit.Version, enabled)
	if err != nil {
		return err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return ErrShareChanged
	}
	if enabled {
		s.Artifacts.wakeSharing()
	}
	return nil
}

func (s *Sharing) Update(ctx context.Context, edit ShareEdit, expected *ShareTarget) (Share, error) {
	if !s.mu.TryLock() {
		return Share{}, ErrSharingBusy
	}
	defer s.mu.Unlock()
	sess, err := s.signedIn(ctx, expected)
	if err != nil {
		return Share{}, err
	}
	return s.update(ctx, sess, edit, false)
}

func (s *Sharing) update(ctx context.Context, sess localSession, edit ShareEdit, automatic bool) (Share, error) {
	ctx, cancel := context.WithTimeout(ctx, 110*time.Second)
	defer cancel()
	a, auto, err := s.source(ctx, sess, edit)
	if err != nil {
		return Share{}, err
	}
	if automatic && !auto {
		return Share{}, ErrShareChanged
	}
	data, err := s.prepare(ctx, sess, a, edit.ID, edit.Version)
	if err != nil {
		return Share{}, err
	}
	link, err := s.client(sess.Server).Update(ctx, sess.Token, edit.ID, edit.Version, data)
	if err != nil {
		return Share{}, s.accountError(sess, err)
	}
	// Always record the revision actually sent. If a replacement finished
	// meanwhile, the worker sees a difference on its next pass.
	result, err := s.Artifacts.DB.Exec(`UPDATE cloud_artifact_sources SET revision=?,title=?,remote_version=?,sync_error='',retry_at=0
		WHERE scope=? AND id=? AND artifact_id=?`, a.Revision, a.Title, link.Version, sess.scope(), edit.ID, a.ID)
	if err != nil {
		return Share{}, account.ErrUnknown
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return Share{}, account.ErrUnknown
	}
	share := newShare(sess.Server, link)
	share.TaskID, share.ArtifactID, share.Title = a.TaskID, a.ID, a.Title
	share.Revision, share.SourceRevision, share.AutoUpdate = a.Revision, a.Revision, auto
	return share, nil
}
