// Package inbox owns durable feedback questions. All state transitions are
// serialized, including session exit and ownership transfers. Pending questions
// remain live until their owning session stops; agent polling is not required.
package inbox

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"kamacu/internal/inboxaction"
)

var (
	ErrInvalid    = errors.New("invalid feedback request")
	ErrIdentity   = errors.New("a live Kamacu task or Scratchpad agent session is required")
	ErrSelfAnswer = errors.New("an agent cannot answer its own Inbox message")
	ErrNotFound   = errors.New("question not found")
	ErrOwner      = errors.New("question belongs to another session; explicitly reopen an unanswered question to take ownership")
	ErrConflict   = errors.New("question cannot be changed in its current state")
)

type Identity struct {
	TaskID    int64  `json:"task_id"`
	SessionID string `json:"session_id"`
}
type Session struct {
	Revision  uint64
	Input     uint64
	TaskID    int64
	Global    bool
	Assistant bool
	Live      bool
	Done      <-chan struct{}
}
type Lookup func(string) Session
type Option struct {
	ID            string                `json:"id"`
	Label         string                `json:"label"`
	Action        *inboxaction.Sequence `json:"action,omitempty"`
	ActionSummary string                `json:"action_summary,omitempty"`
	Recommended   bool                  `json:"recommended,omitempty"`
}
type TaskLink struct {
	TaskID    int64  `json:"task_id"`
	ProjectID int64  `json:"project_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Role      string `json:"role"`
	Source    string `json:"source"`
	Evidence  string `json:"evidence"`
}
type AutomationRule struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}
type Automation struct {
	ProjectID      int64            `json:"project_id,omitempty"`
	BoardKey       string           `json:"board_key,omitempty"`
	Status         string           `json:"status"`
	ConfigRevision int64            `json:"config_revision"`
	Rules          []AutomationRule `json:"rules"`
	Reason         string           `json:"reason"`
	Answer         string           `json:"answer"`
	OptionID       string           `json:"option_id"`
	Error          string           `json:"error,omitempty"`
}
type Question struct {
	AutomationBoardKey   string      `json:"-"`
	AssessmentReason     string      `json:"assessment_reason,omitempty"`
	AutomationProjectID  int64       `json:"automation_project_id"`
	Automation           *Automation `json:"automation,omitempty"`
	AttentionSourceID    string      `json:"attention_source_id,omitempty"`
	LinkedTasks          []TaskLink  `json:"linked_tasks,omitempty"`
	NotificationID       int64       `json:"notification_id,omitempty"`
	SourceName           string      `json:"source_name,omitempty"`
	SourceURL            string      `json:"source_url,omitempty"`
	ExecutionResult      string      `json:"execution_result,omitempty"`
	CompletionTaskStatus string      `json:"completion_task_status,omitempty"`
	Origin               string      `json:"origin"`
	Hidden               bool        `json:"hidden"`
	DeliveryMode         string      `json:"delivery_mode"`
	DeliveryStatus       string      `json:"delivery_status"`
	EvidenceRevision     uint64      `json:"evidence_revision"`
	InputGeneration      uint64      `json:"input_generation"`
	Kind                 string      `json:"kind"`
	ID                   string      `json:"id"`
	TaskID               int64       `json:"task_id"`
	ProjectID            int64       `json:"project_id"`
	TaskTitle            string      `json:"task_title"`
	ProjectName          string      `json:"project_name"`
	SessionID            string      `json:"session_id"`
	Abstract             string      `json:"abstract"`
	Summary              string      `json:"summary"`
	Context              string      `json:"context"`
	Explanation          string      `json:"explanation"`
	Question             string      `json:"question"`
	Options              []Option    `json:"options"`
	Status               string      `json:"status"`
	Reason               string      `json:"reason"`
	Answer               string      `json:"answer"`
	AnswerSource         string      `json:"answer_source"`
	AnswerSessionID      string      `json:"answer_session_id,omitempty"`
	Revision             int64       `json:"revision"`
	CreatedAt            int64       `json:"created_at"`
	UpdatedAt            int64       `json:"updated_at"`
	HeartbeatAt          int64       `json:"heartbeat_at"`
	AcknowledgedAt       *int64      `json:"acknowledged_at"`
	SnoozedUntil         *int64      `json:"snoozed_until,omitempty"`
	ReviewingSnooze      bool        `json:"reviewing_snooze,omitempty"`
	SnoozeArchiveReason  string      `json:"snooze_archive_reason,omitempty"`
}
type Create struct {
	staged                            bool
	Informational                     bool `json:"-"`
	completionTaskStatus              string
	origin, deliveryMode              string
	evidenceRevision, inputGeneration uint64
	Key                               string   `json:"request_key"`
	Abstract                          string   `json:"abstract"`
	Summary                           string   `json:"summary"`
	Context                           string   `json:"context"`
	Explanation                       string   `json:"explanation"`
	Question                          string   `json:"question"`
	Options                           []Option `json:"options"`
}
type Result struct {
	Outcome  string   `json:"outcome"`
	Question Question `json:"question"`
}
type Page struct {
	Items        []Question `json:"items"`
	PendingCount int        `json:"pending_count"`
	HasMore      bool       `json:"has_more"`
}
type Service struct {
	finalizing      map[string]bool
	beforePublish   func(context.Context, Question) error
	reviewSnooze    func(context.Context, Question) (string, error)
	snoozeInFlight  map[string]bool
	moveCompletion  func(context.Context, *sql.Tx, int64, string) (func(), error)
	terminalManaged bool
	db              *sql.DB
	lookup          Lookup
	mu              sync.Mutex
	changed         chan struct{}
	lastChangeSeq   int64
	now             func() time.Time
	ctx             context.Context
	cancel          context.CancelFunc
	watching        map[string]bool
}

func New(db *sql.DB, lookup Lookup) *Service {
	ctx, cancel := context.WithCancel(context.Background())
	return &Service{db: db, lookup: lookup, changed: make(chan struct{}), now: time.Now, ctx: ctx, cancel: cancel, watching: map[string]bool{}}
}
func (s *Service) Close() { s.cancel() }
func (s *Service) Run(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	var reviews sync.WaitGroup
	defer func() {
		cancel()
		reviews.Wait()
	}()
	for range 2 {
		reviews.Go(func() { s.runSnoozeReviews(ctx) })
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.Reconcile(ctx); err != nil {
				slog.Error("expire inbox questions", "error", err)
			}
		}
	}
}
func (s *Service) signal() { close(s.changed); s.changed = make(chan struct{}) }
func (s *Service) valid(who Identity) error {
	return s.validSession(who, false)
}

// The assistant can relay decisions via MCP with its real session ID. It
// cannot create or take ownership of Scratchpad questions.
func (s *Service) validSession(who Identity, answering bool) error {
	if who.TaskID < 0 || who.SessionID == "" {
		return ErrIdentity
	}
	live := s.lookup(who.SessionID)
	if !live.Live || live.TaskID != who.TaskID || (live.Global || answering && live.Assistant) != (who.TaskID == 0) {
		return ErrIdentity
	}
	return nil
}

const questionColumns = `SELECT q.id,COALESCE(q.task_id,0),COALESCE(t.project_id,0),
 COALESCE(t.title,'Scratchpad'),COALESCE(p.name,''),q.session_id,q.summary,q.context,
 q.explanation,q.question,q.options,q.status,q.reason,q.answer,q.answer_source,q.answer_session_id,
 q.revision,q.created_at,q.updated_at,q.heartbeat_at,q.acknowledged_at,q.kind,q.abstract,q.origin,
 q.hidden,q.delivery_mode,q.delivery_status,q.evidence_revision,q.input_generation,q.completion_task_status,
 COALESCE(q.notification_id,0),q.source_name,q.source_url,q.execution_result,
 COALESCE((SELECT json_group_array(json_object('task_id',lt.id,'project_id',lt.project_id,
   'title',lt.title,'status',lt.status,'role',link.role,'source',link.source,'evidence',link.evidence))
   FROM notification_task_links link JOIN tasks lt ON lt.id=link.task_id WHERE link.question_id=q.id),'[]'),
 COALESCE((SELECT r.id FROM notification_runs r WHERE r.attention_question_id=q.id AND r.attention_question_id!=''),''),
 q.automation,q.snoozed_until,q.snooze_archive_reason,
 COALESCE((SELECT json_extract(d.decision,'$.reason') FROM inbox_agent_decisions d
   WHERE d.question_id=q.id AND d.question_revision=q.revision AND d.outcome='skip'),''),
 COALESCE(board.id,0),COALESCE(board.automation_board_key,'')`

// Match automation_message_boards (migration 63), but constrain each branch
// to this message. SQLite otherwise builds a board map for the entire Inbox.
// An unknown repository contributes 0, so a linked task cannot assign a
// board when any participating source is unknown or disagrees.
const questionJoins = `
 LEFT JOIN tasks t ON t.id=q.task_id
 LEFT JOIN projects p ON p.id=t.project_id
 LEFT JOIN projects board ON board.id=(
   SELECT CASE WHEN min(project_id)=max(project_id) THEN min(project_id) END FROM (
     SELECT t.project_id AS project_id
     UNION ALL
     SELECT lt.project_id FROM notification_task_links link JOIN tasks lt ON lt.id=link.task_id
       WHERE link.question_id=q.id
     UNION ALL
     SELECT COALESCE(repo.id,0) FROM notification_events e
       LEFT JOIN projects repo ON lower(repo.github_repo)=lower(json_extract(e.payload,'$.repository'))
       WHERE e.id IN (
         SELECT event_id FROM notification_question_events WHERE question_id=q.id
         UNION ALL
         SELECT q.notification_id WHERE q.notification_id IS NOT NULL
           AND NOT EXISTS (SELECT 1 FROM notification_question_events WHERE question_id=q.id)
       )
   )
 ) `

const selectQuestion = questionColumns + ` FROM inbox_questions q` + questionJoins

// Limit the sort to rowids and ordering keys. Join the full messages, tasks
// and boards only after pagination. Repeat the order across the join.
func questionPage(where, key, tie string, ascending bool) string {
	order := " ORDER BY sort_key DESC,tie_breaker DESC"
	if ascending {
		order = " ORDER BY sort_key,tie_breaker"
	}
	return questionColumns + ` FROM (
		SELECT q.rowid AS rid, ` + key + ` AS sort_key, ` + tie + ` AS tie_breaker
		FROM inbox_questions q WHERE ` + where + order + ` LIMIT ? OFFSET ?
	) page JOIN inbox_questions q ON q.rowid=page.rid` + questionJoins + order
}

type questionJSON struct {
	options, links, automation string
}

func (data *questionJSON) scan(row interface{ Scan(...any) error }, q *Question) error {
	err := row.Scan(&q.ID, &q.TaskID, &q.ProjectID, &q.TaskTitle, &q.ProjectName, &q.SessionID,
		&q.Summary, &q.Context, &q.Explanation, &q.Question, &data.options, &q.Status, &q.Reason,
		&q.Answer, &q.AnswerSource, &q.AnswerSessionID, &q.Revision, &q.CreatedAt, &q.UpdatedAt,
		&q.HeartbeatAt, &q.AcknowledgedAt, &q.Kind, &q.Abstract, &q.Origin, &q.Hidden,
		&q.DeliveryMode, &q.DeliveryStatus, &q.EvidenceRevision, &q.InputGeneration, &q.CompletionTaskStatus,
		&q.NotificationID, &q.SourceName, &q.SourceURL, &q.ExecutionResult, &data.links,
		&q.AttentionSourceID, &data.automation, &q.SnoozedUntil, &q.SnoozeArchiveReason,
		&q.AssessmentReason, &q.AutomationProjectID, &q.AutomationBoardKey)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

func (data questionJSON) decode(q *Question) error {
	if data.automation != "{}" {
		if err := json.Unmarshal([]byte(data.automation), &q.Automation); err != nil {
			return err
		}
	}
	if err := json.Unmarshal([]byte(data.links), &q.LinkedTasks); err != nil {
		return err
	}
	return json.Unmarshal([]byte(data.options), &q.Options)
}

func scan(row interface{ Scan(...any) error }) (Question, error) {
	var q Question
	var data questionJSON
	err := data.scan(row, &q)
	if err == nil {
		err = data.decode(&q)
	}
	return q, err
}

func (s *Service) get(ctx context.Context, id string) (Question, error) {
	q, err := scan(s.db.QueryRowContext(ctx, selectQuestion+`WHERE q.id=?`, id))
	q.ReviewingSnooze = s.snoozeDue(q)
	return q, err
}
func outcome(q Question) string {
	if q.Status == "unanswered" {
		return "expired"
	}
	return q.Status
}
func result(q Question) Result { return Result{outcome(q), q} }

// transition writes the state and its history together. Call with mu held.
func (s *Service) transition(ctx context.Context, id, kind, session string, query string, args ...any) error {
	return s.transitionWith(ctx, nil, id, kind, session, query, args...)
}
func (s *Service) transitionWith(ctx context.Context, before func(*sql.Tx) error, id, kind, session string, query string, args ...any) error {
	return s.transitionOn(ctx, s.db, before, id, kind, session, query, args...)
}

func (s *Service) transitionOn(ctx context.Context, db reconcileDB, before func(*sql.Tx) error, id, kind, session string, query string, args ...any) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if before != nil {
		if err = before(tx); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	// A conditional transition must still own its revision at write time.
	// Roll back any queued action or task move along with a lost race.
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return ErrConflict
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO inbox_events(question_id,kind,session_id,created_at) VALUES(?,?,?,?)`, id, kind, session, s.now().UnixMilli()); err != nil {
		return err
	}
	if err = tx.Commit(); err == nil {
		s.signal()
	}
	return err
}
func (s *Service) reconcile(ctx context.Context) error {
	return s.reconcileOn(ctx, s.db)
}

