package aws

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/aws/aws-sdk-go-v2/credentials/ssocreds"
	ssotypes "github.com/aws/aws-sdk-go-v2/service/sso/types"
	oidctypes "github.com/aws/aws-sdk-go-v2/service/ssooidc/types"
	"gopkg.in/ini.v1"

	"github.com/steamedeo/cloudlume/internal/model"
	"github.com/steamedeo/cloudlume/internal/provider"
)

var _ provider.Loginer = (*Provider)(nil)

// LoginCommand logs in with the AWS CLI, which opens the browser and keeps
// the resulting token in its own cache, where the SDK finds it.
func (p *Provider) LoginCommand(account model.Account) (*exec.Cmd, error) {
	profile, _ := loginProfile(account.Name)
	if profile == "" {
		return nil, fmt.Errorf("profile %s does not use an SSO login", account.Name)
	}
	cli, err := exec.LookPath("aws")
	if err != nil {
		return nil, errors.New("the AWS CLI is needed to sign in, and was not found")
	}
	return exec.Command(cli, "sso", "login", "--profile="+profile), nil
}

// LoginGroup is the SSO session, or for older profiles the start URL.
func (p *Provider) LoginGroup(account model.Account) string {
	_, group := loginProfile(account.Name)
	return group
}

// loginProfile finds the profile whose SSO login gives access to profile:
// itself, or the one it assumes its role from. Both results are "" if
// there is none.
func loginProfile(profile string) (name, group string) {
	f, err := ini.Load(configFilePath())
	if err != nil {
		return "", ""
	}
	seen := map[string]bool{}
	for profile != "" && !seen[profile] {
		seen[profile] = true
		section := profileSection(f, profile)
		switch {
		case section == nil:
			return "", ""
		case section.HasKey("role_arn"):
			profile = section.Key("source_profile").String()
		case !isSSO(section):
			return "", ""
		case section.HasKey("sso_session"):
			return profile, "session " + section.Key("sso_session").String()
		default:
			return profile, "url " + section.Key("sso_start_url").String()
		}
	}
	return "", ""
}

// loginExpired reports whether err means that the SSO login is missing or
// over, as opposed to, say, a network failure while renewing it.
func loginExpired(err error) bool {
	if err == nil {
		return false
	}
	var (
		invalidToken  *ssocreds.InvalidTokenError
		unauthorized  *ssotypes.UnauthorizedException
		invalidGrant  *oidctypes.InvalidGrantException
		expired       *oidctypes.ExpiredTokenException
		invalidClient *oidctypes.InvalidClientException
		noClient      *oidctypes.UnauthorizedClientException
	)
	if errors.As(err, &invalidToken) || errors.As(err, &unauthorized) || errors.As(err, &invalidGrant) ||
		errors.As(err, &expired) || errors.As(err, &invalidClient) || errors.As(err, &noClient) {
		return true
	}
	// The SDK has no error types for these.
	for _, text := range []string{
		"cached SSO token is expired, or not present",
		"failed to read cached SSO token file",
		"failed to parse cached SSO token file",
	} {
		if strings.Contains(err.Error(), text) {
			return true
		}
	}
	return false
}
