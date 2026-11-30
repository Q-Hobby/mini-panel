package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"mpn/internal/cloudprov"
)

// cloudOAuthPending is the part of the waiting sign-in that the panel may show. The verifier and the secret never leave the file.
type cloudOAuthPending struct {
	Type      string `json:"type"`
	URL       string `json:"url"`
	CodeShown bool   `json:"code_shown,omitempty"`
	Expires   int64  `json:"expires"`
}

func loadOAuthView() *cloudOAuthPending {
	p, err := cloudprov.LoadOAuthPending(cloudprov.OAuthPendingFile)
	if err != nil || p.Expired(time.Now()) {
		return nil
	}
	return &cloudOAuthPending{Type: p.Type, URL: p.URL, CodeShown: p.CodeShown, Expires: p.Expires}
}

// cloudOAuthStart begins the sign-in to a storage through the browser of the person. The settings of the form arrive as JSON on
// standard input because an app of their own has a secret. It runs in mpn-cloud: rclone knows the address of each storage.
func cloudOAuthStart(apply bool) {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 16<<10))
	fail(err)
	var in cloudprov.Settings
	fail(json.Unmarshal(raw, &in))
	in, err = cloudprov.CheckOAuthStart(in)
	if err != nil {
		fail(fmt.Errorf("cloud-badsettings: %w", err))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p, err := oauthBegin(ctx, in, time.Now())
	fail(err)
	if !apply {
		fmt.Println("# checked only. Add -apply to make the address to sign in at.")
		return
	}
	requireLinuxRoot()
	requireDisconnected()
	fail(cloudprov.SaveOAuthPending(cloudprov.OAuthPendingFile, p))
	fmt.Printf("open %s and allow access, then paste the address the browser shows\n", p.URL)
}

// cloudOAuthFinish takes the answer pasted by the person, trades the code for a token and connects the storage the same way as the
// form with a pasted token does. It runs in mpn-cloud, because the token and the test of the connection need rclone.
func cloudOAuthFinish(apply bool) {
	raw, err := io.ReadAll(io.LimitReader(os.Stdin, 8<<10))
	fail(err)
	var in struct {
		Answer string `json:"answer"`
	}
	fail(json.Unmarshal(raw, &in))
	p, err := cloudprov.LoadOAuthPending(cloudprov.OAuthPendingFile)
	if err != nil {
		fail(errors.New("cloud-expired: there is no sign-in waiting; start again"))
	}
	if p.Expired(time.Now()) {
		_ = os.Remove(cloudprov.OAuthPendingFile)
		fail(errors.New("cloud-expired: the sign-in has expired; start again"))
	}
	if _, _, err := cloudprov.ParseOAuthAnswer(in.Answer, p.State); err != nil {
		if strings.Contains(err.Error(), "cloud-denied") {
			_ = os.Remove(cloudprov.OAuthPendingFile)
		}
		fail(err)
	}
	if !apply {
		fmt.Println("# checked only. Add -apply to get the token and connect.")
		return
	}
	requireLinuxRoot()
	requireDisconnected()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	settings, extras, err := oauthEnd(ctx, p, in.Answer)
	fail(err)
	if _, err := settings.Check(); err != nil {
		fail(fmt.Errorf("cloud-badsettings: %w", err))
	}
	fail(os.MkdirAll(cloudScratch, 0o700))
	fail(configureRclone(ctx, settings, extras))
	fail(installCloudDropIn())
	_ = os.Remove(cloudprov.OAuthPendingFile)
	saved, _ := cloudprov.LoadSaved(cloudprov.SettingsFile)
	fmt.Printf("connected; the backups go to %s\n", describe(saved))
}
