package aws

import (
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/steamedeo/cloudlume/internal/config"
)

func writeTempFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("writing %s: %v", path, err)
	}
	return path
}

func TestDiscoverProfiles(t *testing.T) {
	dir := t.TempDir()

	configPath := writeTempFile(t, dir, "config", `
[default]
region = us-east-1

[profile work-prod]
region = eu-west-1

[profile work-staging]
region = eu-west-1
sso_session = corp

[sso-session corp]
sso_start_url = https://example.awsapps.com/start

[services local]
s3 =
  endpoint_url = http://localhost:4566
`)
	credsPath := writeTempFile(t, dir, "credentials", `
[default]
aws_access_key_id = x

[work-prod]
aws_access_key_id = x

[personal]
aws_access_key_id = x
`)

	t.Setenv("AWS_CONFIG_FILE", configPath)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", credsPath)

	got := discoverProfiles()
	sort.Strings(got)

	want := []string{"default", "personal", "work-prod", "work-staging"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// A leftover key in the credentials file must not win over an SSO login,
// while a profile without SSO keeps using its key.
func TestSSOLoginWinsOverStaticKey(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AWS_CONFIG_FILE", writeTempFile(t, dir, "config", `
[profile corp]
sso_session = corp
sso_account_id = 111122223333
sso_role_name = Reader

[profile keys]
region = eu-west-1

[profile assumes]
role_arn = arn:aws:iam::111122223333:role/x
source_profile = keys
sso_account_id = 111122223333
sso_role_name = Reader

[sso-session corp]
sso_start_url = https://example.awsapps.com/start
sso_region = eu-west-1
`))
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", writeTempFile(t, dir, "credentials", `
[corp]
aws_access_key_id = stale
aws_secret_access_key = stale

[keys]
aws_access_key_id = current
aws_secret_access_key = current
`))
	t.Setenv("AWS_ACCESS_KEY_ID", "")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "")

	for profile, want := range map[string]bool{"corp": true, "keys": false, "assumes": false, "missing": false} {
		if got := signsInWithSSO(profile); got != want {
			t.Errorf("signsInWithSSO(%q) = %v, want %v", profile, got, want)
		}
	}

	p := New(config.Config{})
	cfg, err := p.loadConfig(t.Context(), "corp", "eu-west-1")
	if err != nil {
		t.Fatal(err)
	}
	// Nobody is logged in here, so the SSO provider has to fail; the stale
	// key would have been returned without an error.
	if creds, err := cfg.Credentials.Retrieve(t.Context()); err == nil {
		t.Errorf("corp used %q, want the SSO login", creds.Source)
	}

	cfg, err = p.loadConfig(t.Context(), "keys", "eu-west-1")
	if err != nil {
		t.Fatal(err)
	}
	creds, err := cfg.Credentials.Retrieve(t.Context())
	if err != nil || creds.AccessKeyID != "current" {
		t.Errorf("keys: got %q, %v; want its own key", creds.AccessKeyID, err)
	}
}
