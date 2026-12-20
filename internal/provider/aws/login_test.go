package aws

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"

	"github.com/steamedeo/cloudlume/internal/config"
	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

const loginConfig = `
[profile dev]
sso_session = corp
sso_account_id = 111122223333
sso_role_name = Reader

[profile prod]
sso_session = corp
sso_account_id = 444455556666
sso_role_name = Reader

[profile old]
sso_start_url = https://old.awsapps.com/start
sso_region = eu-west-1
sso_account_id = 111122223333
sso_role_name = Reader

[profile assumes]
role_arn = arn:aws:iam::111122223333:role/x
source_profile = dev

[profile loop]
role_arn = arn:aws:iam::111122223333:role/x
source_profile = loop

[profile keys]
region = eu-west-1

[sso-session corp]
sso_start_url = https://example.awsapps.com/start
sso_region = eu-west-1
`

func TestLoginProfile(t *testing.T) {
	t.Setenv("AWS_CONFIG_FILE", writeTempFile(t, t.TempDir(), "config", loginConfig))
	for profile, want := range map[string][2]string{
		"dev":     {"dev", "session corp"},
		"prod":    {"prod", "session corp"},
		"old":     {"old", "url https://old.awsapps.com/start"},
		"assumes": {"dev", "session corp"},
		"loop":    {}, "keys": {}, "missing": {},
	} {
		if name, group := loginProfile(profile); name != want[0] || group != want[1] {
			t.Errorf("loginProfile(%q) = %q, %q, want %q", profile, name, group, want)
		}
	}
}

func TestLoginCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeTempFile(t, dir, "config", loginConfig))
	t.Setenv("PATH", dir)
	p := New(config.Config{})
	if _, err := p.LoginCommand(model.Account{Name: "assumes"}); err == nil {
		t.Fatal("want an error without the AWS CLI")
	}
	for _, name := range []string{"aws", "aws.exe"} {
		if err := os.WriteFile(dir+"/"+name, nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd, err := p.LoginCommand(model.Account{Name: "assumes"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"sso", "login", "--profile=dev"}; !slices.Equal(cmd.Args[1:], want) {
		t.Errorf("args = %q, want %q", cmd.Args[1:], want)
	}
}

func TestLoginExpired(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("AccessDenied"), false},
		{errors.New("refresh cached SSO token failed, unable to refresh SSO token, dial tcp: no such host"), false},
		{errors.New("refresh cached SSO token failed, cached SSO token is expired, or not present, and cannot be refreshed"), true},
		{fmt.Errorf("x: %w", &ssocreds.InvalidTokenError{}), true},
		{fmt.Errorf("x: %w", &oidctypes.InvalidGrantException{}), true},
	} {
		if got := loginExpired(tc.err); got != tc.want {
			t.Errorf("loginExpired(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}

// Goes through the real SDK, so a change in its wording is noticed. It
// fails before any request is sent: there is no token to send.
func TestFetchReportsMissingLogin(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")
	t.Setenv("AWS_CONFIG_FILE", writeTempFile(t, dir, "config", loginConfig))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", dir+"/none")
	for _, profile := range []string{"dev", "old"} {
		_, err := New(config.Config{}).FetchResources(t.Context(), model.Account{Provider: "aws", Name: profile})
		if !errors.Is(err, provider.ErrLoginExpired) {
			t.Errorf("%s: err = %v, want ErrLoginExpired", profile, err)
		}
	}
}
