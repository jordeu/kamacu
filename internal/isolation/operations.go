package isolation

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	checks   = "github.pullRequest.checks"
	view     = "github.pullRequest.view"
	identity = "aws.identity"
	listing  = "aws.list"
)

type operation struct {
	V       int    `json:"v"`
	Op      string `json:"op"`
	PR      int    `json:"pr,omitempty"`
	Profile string `json:"profile,omitempty"`
	Bucket  string `json:"bucket,omitempty"`
	Prefix  string `json:"prefix,omitempty"`
}

type reply struct {
	Code  int             `json:"code"`
	Data  json.RawMessage `json:"data,omitempty"`
	Error string          `json:"error,omitempty"`
}

func parseArgs(tool string, a []string) (operation, bool) {
	req := operation{V: 1}
	switch {
	case tool == "gh" && len(a) == 5 && a[0] == "pr" && a[3] == "--json":
		n, err := strconv.Atoi(a[2])
		if err != nil || n < 1 || strconv.Itoa(n) != a[2] {
			return req, false
		}
		req.PR = n
		switch {
		case a[1] == "checks" && a[4] == "name,state":
			req.Op = checks
		case a[1] == "view" && a[4] == "number,state,headRefOid":
			req.Op = view
		default:
			return req, false
		}
	case tool == "aws" && slices.Equal(a, []string{"sts", "get-caller-identity", "--profile", "staging"}):
		req.Op = identity
		req.Profile = "staging"
	case tool == "aws" && len(a) == 8 && a[0] == "s3api" && a[1] == "list-objects-v2" && a[2] == "--profile" && a[3] == "staging" && a[4] == "--bucket" && a[6] == "--prefix":
		req.Op = listing
		req.Profile = "staging"
		req.Bucket = a[5]
		req.Prefix = a[7]
	default:
		return req, false
	}
	return req, true
}

func writeFrame(w io.Writer, obj any, max int) error {
	p, err := json.Marshal(obj)
	if err != nil || len(p) > max {
		return errors.New("operation exceeds frame limit")
	}
	frame := binary.BigEndian.AppendUint32(nil, uint32(len(p)))
	_, err = io.Copy(w, bytes.NewReader(append(frame, p...)))
	return err
}
func readFrame(r io.Reader, max int) ([]byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	n := binary.BigEndian.Uint32(header[:])
	if n == 0 || n > uint32(max) {
		return nil, errors.New("invalid request size")
	}
	buf := make([]byte, n)
	_, err := io.ReadFull(r, buf)
	return buf, err
}

func LinkedCommand(tool string, args []string, out, diagnostic io.Writer) int {
	req, ok := parseArgs(tool, args)
	if !ok {
		fmt.Fprintln(diagnostic, "Kamacu supports gh pr checks N --json name,state, gh pr view N --json number,state,headRefOid, aws sts get-caller-identity --profile staging and approved S3 prefix listings only.")
		return 2
	}
	c, err := net.DialTimeout("unix", "/run/kamacu/ops.sock", 2*time.Second)
	if err != nil {
		fmt.Fprintln(diagnostic, "Kamacu host operations are off for this task.")
		return 1
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(16 * time.Second))
	if writeFrame(c, req, 4096) != nil {
		return 1
	}
	buf, err := readFrame(c, 16384)
	var r reply
	if err != nil || json.Unmarshal(buf, &r) != nil {
		fmt.Fprintln(diagnostic, "Kamacu broker unavailable or grant expired.")
		return 1
	}
	if r.Error != "" {
		fmt.Fprintln(diagnostic, r.Error)
		return 1
	}
	fmt.Fprintln(out, string(r.Data))
	return r.Code
}

// The wire schema is flat. Reject repeated, case-folded and even empty
// extra fields. Never unmarshal the guest directly into command arguments.
func readOperation(r io.Reader) (operation, error) {
	var req operation
	bad := errors.New("invalid operation")
	buf, err := readFrame(r, 4096)
	if err != nil {
		return req, bad
	}
	d := json.NewDecoder(bytes.NewReader(buf))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return req, bad
	}
	fields := map[string]any{"v": &req.V, "op": &req.Op, "pr": &req.PR, "profile": &req.Profile, "prefix": &req.Prefix, "bucket": &req.Bucket}
	count := 0
	for d.More() {
		k, err := d.Token()
		name, ok := k.(string)
		if err != nil || !ok || fields[name] == nil || d.Decode(fields[name]) != nil {
			return req, bad
		}
		delete(fields, name)
		count++
	}
	if t, err := d.Token(); err != nil || t != json.Delim('}') || d.Decode(new(any)) != io.EOF || req.V != 1 {
		return req, bad
	}
	switch req.Op {
	case checks, view:
		if req.PR > 0 && count == 3 {
			return req, nil
		}
	case identity:
		if req.Profile == "staging" && count == 3 {
			return req, nil
		}
	case listing:
		if req.Profile == "staging" && req.Bucket != "" && req.Prefix != "" && count == 5 {
			return req, nil
		}
	}
	return req, bad
}

func (b *broker) serveOperation(conn net.Conn) {
	denied := reply{Code: 1, Error: "Operation unavailable for this task or resource."}
	req, err := readOperation(conn)
	if err != nil || !b.authorized() {
		_ = writeFrame(conn, denied, 16384)
		return
	}
	ctx, cancel := context.WithTimeout(b.ctx, 10*time.Second)
	defer cancel()
	var res reply
	switch req.Op {
	case checks, view:
		res, err = b.github(ctx, req)
	case identity, listing:
		res, err = b.aws(ctx, req)
	}
	if err != nil || !b.authorized() {
		res = denied
	}
	_ = writeFrame(conn, res, 16384)
}