func (s *Service) reconcileOn(ctx context.Context, db reconcileDB) error {
	rows, err := db.QueryContext(ctx, `SELECT id,session_id,heartbeat_at FROM inbox_questions WHERE status='pending' AND origin!='notification' AND COALESCE(json_extract(automation,'$.status'),'')!='failed'`)
	if err != nil {
		return err
	}
	type stale struct{ id, session, reason string }
	var expired []stale
	for rows.Next() {
		var id, sid string
		var beat int64
		if err = rows.Scan(&id, &sid, &beat); err != nil {
			rows.Close()
			return err
		}
		reason := ""
		if !s.lookup(sid).Live {
			reason = "session_stopped"
		}
		if reason != "" {
			expired = append(expired, stale{id, sid, reason})
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, q := range expired {
		if err = s.transitionOn(ctx, db, nil, q.id, q.reason, q.session, `UPDATE inbox_questions SET status='unanswered',reason=?,updated_at=? WHERE id=?`, q.reason, s.now().UnixMilli(), q.id); err != nil {
			return err
		}
	}
	if s.reviewSnooze == nil {
		result, err := db.ExecContext(ctx, `UPDATE inbox_questions SET snoozed_until=NULL WHERE snoozed_until<=?`, s.now().UnixMilli())
		if err != nil {
			return err
		}
		if n, _ := result.RowsAffected(); n > 0 {
			s.signal()
		}
	}
	return nil
}
func (s *Service) Reconcile(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return err
	}
	// Notification rule changes and cascading deletes can bypass Service.
	// Check once on the existing reconciliation tick for all waiters.
	var seq int64
	if err := s.db.QueryRowContext(ctx, `SELECT seq FROM inbox_change_clock`).Scan(&seq); err != nil {
		return err
	}
	if seq != s.lastChangeSeq {
		s.lastChangeSeq = seq
		s.signal()
	}
	return nil
}
func (s *Service) watch(sid string) {
	if s.watching[sid] {
		return
	}
	done := s.lookup(sid).Done
	if done == nil {
		return
	}
	s.watching[sid] = true
	go func() {
		select {
		case <-s.ctx.Done():
			return
		case <-done:
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(s.watching, sid)
		if err := s.reconcile(s.ctx); err != nil && s.ctx.Err() == nil {
			slog.Error("archive stopped agent questions", "error", err)
		}
	}()
}
func validate(c Create) error {
	if !utf8.ValidString(c.Explanation) || len(c.Explanation) > MaxExplanationBytes {
		return fmt.Errorf("%w: explanation must be valid text and at most %d bytes", ErrInvalid, MaxExplanationBytes)
	}
	if strings.TrimSpace(c.Abstract) == "" || !utf8.ValidString(c.Abstract) || utf8.RuneCountInString(c.Abstract) > 480 {
		return fmt.Errorf("%w: abstract is required and must be at most 480 characters", ErrInvalid)
	}
	for _, field := range []struct {
		v string
		n int
	}{{c.Key, 200}, {c.Summary, 4000}, {c.Context, 32000}, {c.Question, 4000}} {
		if strings.TrimSpace(field.v) == "" || len(field.v) > field.n {
			return fmt.Errorf("%w: request key, summary, context and question are required and must fit their length limits", ErrInvalid)
		}
	}
	if len(c.Options) > 10 {
		return fmt.Errorf("%w: at most 10 options", ErrInvalid)
	}
	seen := map[string]bool{}
	for _, o := range c.Options {
		if strings.TrimSpace(o.ID) == "" || len(o.ID) > 100 || strings.TrimSpace(o.Label) == "" || len(o.Label) > 500 || seen[o.ID] {
			return fmt.Errorf("%w: option IDs must be unique and labels nonempty", ErrInvalid)
		}
		seen[o.ID] = true
		if o.Action != nil {
			if err := o.Action.Validate(); err != nil {
				return fmt.Errorf("%w: %v", ErrInvalid, err)
			}
		}
	}
	return nil
}

const CompletionExit = "OK, exit session"

// Complete uses the same durable answer protocol, with server-defined actions.
func (s *Service) Complete(ctx context.Context, who Identity, c Create) (Result, error) {
	c.Question = "Work completed"
	c.Options = nil
	return s.create(ctx, who, c, "completion")
}
func (s *Service) Create(ctx context.Context, who Identity, c Create) (Result, error) {
	return s.create(ctx, who, c, "question")
}
func (s *Service) create(ctx context.Context, who Identity, c Create, kind string) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminalManaged {
		return Result{}, fmt.Errorf("%w: Kamacu now creates inbox messages from terminal output; display your question or completion in the terminal", ErrInvalid)
	}
	if kind == "completion" {
		if err := s.valid(who); err != nil {
			return Result{}, err
		}
		if err := s.prepareCompletion(ctx, who, &c); err != nil {
			return Result{}, err
		}
	}
	return s.createLocked(ctx, who, c, kind)
}
func (s *Service) createLocked(ctx context.Context, who Identity, c Create, kind string) (Result, error) {
	if err := s.valid(who); err != nil {
		return Result{}, err
	}
	if err := validate(c); err != nil {
		return Result{}, err
	}
	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	q, err := scan(s.db.QueryRowContext(ctx, selectQuestion+`WHERE q.task_id IS NULLIF(?,0) AND q.created_session_id=? AND q.request_key=?`, who.TaskID, who.SessionID, c.Key))
	if err == nil {
		return Result{"existing", q}, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return Result{}, err
	}
	if c.origin != "codex" {
		q, err = scan(s.db.QueryRowContext(ctx, selectQuestion+`WHERE q.session_id=? AND q.status='pending' AND q.origin NOT IN ('notification','codex')`, who.SessionID))
		if err == nil {
			return Result{"existing_pending", q}, nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Result{}, err
		}
	}
	if c.Options == nil {
		c.Options = []Option{}
	}
	if c.origin == "" {
		c.origin, c.deliveryMode = "agent", "legacy"
	}
	opts, _ := json.Marshal(c.Options)
	id := uuid.NewString()
	now := s.now().UnixMilli()
	err = s.transition(ctx, id, "created", who.SessionID, `INSERT INTO inbox_questions(id,task_id,session_id,created_session_id,request_key,summary,context,question,options,status,created_at,updated_at,heartbeat_at,kind,abstract,origin,delivery_mode,evidence_revision,input_generation,completion_task_status,explanation,publishing) VALUES(?,NULLIF(?,0),?,?,?,?,?,?,?,'pending',?,?,?,?,?,?,?,?,?,?,?,?)`, id, who.TaskID, who.SessionID, who.SessionID, c.Key, c.Summary, c.Context, c.Question, string(opts), now, now, now, kind, c.Abstract, c.origin, c.deliveryMode, c.evidenceRevision, c.inputGeneration, c.completionTaskStatus, c.Explanation, c.staged)
	if err != nil {
		return Result{}, err
	}
	s.watch(who.SessionID)
	q, err = s.get(ctx, id)
	return Result{"created", q}, err
}
func (s *Service) owned(ctx context.Context, who Identity, id string) (Question, error) {
	if err := s.valid(who); err != nil {
		return Question{}, err
	}
	q, err := s.get(ctx, id)
	if err != nil {
		return q, err
	}
	if q.TaskID != who.TaskID || q.SessionID != who.SessionID {
		return q, ErrOwner
	}
	return q, nil
}
func (s *Service) poll(ctx context.Context, who Identity, id string, heartbeat bool) (Result, <-chan struct{}, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return Result{}, nil, err
	}
	q, err := s.owned(ctx, who, id)
	if err != nil {
		return Result{}, nil, err
	}
	if heartbeat && q.Status == "pending" {
		q.HeartbeatAt = s.now().UnixMilli()
		_, err = s.db.ExecContext(ctx, `UPDATE inbox_questions SET heartbeat_at=? WHERE id=?`, q.HeartbeatAt, id)
	}
	return result(q), s.changed, err
}
func (s *Service) Wait(ctx context.Context, who Identity, id string, wait time.Duration) (Result, error) {
	if wait < 0 || wait > 20*time.Second {
		return Result{}, fmt.Errorf("%w: wait_seconds must be between 0 and 20", ErrInvalid)
	}
	r, ch, err := s.poll(ctx, who, id, true)
	if err != nil || r.Question.Status != "pending" || wait == 0 {
		return r, err
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return Result{}, ctx.Err()
		case <-s.ctx.Done():
			return Result{}, context.Canceled
		case <-timer.C:
			return r, nil
		case <-ch:
			r, ch, err = s.poll(ctx, who, id, false)
			if err != nil || r.Question.Status != "pending" {
				return r, err
			}
		}
	}
}

