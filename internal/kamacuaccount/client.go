package kamacuaccount

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// A client always belongs to the selected server. Transport is optional.
type Client struct {
	Server    string
	Transport http.RoundTripper
}

type replacement struct {
	version string
	data    []byte
}

func (c Client) request(ctx context.Context, method, path, token string, input, output any) error {
	server, err := NormalizeServer(c.Server)
	if err != nil {
		return err
	}
	if token != "" && !ValidSession(token) {
		return ErrLogin
	}
	var body io.Reader
	var contentType string
	var version string
	switch v := input.(type) {
	case replacement:
		body, contentType, version = bytes.NewReader(v.data), "application/zip", v.version
	case []byte:
		body, contentType = bytes.NewReader(v), "application/zip"
	case nil:
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	req, err := http.NewRequestWithContext(ctx, method, server+path, body)
	if err != nil {
		return ErrUnavailable
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if version != "" {
		req.Header.Set("If-Match", strconv.Quote(version))
	}
	client := http.Client{
		Transport:     c.Transport,
		Timeout:       25 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	upload := contentType == "application/zip"
	failed := ErrUnavailable
	if upload {
		failed = ErrUnknown
		client.Timeout = 100 * time.Second
	}
	resp, err := client.Do(req)
	if err != nil {
		return failed
	}
	defer resp.Body.Close()
	// Never relay remote bodies or transport errors into the UI or MCP.
	switch resp.StatusCode {
	case http.StatusNoContent:
		if output == nil {
			return nil
		}
	case http.StatusOK, http.StatusCreated:
		data, err := io.ReadAll(io.LimitReader(resp.Body, (512<<10)+1))
		if err == nil && len(data) <= 512<<10 && output != nil && json.Unmarshal(data, output) == nil {
			return nil
		}
	case http.StatusUnauthorized:
		if path == LoginPath {
			return ErrCode
		}
		return ErrLogin
	case http.StatusForbidden:
		return errors.New("registration is restricted on this cloud server")
	case http.StatusTooManyRequests:
		if upload && resp.Header.Get("X-Kamacu-Limit") == "sharing" {
			return ErrQuota
		}
		return ErrLimited
	case http.StatusConflict:
		return ErrPending
	case http.StatusPreconditionFailed:
		return ErrChanged
	case http.StatusNotFound:
		if strings.HasPrefix(path, SharesPath+"/") {
			return ErrMissing
		}
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		if upload {
			return errors.New("the service rejected this snapshot. Check the bundle and its size")
		}
	}
	return failed
}

func (c Client) RequestCode(ctx context.Context, email string) (Challenge, error) {
	var out Challenge
	err := c.request(ctx, "POST", CodePath, "", CodeRequest{Email: email}, &out)
	if err == nil && !ValidToken.MatchString(out.Challenge) {
		err = ErrUnavailable
	}
	return out, err
}

func (c Client) SignIn(ctx context.Context, login Login) (Session, error) {
	var out Session
	err := c.request(ctx, "POST", LoginPath, "", login, &out)
	if err == nil && (!ValidSession(out.Token) || !out.ExpiresAt.After(time.Now())) {
		err = ErrUnavailable
	}
	return out, err
}

func (c Client) SignOut(ctx context.Context, token string) error {
	return c.request(ctx, "DELETE", LogoutPath, token, nil, nil)
}

func (c Client) Account(ctx context.Context, token string) (Account, error) {
	var out Account
	err := c.request(ctx, "GET", AccountPath, token, nil, &out)
	if err == nil {
		used, limits := out.Sharing.Used, out.Sharing.Limits
		if out.Plan == "" || len(out.Plan) > 64 || out.Sharing.ResetAt.IsZero() || out.Shares == nil ||
			used.Links < 0 || used.Daily < 0 || used.Bytes < 0 ||
			limits.Links < 1 || limits.Bytes < 1 || limits.Daily < 1 {
			return Account{}, ErrUnavailable
		}
		ids := make(map[string]bool, len(out.Shares))
		for _, link := range out.Shares {
			if ids[link.ID] || !ValidID.MatchString(link.ID) || link.CreatedAt.IsZero() || link.Bytes < 1 ||
				(link.Version != "" && !ValidVersion.MatchString(link.Version)) {
				return Account{}, ErrUnavailable
			}
			ids[link.ID] = true
		}
	}
	return out, err
}

func (c Client) Create(ctx context.Context, token string, data []byte) (Created, error) {
	var out Created
	err := c.request(ctx, "POST", SharesPath, token, data, &out)
	if err == nil && (!out.Link.Confirmed || out.Link.CreatedAt.IsZero() || !ValidToken.MatchString(out.Token) || !ValidID.MatchString(out.Link.ID) || !ValidVersion.MatchString(out.Link.Version) || out.Link.Bytes < 1) {
		return Created{}, ErrUnknown
	}
	return out, err
}

// Only an explicit copy request retrieves the URL fragment. The server
// cannot supply an arbitrary URL or select a different hostname.
func (c Client) Reveal(ctx context.Context, token, id string) (string, error) {
	if !ValidID.MatchString(id) {
		return "", ErrMissing
	}
	var result Created
	if err := c.request(ctx, "GET", SharesPath+"/"+id+"/url", token, nil, &result); err != nil {
		return "", err
	}
	if !result.Link.Confirmed || result.Link.ID != id || !ValidToken.MatchString(result.Token) {
		return "", ErrUnavailable
	}
	return result.Token, nil
}

func (c Client) Update(ctx context.Context, token, id, version string, data []byte) (Link, error) {
	if !ValidID.MatchString(id) || !ValidVersion.MatchString(version) {
		return Link{}, ErrChanged
	}
	var result Link
	if err := c.request(ctx, "PUT", SharesPath+"/"+id, token, replacement{version, data}, &result); err != nil {
		return Link{}, err
	}
	if !result.Confirmed || result.Updating || result.ID != id || result.Bytes < 1 || result.CreatedAt.IsZero() ||
		!ValidVersion.MatchString(result.Version) || result.Version == version {
		return Link{}, ErrUnknown
	}
	return result, nil
}

func (c Client) Revoke(ctx context.Context, token, id string) error {
	if !ValidID.MatchString(id) {
		return ErrMissing
	}
	return c.request(ctx, "DELETE", SharesPath+"/"+id, token, nil, nil)
}
