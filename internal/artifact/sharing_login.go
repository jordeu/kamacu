package artifact

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	account "kamacu/internal/kamacuaccount"
)

// Only the host sees the session. It is separate from task files, SQLite,
// browser storage, the bundled revision tree and MCP responses.
type localSession struct {
	Server string `json:"server"`
	Email  string `json:"email"`
	account.Session
}

var errSessionFile = errors.New("could not access the private Kamacu account session on this host")
var errSignedIn = errors.New("already signed in. Sign out in Settings before changing servers or accounts")

func (s *Sharing) sessionPath() string {
	return filepath.Join(s.Artifacts.Root, ".kamacu-session.json")
}

func (s *Sharing) session() (localSession, error) {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	return s.readSession()
}

// Caller holds sessionMu. A sign-out or expiry discovered by a late network
// response must never clear a more recent login.
func (s *Sharing) readSession() (localSession, error) {
	name := s.sessionPath()
	info, err := os.Lstat(name)
	if errors.Is(err, os.ErrNotExist) {
		return localSession{}, nil
	}
	if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) || info.Size() > 4096 {
		return localSession{}, errSessionFile
	}
	data, err := os.ReadFile(name)
	var sess localSession
	if err != nil || json.Unmarshal(data, &sess) != nil || !account.ValidSession(sess.Token) {
		return localSession{}, errSessionFile
	}
	if server, err := account.NormalizeServer(sess.Server); err != nil || server != sess.Server {
		return localSession{}, errSessionFile
	}
	if email, err := account.NormalizeEmail(sess.Email); err != nil || email != sess.Email {
		return localSession{}, errSessionFile
	}
	// Comparisons across reads must also work with non-UTC server times.
	sess.ExpiresAt = sess.ExpiresAt.UTC()
	if !time.Now().Before(sess.ExpiresAt) {
		if os.Remove(name) != nil {
			return localSession{}, errSessionFile
		}
		return localSession{}, nil
	}
	return sess, nil
}

func (s *Sharing) forget(sess localSession) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	current, err := s.readSession()
	if err != nil {
		return err
	}
	if current == sess && current.Token != "" && os.Remove(s.sessionPath()) != nil {
		return errSessionFile
	}
	return nil
}

func (s *Sharing) saveSession(sess localSession) error {
	s.sessionMu.Lock()
	defer s.sessionMu.Unlock()
	f, err := os.CreateTemp(s.Artifacts.Root, ".kamacu-session-*")
	if err != nil {
		return errSessionFile
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(sess)
	if closeErr := f.Close(); err != nil || closeErr != nil || os.Rename(f.Name(), s.sessionPath()) != nil {
		return errSessionFile
	}
	return nil
}

func (s *Sharing) client(server string) account.Client {
	return account.Client{Server: server, Transport: s.Transport}
}

func (sess localSession) target() ShareTarget {
	return ShareTarget{ServiceURL: sess.Server, Account: sess.Email}
}

func (s *Sharing) current(ctx context.Context) (localSession, error) {
	server, err := s.server(ctx)
	if err != nil {
		return localSession{}, err
	}
	sess, err := s.session()
	if err != nil {
		return localSession{}, err
	}
	if sess.Token == "" {
		return localSession{Server: server}, nil
	}
	if sess.Server != server {
		return localSession{}, ErrShareChanged
	}
	return sess, nil
}

func (s *Sharing) signedIn(ctx context.Context, expected *ShareTarget) (localSession, error) {
	sess, err := s.current(ctx)
	if err != nil {
		return localSession{}, err
	}
	if expected != nil && *expected != sess.target() {
		return localSession{}, ErrShareChanged
	}
	if sess.Token == "" {
		return localSession{}, account.ErrLogin
	}
	return sess, nil
}

// Email and code submissions must be for the origin displayed on the
// form. A stale browser tab must never log in to a newly selected server.
func (s *Sharing) loginClient(ctx context.Context, server string) (account.Client, error) {
	sess, err := s.current(ctx)
	if err != nil {
		return account.Client{}, err
	}
	if sess.Server != server {
		return account.Client{}, ErrShareChanged
	}
	if sess.Token != "" {
		return account.Client{}, errSignedIn
	}
	return s.client(sess.Server), nil
}

func (s *Sharing) RequestCode(ctx context.Context, server, address string) (account.Challenge, error) {
	if !s.mu.TryLock() {
		return account.Challenge{}, ErrSharingBusy
	}
	defer s.mu.Unlock()
	client, err := s.loginClient(ctx, server)
	if err != nil {
		return account.Challenge{}, err
	}
	email, err := account.NormalizeEmail(address)
	if err != nil {
		return account.Challenge{}, err
	}
	return client.RequestCode(ctx, email)
}

func (s *Sharing) SignIn(ctx context.Context, server string, login account.Login) error {
	if !s.mu.TryLock() {
		return ErrSharingBusy
	}
	defer s.mu.Unlock()
	client, err := s.loginClient(ctx, server)
	if err != nil {
		return err
	}
	login.Email, err = account.NormalizeEmail(login.Email)
	if err != nil || !account.ValidToken.MatchString(login.Challenge) || !account.ValidCode.MatchString(login.Code) {
		return account.ErrCode
	}
	session, err := client.SignIn(ctx, login)
	if err != nil {
		return err
	}
	if err := s.saveSession(localSession{Server: client.Server, Email: login.Email, Session: session}); err != nil {
		_ = client.SignOut(ctx, session.Token)
		return err
	}
	s.Artifacts.wakeSharing()
	return nil
}

func (s *Sharing) SignOut(ctx context.Context, expected ShareTarget) error {
	if !s.mu.TryLock() {
		return ErrSharingBusy
	}
	defer s.mu.Unlock()
	current, err := s.session()
	if err != nil || current.Token == "" {
		return err
	}
	if current.target() != expected {
		return ErrShareChanged
	}
	if err = s.forget(current); err != nil {
		return err
	}
	if err = s.client(current.Server).SignOut(ctx, current.Token); err != nil && !errors.Is(err, account.ErrLogin) {
		return errors.New("signed out locally. Could not confirm remote sign-out. The remote session will expire automatically")
	}
	return nil
}

func (s *Sharing) accountError(sess localSession, err error) error {
	if errors.Is(err, account.ErrLogin) {
		if forgetErr := s.forget(sess); forgetErr != nil {
			return forgetErr
		}
	}
	return err
}