// Answer is shared by the browser and the session-reporting tool. nil identity
// means browser; browser callers must supply the revision rendered with the form.
func (s *Service) Answer(ctx context.Context, who *Identity, id string, revision int64, answer, optionID string) (Result, error) {
	return s.answer(ctx, who, Response{ID: id, Revision: revision, Answer: answer, OptionID: optionID}, "inbox")
}

// AnswerGuard runs in the answer transaction, before any task move or queued
// notification action.
type AnswerGuard func(*sql.Tx) error

type Response struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Answer   string `json:"answer"`
	OptionID string `json:"option_id"`
	// MCP is the bridge's launch identity, separate from the question owner.
	MCP *Identity `json:"-"`
	// CheckCurrent verifies that a user reply still belongs to the displayed message.
	CheckCurrent AnswerGuard `json:"-"`
}
type Responder func(context.Context, Response, AnswerGuard) (Result, error)

func (s *Service) AnswerUser(ctx context.Context, req Response) (Result, error) {
	return s.answer(ctx, nil, req, "inbox")
}

func (s *Service) AnswerAutomatic(ctx context.Context, req Response, guard AnswerGuard) (Result, error) {
	if guard == nil {
		return Result{}, ErrInvalid
	}
	req.CheckCurrent = guard
	return s.answer(ctx, nil, req, "inbox_agent")
}

