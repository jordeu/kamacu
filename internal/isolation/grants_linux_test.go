package isolation

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Run a fake AWS executable with a fixed argv contract. This test never
// runs a user's AWS CLI, contacts the network or loads an account.
func staging(t *testing.T, m *Manager, p Plan) connections {
	t.Helper()
	var c connections
	a := &c.AWS
	a.Profile, a.Region = "test-role", "eu-west-1"
	a.Account = "111111111111"
	a.ARN = "arn:aws:sts::111111111111:assumed-role/sample/"
	a.Bucket, a.Prefix = "example-bucket", "public/"
	bin := t.TempDir()
	const script = `#!/bin/sh
set -eu
test "$PWD" = /
test -z "${AWS_SECRET_ACCESS_KEY-}"
test "$AWS_EC2_METADATA_DISABLED" = true
test "$AWS_IGNORE_CONFIGURED_ENDPOINT_URLS" = true
test "$1 $2 $3 $4 $5 $6 $7 $8" = '--profile test-role --region eu-west-1 --output json --no-cli-pager --no-cli-auto-prompt'
shift 8
case "$*" in
  'sts get-caller-identity') echo '{"Account":"111111111111","Arn":"arn:aws:sts::111111111111:assumed-role/sample/session","UserId":"public-id","Private":"redacted-field"}' ;;
  's3api list-objects-v2 --bucket example-bucket --expected-bucket-owner 111111111111 --prefix public/ --max-keys 20 --no-paginate') echo '{"Contents":[{"Key":"public/file.txt","Size":4,"Private":"redacted-field"}]}' ;;
  *) exit 99 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "aws"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("AWS_SECRET_ACCESS_KEY", "fake-host-canary")
	if err := os.MkdirAll(filepath.Join(m.root, "connections"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(m.root, "connections", p.connectionFile()), c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPrivateConnections(t *testing.T) {
	m, _ := fixture(t)
	p, err := Resolve(t.Context(), m.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	p.Access.AWS = true
	c := staging(t, m, p)
	file := filepath.Join(m.root, "connections", p.connectionFile())
	if _, err := m.connections(p); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := m.connections(p); err == nil {
		t.Fatal("read an exposed connection file")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(file, filepath.Join(m.root, "shared")); err != nil {
		t.Fatal(err)
	}
	if _, err := m.connections(p); err == nil {
		t.Fatal("accepted hardlinked config")
	}
	c.AWS.ARN = "arn:aws:sts::111111111111:assumed-role/"
	if err := writeJSON(file, c); err != nil {
		t.Fatal(err)
	}
	if _, err := m.connections(p); err == nil {
		t.Fatal("accepted unpinned role")
	}
	p.Access.AWS = false
	if got, err := m.connections(p); err != nil || got.AWS.Profile != "" {
		t.Fatalf("disabled connection retained %v", err)
	}
}

func TestSmolVMGrants(t *testing.T) {
	if *testBinary == "" {
		t.Skip("requires explicit Linux SmolVM opt-in")
	}
	m, _ := fixture(t)
	m.helper = *testBinary
	ctx := t.Context()
	on := true
	if err := Save(ctx, m.db, Change{Revision: 1, Scope: "project", ID: 1, Enabled: &on, Access: Access{AWS: true}}); err != nil {
		t.Fatal(err)
	}
	p, err := Resolve(ctx, m.db, 1)
	if err != nil {
		t.Fatal(err)
	}
	c := staging(t, m, p)
	launch, err := m.Launch(ctx, p, false, false)
	if err != nil {
		t.Fatal(err)
	}
	key := launch.Machine
	t.Cleanup(func() {
		if err := m.Discard(context.Background(), 1, key); err != nil {
			t.Error(err)
		}
	})
	get := func() *machine { x, _ := m.active.Load(int64(1)); return x.(*machine) }
	run := func(command, want string) {
		t.Helper()
		out, err := get().run(ctx, "exec", "--stream", "--", "/bin/su", "-s", "/bin/sh", "-c", "/opt/tools/bin/aws "+command, "worker")
		if want == "" {
			if err == nil {
				t.Error("allowed", command)
			}
			return
		}
		if err != nil || !strings.Contains(string(out), want) || strings.Contains(string(out), "redacted-field") || strings.Contains(string(out), "fake-host-canary") {
			t.Fatalf("unexpected operation result: %.90s, %v", out, err)
		}
	}
	const identityCommand = "sts get-caller-identity --profile staging"
	const list = "s3api list-objects-v2 --profile staging --bucket example-bucket --prefix "
	run(identityCommand, "public-id")
	run(list+"public/", "public/file.txt")
	run(list+"private/", "")
	run("sts get-caller-identity --profile production", "")
	info, err := m.Info(ctx, 1)
	if err != nil || info.Expires == nil || !info.Running {
		t.Fatal("missing lease")
	}
	data, _ := json.Marshal(info)
	if strings.Contains(string(data), "test-role") {
		t.Fatal("exposed credential configuration")
	}
	// The host socket must reject a local process of the correct UID with
	// a different PID. Even a well-formed request cannot select a task.
	conn, err := net.DialTimeout("unix", filepath.Join(get().sockets, "ops.sock"), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetDeadline(time.Now().Add(time.Second))
	_ = writeFrame(conn, operation{V: 1, Op: identity, Profile: "staging"}, 4096)
	if _, err = readFrame(conn, 16384); err == nil {
		t.Error("accepted a different host process")
	}
	conn.Close()
	m.Detach(1)
	if err = m.Restore(ctx, 1, key); err != nil {
		t.Fatal(err)
	}
	resumed, _ := m.Info(ctx, 1)
	if resumed.Expires == nil || resumed.Expires.Unix() != info.Expires.Unix() {
		t.Fatal("restart renewed the grant")
	}
	run(identityCommand, "public-id")
	c.AWS.Account = "222222222222"
	if err := writeJSON(filepath.Join(m.root, "connections", p.connectionFile()), c); err != nil {
		t.Fatal(err)
	}
	run(identityCommand, "")
	// A lease expiry closes the bridges but does not strand drafts.
	m.Detach(1)
	c.AWS.Account = "111111111111"
	if err := writeJSON(filepath.Join(m.root, "connections", p.connectionFile()), c); err != nil {
		t.Fatal(err)
	}
	// Same grants, but this is a different file than the one the guest
	// started with. Rebinding may preserve PTYs but may not grant it.
	if err = m.Restore(ctx, 1, key); err != nil {
		t.Fatal(err)
	}
	run(identityCommand, "")
	if get().broker.live() {
		t.Fatal("server restart reauthorized replaced credentials")
	}
	if err = m.Stop(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Launch(ctx, p, false, false); err != nil {
		t.Fatal(err)
	}
	run(identityCommand, "public-id")
	m.Detach(1)
	if _, err = m.db.Exec("UPDATE task_machines SET lease_until=0 WHERE task_id=1"); err != nil {
		t.Fatal(err)
	}
	if err = m.Restore(ctx, 1, key); err != nil {
		t.Fatal(err)
	}
	run(identityCommand, "")
	if _, err = m.Changes(ctx, 1, key); err != nil {
		t.Fatal("review after expiry", err)
	}
	if _, err = m.Launch(ctx, p, false, false); err != nil {
		t.Fatal("Bash after expiry", err)
	}
	if err = m.Stop(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(m.root, "connections", p.connectionFile())); err != nil {
		t.Fatal(err)
	}
	if err = m.OpenReview(ctx, 1, "different"); err == nil {
		t.Fatal("opened wrong disk")
	}
	if err = m.OpenReview(ctx, 1, key); err != nil {
		t.Fatal("credential-free review", err)
	}
	if _, err = m.Changes(ctx, 1, key); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Launch(ctx, p, false, false); err == nil {
		t.Fatal("terminal allowed during review")
	}
	run(identityCommand, "")
	if err = Save(ctx, m.db, Change{Revision: 2, Scope: "project", ID: 1, Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	m.RevokeChanged()
	if get().broker.attached() {
		t.Error("revoked machine remained attached")
	}
	if _, err = m.Changes(ctx, 1, key); err == nil {
		t.Error("review with mismatched policy")
	}
}
