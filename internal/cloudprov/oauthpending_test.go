package cloudprov

import (
	"path/filepath"
	"testing"
	"time"
)

func TestParseOAuthAnswer(t *testing.T) {
	cases := []struct {
		in, want string
		bad      bool
	}{
		{"sl.B12345678", "sl.B12345678", false},
		{"http://localhost:53682/?state=s1&code=abc123", "abc123", false},
		{"http://127.0.0.1:53682/?code=abc&state=s1#", "abc", false},
		{"http://localhost:53682/?code=abc&state=other", "", true},
		{"http://localhost:53682/?state=s1&error=access_denied", "", true},
		{"http://localhost:53682/?state=s1", "", true},
		{"two words", "", true},
		{"", "", true},
	}
	for _, c := range cases {
		got, _, err := ParseOAuthAnswer(c.in, "s1")
		if (err != nil) != c.bad || got != c.want {
			t.Errorf("%q: got %q, %v", c.in, got, err)
		}
	}
}

func TestParseOAuthAnswerKeepsTheOtherParameters(t *testing.T) {
	_, form, err := ParseOAuthAnswer("https://oauth.rclone.org/?state=s1&code=c&subdomain=acme&apicp=sharefile.com", "s1")
	if err != nil || form.Get("subdomain") != "acme" || form.Get("apicp") != "sharefile.com" {
		t.Fatalf("form %v err %v", form, err)
	}
}

func TestCheckOAuthStart(t *testing.T) {
	ok, err := CheckOAuthStart(Settings{Type: "box", Values: map[string]string{"client_id": " myclient1234 ", "client_secret": "mysecret1234"}})
	if err != nil || ok.Values["client_id"] != "myclient1234" {
		t.Fatalf("good form: %+v %v", ok, err)
	}
	if _, err := CheckOAuthStart(Settings{Type: "box"}); err != nil {
		t.Fatalf("the app of the person is optional: %v", err)
	}
	for name, s := range map[string]Settings{
		"unsupported type":  {Type: "s3"},
		"token by hand":     {Type: "box", Values: map[string]string{"token": `{"access_token":"x"}`}},
		"secret without id": {Type: "box", Values: map[string]string{"client_secret": "mysecret1234"}},
		"bad client":        {Type: "box", Values: map[string]string{"client_id": "has space!"}},
		"foreign key":       {Type: "box", Values: map[string]string{"key_file": "/etc/shadow"}},
	} {
		if _, err := CheckOAuthStart(s); err == nil {
			t.Errorf("%s must be refused", name)
		}
	}
}

func TestOAuthPendingFileRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "oauth-pending.json")
	p := OAuthPending{Type: "box", URL: "https://x/?state=s", State: "s", Expires: time.Now().Add(time.Minute).Unix(), Values: map[string]string{"region": "com"}}
	if err := SaveOAuthPending(path, p); err != nil {
		t.Fatal(err)
	}
	back, err := LoadOAuthPending(path)
	if err != nil || back.State != "s" || back.Values["region"] != "com" || back.Expired(time.Now()) {
		t.Fatalf("round trip: %+v %v", back, err)
	}
	if _, err := LoadOAuthPending(filepath.Join(t.TempDir(), "none.json")); err == nil {
		t.Fatal("a missing file must be an error")
	}
}