func (s *Service) answer(ctx context.Context, who *Identity, req Response, source string) (Result, error) {
	id, revision, answer, optionID := req.ID, req.Revision, req.Answer, req.OptionID
	s.mu.Lock()
	var afterCommit func()
	defer func() {
		s.mu.Unlock()
		if afterCommit != nil {
			afterCommit()
		}
	}()
	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	q, err := s.get(ctx, id)
	if who != nil {
		q, err = s.owned(ctx, *who, id)
	}
	if err != nil {
		return Result{}, err
	}
	if revision != q.Revision {
		return Result{"stale_revision", q}, nil
	}
	if q.Status != "pending" {
		return Result{"already_resolved", q}, nil
	}
	if who != nil && (s.terminalManaged || q.Origin == "observer") {
		// A monitored session cannot use legacy resolve_feedback to approve
		// its own pending question, including one created before an upgrade.
		return Result{}, ErrSelfAnswer
	}
	if q.SnoozedUntil != nil && who == nil {
		return Result{"already_snoozed", q}, nil
	}
	if q.AnswerSource == "inbox_agent" && q.DeliveryStatus == "uncertain" {
		return Result{}, fmt.Errorf("%w: automatic delivery is uncertain; inspect the terminal before sending new instructions", ErrConflict)
	}
	var answerSession string
	if source != "inbox_agent" {
		var publishing bool
		var creator string
		if err := s.db.QueryRowContext(ctx, `SELECT publishing,created_session_id FROM inbox_questions WHERE id=?`, q.ID).Scan(&publishing, &creator); err != nil {
			return Result{}, err
		}
		if publishing {
			return Result{}, ErrConflict
		}
		if caller := req.MCP; caller != nil {
			if caller.TaskID >= 0 {
				if err := s.validSession(*caller, true); err != nil {
					return Result{}, err
				}
			} else if key, ok := strings.CutPrefix(caller.SessionID, "mcp:"); caller.TaskID != -1 || !ok || uuid.Validate(key) != nil {
				return Result{}, ErrIdentity
			}
			if caller.SessionID == q.SessionID || caller.SessionID == creator {
				return Result{}, ErrSelfAnswer
			}
			source, answerSession = "mcp", caller.SessionID
		}
	}
	if q.Origin == "codex" || q.Origin == "observer" && (q.Hidden || (q.DeliveryMode != "text" && q.DeliveryMode != "claude_question" && q.Kind != "completion")) {
		return Result{}, fmt.Errorf("%w: open the terminal to respond", ErrConflict)
	}
	if q.Origin == "observer" && q.DeliveryMode == "claude_question" && optionID == "" {
		return Result{}, fmt.Errorf("%w: select a displayed option", ErrInvalid)
	}
	selectedAction := "{}"
	if optionID != "" {
		if answer != "" {
			return Result{}, fmt.Errorf("%w: choose an option or provide text", ErrInvalid)
		}
		for _, o := range q.Options {
			if o.ID == optionID {
				answer = o.Label
				if q.Origin == "notification" && o.Action != nil {
					if err := o.Action.Validate(); err != nil {
						return Result{}, fmt.Errorf("%w: %v", ErrInvalid, err)
					}
					encoded, err := json.Marshal(o.Action)
					if err != nil {
						return Result{}, err
					}
					selectedAction = string(encoded)
				}
				break
			}
		}
		if answer == "" {
			return Result{}, fmt.Errorf("%w: unknown option", ErrInvalid)
		}
	}
	answer = strings.TrimSpace(answer)
	if answer == "" || len(answer) > 16000 {
		return Result{}, fmt.Errorf("%w: answer must contain 1–16000 bytes", ErrInvalid)
	}
	if q.Origin == "observer" {
		for _, r := range answer {
			if (r < 32 && r != '\n' && r != '\t') || (r >= 127 && r <= 159) {
				return Result{}, fmt.Errorf("%w: answer contains terminal control characters", ErrInvalid)
			}
		}
	}
	var ack any
	if who != nil {
		source = "session"
		ack = s.now().UnixMilli()
	}
	reason := ""
	if q.Kind == "completion" {
		reason = optionID
		// Kamacu handles exit directly; no agent remains to acknowledge it.
		if optionID == "exit" || CompletionTarget(optionID) != "" {
			ack = s.now().UnixMilli()
		}
	}
	var moved func()
	var before func(*sql.Tx) error
	if q.Kind == "completion" && optionID == CloseSession {
		if who != nil {
			return Result{}, fmt.Errorf("%w: session closing requires a user inbox action", ErrInvalid)
		}
		before = func(*sql.Tx) error { return s.validCompletionSession(q) }
	}
	if q.Origin == "notification" {
		// Preserve a selected typed action. Free-text answers leave this empty;
		// the worker must not infer a no-op from a substring of user prose.
		reason = optionID
		if who != nil {
			return Result{}, ErrOwner
		}
		before = func(tx *sql.Tx) error {
			if _, e := tx.ExecContext(ctx, `INSERT INTO notification_runs(id,updated_at,action) VALUES(?,?,?)`, id, s.now().UnixMilli(), selectedAction); e != nil {
				return e
			}
			_, e := tx.ExecContext(ctx, `UPDATE inbox_questions SET delivery_status='queued' WHERE id=?`, id)
			return e
		}
	}
	if q.Kind == "completion" && CompletionTarget(optionID) != "" {
		if who != nil {
			return Result{}, fmt.Errorf("%w: task moves require a user inbox action", ErrInvalid)
		}
		before = func(tx *sql.Tx) error {
			var moveErr error
			moved, moveErr = s.moveCompletedTask(ctx, tx, q, optionID)
			return moveErr
		}
	}
	if req.CheckCurrent != nil {
		original := before
		before = func(tx *sql.Tx) error {
			if err := req.CheckCurrent(tx); err != nil {
				return err
			}
			if original != nil {
				return original(tx)
			}
			return nil
		}
	}
	eventSession := q.SessionID
	if answerSession != "" {
		eventSession = answerSession
	}
	err = s.transitionWith(ctx, before, id, "answered_"+source, eventSession,
		`UPDATE inbox_questions SET status='answered',answer=?,answer_source=?,answer_session_id=?,updated_at=?,acknowledged_at=?,reason=?
		WHERE id=? AND status='pending' AND revision=?`, answer, source, answerSession, s.now().UnixMilli(), ack, reason, id, revision)
	if err != nil {
		return Result{}, err
	}
	afterCommit = moved
	q, err = s.get(ctx, id)
	return Result{"accepted", q}, err
}
func (s *Service) Dismiss(ctx context.Context, id string, revision int64) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	q, err := s.get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if revision != q.Revision {
		return Result{"stale_revision", q}, nil
	}
	if q.Status != "pending" {
		return Result{"already_resolved", q}, nil
	}
	if q.SnoozedUntil != nil {
		return Result{"already_snoozed", q}, nil
	}
	err = s.transition(ctx, id, "dismissed", q.SessionID, `UPDATE inbox_questions SET status='dismissed',updated_at=? WHERE id=?`, s.now().UnixMilli(), id)
	if err != nil {
		return Result{}, err
	}
	q, err = s.get(ctx, id)
	return result(q), err
}

