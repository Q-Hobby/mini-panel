package remote

// The browser sign-in of the storage that uses OAuth. rclone knows, for each backend, the address to sign in at, the scopes, the
// redirect address and the small things some of them need after the token (pCloud and ShareFile learn the server of the account from
// the answer, OneDrive asks which drive to use). This file asks rclone for all of that, so every such backend works the same way and
// no address is written here by hand.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/rclone/rclone/fs"
	"github.com/rclone/rclone/fs/config"
	"github.com/rclone/rclone/fs/config/configmap"
	"github.com/rclone/rclone/fs/fshttp"
	"github.com/rclone/rclone/lib/oauthutil"

	"mpn/internal/cloudprov"
)

// oauthOptions asks the backend how it signs in, with the settings the person gave (a region, for example).
func oauthOptions(ctx context.Context, typ string, m configmap.Mapper) (*fs.RegInfo, *oauthutil.Options, string, error) {
	ri, err := fs.Find(typ)
	if err != nil {
		return nil, nil, "", err
	}
	out, err := ri.Config(ctx, RemoteName, m, fs.ConfigIn{})
	// Google Drive asks first which app to use before it comes to the sign-in; the answer to a yes/no is its default (the app of rclone).
	for i := 0; err == nil && out != nil && out.OAuth == nil && out.State != "" && i < 8; i++ {
		in := fs.ConfigIn{State: out.State, Result: out.Result}
		if o := out.Option; o != nil {
			in.Result = o.String()
		}
		out, err = ri.Config(ctx, RemoteName, m, in)
	}
	if err != nil || out == nil {
		return nil, nil, "", fmt.Errorf("cloud-badsettings: %v", err)
	}
	opt, ok := out.OAuth.(*oauthutil.Options)
	if !ok || opt == nil || opt.OAuth2Config == nil {
		return nil, nil, "", fmt.Errorf("%s does not sign in through a browser here; paste a token made with rclone authorize", typ)
	}
	if opt.OAuth2Config.ClientCredentialFlow {
		return nil, nil, "", fmt.Errorf("%s does not sign in through a browser", typ)
	}
	return ri, opt, out.State, nil
}

// withDefaults adds the default of each option the person left empty, the way rclone does when it reads a config file: OneDrive builds the
// address of its sign-in page from its region, and Zoho and others read their options the same way. Only plain defaults are used.
func withDefaults(typ string, m configmap.Simple) configmap.Simple {
	ri, err := fs.Find(typ)
	if err != nil {
		return m
	}
	for _, o := range ri.Options {
		if _, set := m[o.Name]; set || o.Default == nil || o.IsPassword || cloudprov.Dangerous(o.Name) {
			continue
		}
		switch o.Default.(type) {
		case string, bool, int, int64:
			if v := fmt.Sprint(o.Default); v != "" {
				m[o.Name] = v
			}
		}
	}
	return m
}

func mapOf(s cloudprov.Settings) configmap.Simple {
	m := configmap.Simple{}
	for k, v := range s.Values {
		if v != "" {
			m[k] = v
		}
	}
	return m
}

// OAuthBegin makes the address the person signs in at. s holds the type and the settings of the form (a client ID and secret of
// their own, a region); the token is not there yet.
func OAuthBegin(ctx context.Context, s cloudprov.Settings, now time.Time) (cloudprov.OAuthPending, error) {
	var p cloudprov.OAuthPending
	if !cloudprov.OAuthSupported(s.Type) {
		return p, fmt.Errorf("the panel cannot sign in to %q itself", s.Type)
	}
	m := mapOf(s)
	_, opt, _, err := oauthOptions(ctx, s.Type, withDefaults(s.Type, mapOf(s)))
	if err != nil {
		return p, err
	}
	oc, _ := oauthutil.OverrideCredentials(RemoteName, m, opt.OAuth2Config)
	state, err := cloudprov.RandomURLSafe(24)
	if err != nil {
		return p, err
	}
	opts := append([]oauth2.AuthCodeOption(nil), opt.OAuth2Opts...)
	if !opt.NoOffline {
		opts = append(opts, oauth2.AccessTypeOffline)
	}
	if oc.UsePKCE {
		p.Verifier = oauth2.GenerateVerifier()
		opts = append(opts, oauth2.S256ChallengeOption(p.Verifier))
	}
	p.Type, p.State, p.Expires = s.Type, state, now.Add(cloudprov.OAuthLifetime).Unix()
	p.URL = oc.MakeOauth2Config().AuthCodeURL(state, opts...)
	p.CodeShown = oc.RedirectURL == oauthutil.TitleBarRedirectURL
	p.ClientID, p.ClientSecret = m["client_id"], m["client_secret"]
	p.Values = map[string]string{}
	for k, v := range s.Values {
		if v != "" && k != "client_id" && k != "client_secret" && k != "token" {
			p.Values[k] = v
		}
	}
	return p, nil
}

