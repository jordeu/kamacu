// Package kamacuaccount is the HTTP client for the Kamacu Cloud v1 API.
package kamacuaccount

import (
	"errors"
	"net/mail"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultServer = "https://kamacu.dev"
	LinkPath      = "/s/#"
	CodePath      = "/v1/codes"
	LoginPath     = "/v1/sessions"
	LogoutPath    = "/v1/session"
	AccountPath   = "/v1/account"
	SharesPath    = "/v1/shares"
)

type CodeRequest struct {
	Email string `json:"email"`
}

type Challenge struct {
	Challenge string `json:"challenge"`
}

type Login struct {
	Email     string `json:"email"`
	Challenge string `json:"challenge"`
	Code      string `json:"code"`
}

// Session is only exchanged server-to-server. Keep it out of board and MCP
// responses, including on errors.
type Session struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

type Limits struct {
	Links int   `json:"links"`
	Bytes int64 `json:"bytes"`
	Daily int   `json:"daily"`
}

type Sharing struct {
	Limits  Limits    `json:"limits"`
	Used    Limits    `json:"used"`
	ResetAt time.Time `json:"reset_at"`
}

type Account struct {
	Plan    string  `json:"plan"`
	Sharing Sharing `json:"sharing"`
	Shares  []Link  `json:"shares"`
}

// Only the local installation has task IDs, names and revisions.
type Link struct {
	ID        string    `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Bytes     int64     `json:"bytes"`
	Confirmed bool      `json:"confirmed"`
	Version   string    `json:"version,omitempty"`
	Updating  bool      `json:"updating,omitempty"`
}

type Created struct {
	Link  Link   `json:"link"`
	Token string `json:"token"`
}

var (
	ErrEmail       = errors.New("enter a valid email address")
	ErrLogin       = errors.New("sign in to your cloud server in Artifact sharing settings or the Share dialog")
	ErrCode        = errors.New("the code is incorrect or expired. Check your email or request a new code")
	ErrLimited     = errors.New("too many attempts. Wait a minute before trying again")
	ErrQuota       = errors.New("sharing limit reached. Check your usage in Artifact sharing settings")
	ErrUnavailable = errors.New("could not reach the configured cloud server. Check the URL or try again later")
	ErrPending     = errors.New("upload still in progress. Try revoking again in two minutes")
	ErrChanged     = errors.New("the shared version changed. Refresh before updating it")
	ErrMissing     = errors.New("this link is unavailable for the signed-in account")
	ErrUnknown     = errors.New("could not confirm the upload. Check your links in Artifact sharing settings before retrying")
)

var emailChars = regexp.MustCompile("^[!-~]+$")
var dnsName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
var ValidCode = regexp.MustCompile(`^[0-9]{8}$`)

// Kamacu account names are case-insensitive ASCII mailboxes. Accept a
// single bare mailbox only, never a display name, comment or SMTP command.
func NormalizeEmail(input string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(input))
	local, domain, ok := strings.Cut(email, "@")
	if !ok || len(local) > 64 || len(email) > 254 || !emailChars.MatchString(email) || !dnsName.MatchString(domain) {
		return "", ErrEmail
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email || addr.Name != "" {
		return "", ErrEmail
	}
	return email, nil
}

var errServer = errors.New("enter an HTTPS server URL with no path, query, credentials or fragment")

// NormalizeServer accepts one trusted HTTPS origin. A redirect, link or API
// response must never select the destination for credentials or an upload.
func NormalizeServer(input string) (string, error) {
	raw := strings.TrimSpace(input)
	if len(raw) > 272 || strings.ContainsAny(raw, "?#%") {
		return "", errServer
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Host == "" || (u.Path != "" && u.Path != "/") || strings.HasSuffix(u.Host, ":") {
		return "", errServer
	}
	host := strings.ToLower(u.Hostname())
	ip, ipErr := netip.ParseAddr(host)
	if len(host) > 253 || (host != "localhost" && !dnsName.MatchString(host) && (ipErr != nil || !ip.Is4())) {
		return "", errServer
	}
	// In particular, do not accept a bracketed DNS name or unparsed port.
	if authority := strings.ToLower(u.Host); authority != host && authority != host+":"+u.Port() {
		return "", errServer
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", errServer
		}
		if n != 443 {
			host += ":" + strconv.FormatUint(n, 10)
		}
	}
	return "https://" + host, nil
}

// These values are opaque. Enforce their wire formats before using one
// in a URL, a local inventory lookup or an Authorization header.
var ValidID = regexp.MustCompile(`^[0-9a-f]{64}$`)
var ValidVersion = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var ValidToken = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
var sessionFormat = regexp.MustCompile(`^[A-Za-z0-9._~-]{32,512}$`)

func ValidSession(token string) bool { return sessionFormat.MatchString(token) }