// Requeue changes only queue order. Content revisions and timestamps remain
// intact so moving a card does not invalidate replies or notification snapshots.
func (s *Service) Requeue(ctx context.Context, id string, revision int64) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	q, err := s.get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if revision != q.Revision {
		return Result{"stale_revision", q}, nil
	}
	if q.Status != "pending" {
		return Result{"already_resolved", q}, nil
	}
	if q.SnoozedUntil != nil {
		return Result{"already_snoozed", q}, nil
	}
	err = s.transition(ctx, id, "requeued", q.SessionID, `UPDATE inbox_questions SET queue_position=(SELECT MAX(queue_position)+1 FROM inbox_questions) WHERE id=?`, id)
	return Result{"requeued", q}, err
}

func (s *Service) Reopen(ctx context.Context, who Identity, id string, revision int64, userRequested bool) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.terminalManaged {
		return Result{}, fmt.Errorf("%w: display the current question in the terminal for monitoring", ErrInvalid)
	}
	if err := s.valid(who); err != nil {
		return Result{}, err
	}
	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	q, err := s.get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	if q.TaskID != who.TaskID {
		return Result{}, ErrOwner
	}
	if q.Revision != revision {
		return Result{"stale_revision", q}, nil
	}
	if q.Status == "pending" && q.SessionID == who.SessionID {
		return result(q), nil
	}
	if q.Status != "unanswered" && !(q.Status == "dismissed" && userRequested) {
		return Result{}, ErrConflict
	}
	var pending int
	if err = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox_questions WHERE session_id=? AND status='pending'`, who.SessionID).Scan(&pending); err != nil {
		return Result{}, err
	}
	if pending != 0 {
		return Result{}, fmt.Errorf("%w: resolve the session's existing pending question first", ErrConflict)
	}
	now := s.now().UnixMilli()
	err = s.transition(ctx, id, "reopened", who.SessionID, `UPDATE inbox_questions SET session_id=?,status='pending',reason='',snooze_archive_reason='',revision=revision+1,updated_at=?,heartbeat_at=?,acknowledged_at=NULL WHERE id=?`, who.SessionID, now, now, id)
	if err != nil {
		return Result{}, err
	}
	s.watch(who.SessionID)
	q, err = s.get(ctx, id)
	return Result{"reopened", q}, err
}
func (s *Service) Acknowledge(ctx context.Context, who Identity, id string, revision int64) (Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return Result{}, err
	}
	if err := s.valid(who); err != nil {
		return Result{}, err
	}
	q, err := s.get(ctx, id)
	if err != nil {
		return Result{}, err
	}
	// Answers are durable task results. A resumed agent has a new session ID
	// and must be able to acknowledge them without reopening or changing the
	// original owner. Other states still require session ownership.
	if q.TaskID != who.TaskID || (q.SessionID != who.SessionID && q.Status != "answered") {
		return Result{}, ErrOwner
	}
	if q.Revision != revision {
		return Result{"stale_revision", q}, nil
	}
	if q.Status == "pending" {
		return Result{}, ErrConflict
	}
	if q.AcknowledgedAt == nil {
		err = s.transition(ctx, id, "acknowledged", who.SessionID, `UPDATE inbox_questions SET acknowledged_at=? WHERE id=?`, s.now().UnixMilli(), id)
		if err != nil {
			return Result{}, err
		}
		q, err = s.get(ctx, id)
	}
	return result(q), err
}

// Get returns a message independently of inbox filters and pagination.
func (s *Service) Get(ctx context.Context, id string) (Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.reconcile(ctx); err != nil {
		return Question{}, err
	}
	return s.get(ctx, id)
}

func (s *Service) List(ctx context.Context, who *Identity, archived bool, offset int) (Page, error) {
	return s.ListWithOrder(ctx, who, archived, offset, false)
}

const visiblePending = "q.publishing=0 AND q.status='pending' AND q.hidden=0 AND q.snoozed_until IS NULL"

// ListWithOrder sorts before pagination. Pending messages keep their queue
// position when monitoring refreshes their contents.
func (s *Service) ListWithOrder(ctx context.Context, who *Identity, archived bool, offset int, oldestFirst bool) (Page, error) {
	view := "pending"
	if archived {
		view = "archived"
	}
	return s.list(ctx, who, view, offset, oldestFirst)
}

func (s *Service) ListSnoozed(ctx context.Context, offset int, oldestFirst bool) (Page, error) {
	return s.list(ctx, nil, "snoozed", offset, oldestFirst)
}

func (s *Service) list(ctx context.Context, who *Identity, view string, offset int, oldestFirst bool) (Page, error) {
	s.lockRead(ctx)
	defer s.mu.Unlock()
	page := Page{Items: []Question{}}
	if who != nil {
		if err := s.valid(*who); err != nil {
			return page, err
		}
	}
	conn, err := s.beginRead(ctx, true)
	if err != nil {
		return page, err
	}
	defer conn.finish()
	where := visiblePending
	args := []any{}
	switch view {
	case "snoozed":
		where = "q.publishing=0 AND q.status='pending' AND q.snoozed_until IS NOT NULL"
	case "archived":
		where = "q.publishing=0 AND q.status!='pending'"
	}
	if who != nil {
		where = "q.publishing=0 AND q.task_id IS NULLIF(?,0)"
		args = append(args, who.TaskID)
	}
	if err := conn.QueryRowContext(ctx, `SELECT COUNT(*) FROM inbox_questions q WHERE `+visiblePending).Scan(&page.PendingCount); err != nil {
		return page, err
	}
	if who == nil && view == "pending" && offset >= page.PendingCount {
		return page, nil
	}
	pageSize := 50
	if who != nil {
		pageSize = 10
	}
	args = append(args, pageSize+1, offset)
	key, tie := "q.updated_at", "q.id"
	if oldestFirst {
		// rowid preserves insertion order for messages created in the same millisecond.
		key, tie = "q.created_at", "q.rowid"
		if view == "pending" {
			key = "q.queue_position"
		}
	}
	if view == "snoozed" {
		key, tie = "q.snoozed_until", "q.rowid"
	}
	page.Items, err = conn.questions(ctx, questionPage(where, key, tie, oldestFirst), args...)
	if err != nil {
		return page, err
	}
	if len(page.Items) > pageSize {
		page.Items = page.Items[:pageSize]
		page.HasMore = true
	}
	for i := range page.Items {
		page.Items[i].ReviewingSnooze = s.snoozeDue(page.Items[i])
	}
	return page, nil
}

// PendingCompletions returns one task's complete snapshot under the same lock
// used by writers. It deliberately does not paginate the mutable pending inbox.
func (s *Service) PendingCompletions(ctx context.Context, taskID int64) ([]Question, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if taskID < 0 {
		return nil, ErrInvalid
	}
	if err := s.reconcile(ctx); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, selectQuestion+` WHERE q.task_id IS NULLIF(?,0) AND q.publishing=0 AND q.kind='completion' AND q.status='pending' AND q.snoozed_until IS NULL`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []Question{}
	for rows.Next() {
		q, err := scan(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, q)
	}
	return items, rows.Err()
}
