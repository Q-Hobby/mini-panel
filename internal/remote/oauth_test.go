package remote

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"mpn/internal/cloudprov"
)

// Every storage the panel signs in to itself must give an address to open from rclone's own settings.
func TestOAuthBeginForEveryStorage(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, p := range cloudprov.Providers {
		if !cloudprov.OAuthSupported(p.Type) {
			continue
		}
		if !p.OAuth {
			t.Errorf("%s is signed in to by the panel but is not marked OAuth in the list", p.Type)
		}
		s := cloudprov.Settings{Type: p.Type, Values: map[string]string{}}
		if p.Type == "zoho" {
			s.Values["region"] = "com"
		}
		got, err := OAuthBegin(context.Background(), s, now)
		if err != nil {
			t.Errorf("%s: %v", p.Type, err)
			continue
		}
		u, err := url.Parse(got.URL)
		if err != nil || u.Scheme != "https" || u.Host == "" {
			t.Errorf("%s: address %q", p.Type, got.URL)
			continue
		}
		q := u.Query()
		if q.Get("state") != got.State || q.Get("client_id") == "" || q.Get("redirect_uri") == "" {
			t.Errorf("%s: missing parameters in %s", p.Type, got.URL)
		}
		if (got.Verifier != "") != (q.Get("code_challenge") != "") {
			t.Errorf("%s: verifier and challenge disagree", p.Type)
		}
		if got.CodeShown != (q.Get("redirect_uri") == "urn:ietf:wg:oauth:2.0:oob") {
			t.Errorf("%s: code_shown is wrong for redirect %s", p.Type, q.Get("redirect_uri"))
		}
		if got.Expires != now.Add(cloudprov.OAuthLifetime).Unix() {
			t.Errorf("%s: expiry", p.Type)
		}
	}
}

func TestOAuthBeginUsesTheAppOfThePerson(t *testing.T) {
	s := cloudprov.Settings{Type: "box", Values: map[string]string{"client_id": "myclient1234", "client_secret": "mysecret1234"}}
	got, err := OAuthBegin(context.Background(), s, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.URL, "client_id=myclient1234") || got.ClientID != "myclient1234" || got.ClientSecret != "mysecret1234" {
		t.Fatalf("the app of the person is not used: %+v", got)
	}
	if _, err := OAuthBegin(context.Background(), cloudprov.Settings{Type: "s3"}, time.Now()); err == nil {
		t.Fatal("a storage without a browser sign-in must be refused")
	}
}

func TestOAuthEndRefusesAnAnswerOfAnotherSignIn(t *testing.T) {
	p, err := OAuthBegin(context.Background(), cloudprov.Settings{Type: "dropbox"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := OAuthEnd(context.Background(), p, "http://localhost:53682/?state=other&code=abc"); err == nil {
		t.Fatal("an answer with another state must be refused")
	}
}
