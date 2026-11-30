package cloudprov

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

// The sign-in of a storage that uses OAuth, done from a browser on the person's own computer. The panel runs on a server with no
// browser, so it makes the address to open and keeps what it needs for the second step in OAuthPendingFile. After the sign-in the
// browser is sent to an address on the person's own machine (localhost:53682) that nothing answers; the person copies the address
// from the address bar and pastes it back. Storage that shows a code instead (HiDrive) takes the code. What differs between
// providers (addresses, scopes, redirect) comes from rclone itself, in internal/remote, so this package imports no rclone.
const (
	OAuthPendingFile = "/etc/mpn/oauth-pending.json"
	OAuthLifetime    = 15 * time.Minute
)

// oauthTypes are the storage the panel signs in to itself. The others with a browser sign-in still take a token pasted from
// `rclone authorize`: Google Drive has its own flow, and Jottacloud asks questions of its own. A test of internal/remote checks that
// rclone offers an OAuth configuration for each of these.
var oauthTypes = map[string]bool{
	"box": true, "drive": true, "dropbox": true, "hidrive": true, "huaweidrive": true, "kdrive": true, "onedrive": true, "pcloud": true,
	"premiumizeme": true, "putio": true, "sharefile": true, "yandex": true, "zoho": true,
}

// OAuthSupported says whether the panel can sign in to this type of storage itself.
func OAuthSupported(typ string) bool { return oauthTypes[typ] }

// OAuthPending is the sign-in that was started and not finished. The secret of an app of the person's own is kept here until the
// token is made, in a file only root reads.
type OAuthPending struct {
	Type         string            `json:"type"`
	URL          string            `json:"url"`
	State        string            `json:"state"`
	Verifier     string            `json:"verifier,omitempty"`  // PKCE
	ClientID     string            `json:"client_id,omitempty"` // empty: the app of rclone
	ClientSecret string            `json:"client_secret,omitempty"`
	CodeShown    bool              `json:"code_shown,omitempty"` // the storage shows a code instead of sending the browser to an address
	Values       map[string]string `json:"values,omitempty"`     // the other settings of the form (a region, for example), without the token
	Expires      int64             `json:"expires"`
}

// Expired says whether the time to finish the sign-in has passed.
func (p OAuthPending) Expired(now time.Time) bool { return now.Unix() >= p.Expires }

// LoadOAuthPending returns the sign-in waiting for its answer, or an error that wraps os.ErrNotExist when there is none.
func LoadOAuthPending(path string) (OAuthPending, error) {
	var p OAuthPending
	b, err := os.ReadFile(path)
	if err != nil {
		return p, err
	}
	if err := json.Unmarshal(b, &p); err != nil {
		return p, fmt.Errorf("%s: %w", path, err)
	}
	if !OAuthSupported(p.Type) || p.State == "" || p.URL == "" {
		return p, fmt.Errorf("%s is incomplete", path)
	}
	return p, nil
}

// SaveOAuthPending writes the waiting sign-in so that only root reads it.
func SaveOAuthPending(path string, p OAuthPending) error {
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	return WritePrivate(path, b)
}

var appKeyRe = regexp.MustCompile(`^[A-Za-z0-9._~+/=-]{8,200}$`)

// ValidOAuthClient checks the app of the person's own. Both empty means the app of rclone. A secret without an id is refused.
func ValidOAuthClient(id, secret string) error {
	if id == "" && secret == "" {
		return nil
	}
	if id == "" || !appKeyRe.MatchString(id) || (secret != "" && !appKeyRe.MatchString(secret)) {
		return errors.New("the client ID and the client secret are letters and digits only; copy them whole")
	}
	return nil
}

// RandomURLSafe returns n random bytes as text that is safe in an address.
func RandomURLSafe(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// ParseOAuthAnswer takes what the person pasted: the whole address the browser shows after the sign-in, or only the code. An
// address must carry the state of this request, so an answer made for another request is refused. The other parameters of the
// address are returned too: some storage tells there which server holds the account (pCloud, ShareFile).
func ParseOAuthAnswer(answer, state string) (code string, form url.Values, err error) {
	answer = strings.TrimSpace(answer)
	if answer == "" || len(answer) > 4096 || strings.ContainsAny(answer, " \r\n\t") {
		return "", nil, errors.New("paste the address from the address bar, or the code, without spaces")
	}
	if !strings.Contains(answer, "?") && !strings.Contains(answer, "=") {
		return answer, url.Values{}, nil // a bare code
	}
	i := strings.Index(answer, "?")
	if i < 0 {
		return "", nil, errors.New("the address has no code in it")
	}
	q, err := url.ParseQuery(strings.SplitN(answer[i+1:], "#", 2)[0])
	if err != nil {
		return "", nil, errors.New("the address is not valid")
	}
	if e := q.Get("error"); e != "" {
		return "", nil, fmt.Errorf("cloud-denied: access was refused (%s)", e)
	}
	if q.Get("state") != state {
		return "", nil, errors.New("the address is not from this sign-in; start again")
	}
	code = q.Get("code")
	if code == "" {
		return "", nil, errors.New("the address has no code in it")
	}
	return code, q, nil
}

// CheckOAuthStart checks the form that starts a sign-in: a supported type and the settings of its form, which are all optional
// here (an app of the person's own, a region). The token is what the sign-in makes, so one given by hand is refused.
func CheckOAuthStart(s Settings) (Settings, error) {
	if !OAuthSupported(s.Type) {
		return s, fmt.Errorf("the panel cannot sign in to %q itself", s.Type)
	}
	if s.Values["token"] != "" {
		return s, errors.New("the token is made by the sign-in; leave it empty")
	}
	if err := ValidOAuthClient(strings.TrimSpace(s.Values["client_id"]), strings.TrimSpace(s.Values["client_secret"])); err != nil {
		return s, err
	}
	probe := Settings{Type: s.Type, Values: map[string]string{"token": `{"access_token":"x"}`}}
	for k, v := range s.Values {
		probe.Values[k] = v
	}
	probe.Values["token"] = `{"access_token":"x"}`
	if _, err := probe.Check(); err != nil {
		return s, err
	}
	clean := Settings{Type: s.Type, Values: map[string]string{}}
	for k, v := range s.Values {
		if v = strings.TrimSpace(v); v != "" && k != "token" {
			clean.Values[k] = v
		}
	}
	return clean, nil
}
