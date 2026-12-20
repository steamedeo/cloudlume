package aws

import (
	"os"
	"path/filepath"
	"sort"

	"gopkg.in/ini.v1"
)

// discoverProfiles reads ~/.aws/config and ~/.aws/credentials and returns
// every profile name found across both files, deduplicated. In the config
// file only [default] and [profile x] sections are profiles. This is local
// credential discovery only — no network calls, no secrets are read out.
func discoverProfiles() []string {
	seen := map[string]bool{}

	addFrom := func(path string, stripProfilePrefix bool) {
		f, err := ini.Load(path)
		if err != nil {
			return
		}
		for _, section := range f.Sections() {
			name := section.Name()
			if name == ini.DefaultSection {
				continue
			}
			if stripProfilePrefix {
				// ~/.aws/config names profiles "profile foo", except
				// "default". Every other section ("sso-session foo",
				// "services foo") is shared settings, not a profile.
				const prefix = "profile "
				switch {
				case name == "default":
				case len(name) > len(prefix) && name[:len(prefix)] == prefix:
					name = name[len(prefix):]
				default:
					continue
				}
			}
			seen[name] = true
		}
	}

	addFrom(configFilePath(), true)
	addFrom(credentialsFilePath(), false)

	profiles := make([]string, 0, len(seen))
	for name := range seen {
		profiles = append(profiles, name)
	}
	sort.Strings(profiles)
	return profiles
}

// signsInWithSSO reports whether the config file sets profile up to log in
// through IAM Identity Center. A profile that assumes a role is left out:
// the profile it starts from may be in the credentials file.
func signsInWithSSO(profile string) bool {
	f, err := ini.Load(configFilePath())
	if err != nil {
		return false
	}
	section := profileSection(f, profile)
	return section != nil && isSSO(section) && !section.HasKey("role_arn")
}

// profileSection is the config file section of a profile, or nil.
func profileSection(f *ini.File, profile string) *ini.Section {
	name := "profile " + profile
	if profile == "default" && !f.HasSection(name) {
		name = profile
	}
	section, err := f.GetSection(name)
	if err != nil {
		return nil
	}
	return section
}

func isSSO(section *ini.Section) bool {
	return section.HasKey("sso_account_id") && section.HasKey("sso_role_name")
}

// configFilePath returns the shared config file to read, honoring
// AWS_CONFIG_FILE the same way the AWS CLI/SDK does (as a full override of
// the default location, not an addition to it).
func configFilePath() string {
	if envFile := os.Getenv("AWS_CONFIG_FILE"); envFile != "" {
		return envFile
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".aws", "config")
}

// credentialsFilePath returns the shared credentials file to read, honoring
// AWS_SHARED_CREDENTIALS_FILE as a full override, matching AWS CLI/SDK
// behavior.
func credentialsFilePath() string {
	if envFile := os.Getenv("AWS_SHARED_CREDENTIALS_FILE"); envFile != "" {
		return envFile
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".aws", "credentials")
}