// OAuthEnd takes what the person pasted, gets the token and lets the backend finish what it needs (the server of the account, the
// drive). It returns the settings for Write, and the keys the backend added that are not fields of the form.
func OAuthEnd(ctx context.Context, p cloudprov.OAuthPending, answer string) (cloudprov.Settings, map[string]string, error) {
	var none cloudprov.Settings
	code, form, err := cloudprov.ParseOAuthAnswer(answer, p.State)
	if err != nil {
		return none, nil, err
	}
	values := map[string]string{}
	for k, v := range p.Values {
		values[k] = v
	}
	if p.ClientID != "" {
		values["client_id"] = p.ClientID
	}
	if p.ClientSecret != "" {
		values["client_secret"] = p.ClientSecret
	}
	s := cloudprov.Settings{Type: p.Type, Values: values}
	m := mapOf(s)
	ri, opt, next, err := oauthOptions(ctx, p.Type, withDefaults(p.Type, mapOf(s)))
	if err != nil {
		return none, nil, err
	}
	oc, _ := oauthutil.OverrideCredentials(RemoteName, m, opt.OAuth2Config)
	if opt.CheckAuth != nil { // pCloud and ShareFile learn the server of the account from the address the browser was sent to
		if err := opt.CheckAuth(oc, &oauthutil.AuthResult{OK: true, Form: url.Values(form)}); err != nil {
			return none, nil, fmt.Errorf("the answer of the storage is not what was expected: %w", err)
		}
	}
	hc := oauthutil.Context(ctx, fshttp.NewClient(ctx))
	var tok *oauth2.Token
	if p.Verifier != "" {
		tok, err = oc.MakeOauth2Config().Exchange(hc, code, oauth2.VerifierOption(p.Verifier))
	} else {
		tok, err = oc.MakeOauth2Config().Exchange(hc, code)
	}
	if err != nil {
		if strings.Contains(err.Error(), "invalid_grant") {
			return none, nil, fmt.Errorf("cloud-expired: the code was refused or has been used; start again (%v)", err)
		}
		return none, nil, fmt.Errorf("cloud-badsettings: the storage refused the code: %w", err)
	}
	if err := oauthutil.PutToken(RemoteName, m, tok, true); err != nil {
		return none, nil, err
	}
	if err := finishConfig(ctx, ri, m, next); err != nil {
		return none, nil, err
	}
	allowed := mustProvider(p.Type).Allowed()
	known := map[string]bool{}
	for _, o := range ri.Options {
		known[o.Name] = true
	}
	out := cloudprov.Settings{Type: p.Type, Values: map[string]string{}}
	extras := map[string]string{}
	for k, v := range m {
		switch {
		case v == "":
		case allowed[k] && k != "type":
			out.Values[k] = v
		case known[k] && !cloudprov.Dangerous(k):
			extras[k] = v
		}
	}
	return out, extras, nil
}

func mustProvider(typ string) cloudprov.Provider {
	p, _ := cloudprov.Find(typ)
	return p
}

// finishConfig runs the steps the backend has after the sign-in, answering each question with its default: OneDrive picks the
// drive it found, Zoho its first team folder. A backend that wants to sign in again, or a question without an answer, stops here.
func finishConfig(ctx context.Context, ri *fs.RegInfo, m configmap.Mapper, state string) error {
	in := fs.ConfigIn{State: state}
	for i := 0; in.State != "" && i < 25; i++ {
		out, err := fs.BackendConfig(ctx, RemoteName, m, ri, configmap.Simple{}, in)
		if err != nil {
			return fmt.Errorf("cloud-test-connect: %w", err)
		}
		if out == nil {
			return nil
		}
		if out.Error != "" {
			return fmt.Errorf("cloud-test-connect: %s", out.Error)
		}
		if out.OAuth != nil {
			return errors.New("the storage asked to sign in again")
		}
		in.State, in.Result = out.State, out.Result
		if o := out.Option; o != nil {
			v := o.String()
			if v == "" && len(o.Examples) > 0 {
				v = o.Examples[0].Value
			}
			if v == "" && o.Required {
				return fmt.Errorf("the storage needs the setting %q; connect it with a token made by rclone authorize instead", o.Name)
			}
			in.Result = v
		}
	}
	if in.State != "" {
		return errors.New("the storage asked more questions than the panel can answer; connect it with a token made by rclone authorize instead")
	}
	return nil
}

// WriteExtras adds the keys a backend found while signing in (the server of the account, the drive) to the remote Write made. Only
// options of the backend that do not run a command or read a file are written.
func WriteExtras(typ string, extras map[string]string) error {
	if len(extras) == 0 {
		return nil
	}
	ri, err := fs.Find(typ)
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, o := range ri.Options {
		known[o.Name] = o.IsPassword || known[o.Name]
	}
	data := config.LoadedData()
	keys := make([]string, 0, len(extras))
	for k := range extras {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := known[k]; !ok || cloudprov.Dangerous(k) {
			return fmt.Errorf("the setting %q is not accepted for %s", k, typ)
		}
		data.SetValue(RemoteName, k, extras[k])
	}
	return data.Save()
}