var errDenied = errors.New("provider request refused")

func (b *broker) github(ctx context.Context, r operation) (reply, error) {
	g := b.auth.GitHub
	if !b.plan.Access.GitHub || g.Number != r.PR {
		return reply{}, errDenied
	}
	get := func(path string, data any) error {
		req, err := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/"+g.Repository+path, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+g.Token)
		req.Header.Set("Accept", "application/vnd.github+json")
		if !b.authorized() {
			return errDenied
		}
		resp, err := b.owner.client.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return errDenied
		}
		return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(data)
	}
	var pr struct {
		Number int
		State  string
		Merged bool
		Head   struct{ SHA string }
	}
	if err := get(fmt.Sprintf("/pulls/%d", r.PR), &pr); err != nil || pr.Head.SHA != g.Head || pr.Number != g.Number {
		return reply{}, errDenied
	}
	if r.Op == view {
		state := strings.ToUpper(pr.State)
		if pr.Merged {
			state = "MERGED"
		}
		if !slices.Contains([]string{"OPEN", "CLOSED", "MERGED"}, state) {
			return reply{}, errDenied
		}
		data, _ := json.Marshal(map[string]any{"number": pr.Number, "state": state, "headRefOid": g.Head})
		return reply{Data: data}, nil
	}
	type check struct {
		Name  string `json:"name"`
		State string `json:"state"`
	}
	var runs struct {
		Count int                                         `json:"total_count"`
		Runs  []struct{ Name, Status, Conclusion string } `json:"check_runs"`
	}
	var status struct {
		Count    int `json:"total_count"`
		Statuses []struct{ Context, State string }
	}
	if get("/commits/"+g.Head+"/check-runs?per_page=100", &runs) != nil || runs.Count != len(runs.Runs) || get("/commits/"+g.Head+"/status?per_page=100", &status) != nil || status.Count != len(status.Statuses) {
		return reply{}, errDenied
	}
	all := []check{}
	for _, v := range runs.Runs {
		state := v.Conclusion
		if state == "" {
			state = v.Status
		}
		all = append(all, check{v.Name, strings.ToUpper(state)})
	}
	for _, v := range status.Statuses {
		all = append(all, check{v.Context, strings.ToUpper(v.State)})
	}
	code := 0
	for _, c := range all {
		if len(c.Name) > 128 || strings.IndexFunc(c.Name, unicode.IsControl) >= 0 || !safeName.MatchString(c.State) {
			return reply{}, errDenied
		}
		switch c.State {
		case "SUCCESS", "NEUTRAL", "SKIPPED":
		case "IN_PROGRESS", "QUEUED", "WAITING", "PENDING", "REQUESTED":
			if code == 0 {
				code = 8
			}
		default:
			code = 1
		}
	}
	if len(all) == 0 || len(all) > 100 {
		return reply{}, errDenied
	}
	data, _ := json.Marshal(all)
	return reply{Code: code, Data: data}, nil
}

func (b *broker) aws(ctx context.Context, r operation) (reply, error) {
	a := b.auth.AWS
	if !b.plan.Access.AWS || (r.Op == listing && (r.Prefix != a.Prefix || r.Bucket != a.Bucket)) {
		return reply{}, errDenied
	}
	exe, err := installed("aws")
	if err != nil {
		return reply{}, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return reply{}, err
	}
	run := func(dest any, args ...string) error {
		if !b.authorized() {
			return errDenied
		}
		cmd := exec.CommandContext(ctx, exe, append([]string{"--profile", a.Profile, "--region", a.Region, "--output", "json", "--no-cli-pager", "--no-cli-auto-prompt"}, args...)...)
		cmd.Dir = "/"
		cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "AWS_EC2_METADATA_DISABLED=true", "AWS_IGNORE_CONFIGURED_ENDPOINT_URLS=true"}
		buf := limitedBuffer{limit: 65536}
		cmd.Stdout = &buf
		if err := cmd.Run(); err != nil {
			return errDenied
		}
		return json.Unmarshal(buf.Bytes(), dest)
	}
	var caller struct{ Account, Arn, UserId string }
	if run(&caller, "sts", "get-caller-identity") != nil || caller.Account != a.Account || !strings.HasPrefix(caller.Arn, a.ARN) {
		return reply{}, errDenied
	}
	if r.Op == identity {
		data, _ := json.Marshal(caller)
		return reply{Data: data}, nil
	}
	var result struct {
		Contents []struct {
			Key  string
			Size int64
		}
		IsTruncated bool
	}
	if run(&result, "s3api", "list-objects-v2", "--bucket", a.Bucket, "--expected-bucket-owner", a.Account, "--prefix", a.Prefix, "--max-keys", "20", "--no-paginate") != nil {
		return reply{}, errDenied
	}
	for _, o := range result.Contents {
		if !strings.HasPrefix(o.Key, a.Prefix) || len(o.Key) > 512 || strings.IndexFunc(o.Key, unicode.IsControl) >= 0 {
			return reply{}, errDenied
		}
	}
	data, _ := json.Marshal(result)
	return reply{Data: data}, nil
}
