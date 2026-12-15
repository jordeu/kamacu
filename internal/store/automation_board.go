package store

import (
	"context"
	"database/sql"
	"errors"
)

type BoardReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// SQLite project row IDs can be reused after deletion. Capture the incarnation
// of the selected board in each rule so a new project cannot inherit it.
func AutomationBoardKey(ctx context.Context, db BoardReader, projectID int64) (string, error) {
	var key string
	err := db.QueryRowContext(ctx, "SELECT automation_board_key FROM projects WHERE id=?", projectID).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("rule board does not exist")
	}
	return key, err
}

// A missing project_id in a settings update retains the existing scope for
// older clients. An explicit zero selects all boards.
type AutomationScope struct {
	ProjectID *int64 `json:"project_id,omitempty"`
	BoardKey  string `json:"board_key,omitempty"`
}

func (s AutomationScope) BoardID() int64 {
	if s.ProjectID == nil {
		return 0
	}
	return *s.ProjectID
}

func (s AutomationScope) Matches(id int64, key string) bool {
	return s.BoardID() == 0 || (s.BoardID() == id && s.BoardKey != "" && s.BoardKey == key)
}

func (s *AutomationScope) Bind(ctx context.Context, db BoardReader, previous AutomationScope) error {
	if s.ProjectID == nil {
		if s.BoardKey != "" && s.BoardKey != previous.BoardKey {
			return errors.New("rule board key does not match the saved scope")
		}
		*s = previous
		return nil
	}
	id := s.BoardID()
	if id == 0 {
		if s.BoardKey != "" {
			return errors.New("all-boards rules cannot have a board key")
		}
		*s = AutomationScope{}
		return nil
	}
	if id == previous.BoardID() && previous.BoardKey != "" {
		// A client that omits its key can edit or disable an orphaned rule.
		// Rebinding to a replacement board requires its current key.
		if s.BoardKey == "" || s.BoardKey == previous.BoardKey {
			s.BoardKey = previous.BoardKey
			return nil
		}
	}
	key, err := AutomationBoardKey(ctx, db, id)
	if err != nil {
		return err
	}
	if s.BoardKey != "" && s.BoardKey != key {
		return errors.New("rule board identity changed")
	}
	s.BoardKey = key
	return nil
}
