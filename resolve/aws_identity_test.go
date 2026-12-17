//nolint:testpackage // defaultResolver is unexported
package resolve

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// realSDKEnv points the AWS SDK at the given config in a temp HOME, with
// instance metadata off and no credentials in the environment, so these
// tests never touch the network or the developer's real credentials.
func realSDKEnv(t *testing.T, config string) {
	t.Helper()
	home := t.TempDir()
	cfg := filepath.Join(home, "config")
	require.NoError(t, os.WriteFile(cfg, []byte(config), 0o600))
	creds := filepath.Join(home, "credentials")
	require.NoError(t, os.WriteFile(creds, nil, 0o600))

	for _, env := range []string{
		"AWS_ACCESS_KEY_ID", "AWS_ACCESS_KEY", "AWS_SECRET_ACCESS_KEY", "AWS_SECRET_KEY",
		"AWS_SESSION_TOKEN", "AWS_PROFILE", "AWS_DEFAULT_PROFILE",
		"AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_ARN",
		"AWS_CONTAINER_CREDENTIALS_FULL_URI", "AWS_CONTAINER_CREDENTIALS_RELATIVE_URI",
	} {
		t.Setenv(env, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("AWS_CONFIG_FILE", cfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", creds)
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")
	t.Setenv("AWS_REGION", "us-east-1")
}

// TestSecret_RealSDKCredentialFailures runs the real AWS SDK, with the cache
// both off (the error comes from GetSecretValue) and on (it comes from
// resolving the identity that scopes the cache).
func TestSecret_RealSDKCredentialFailures(t *testing.T) {
	tests := []struct {
		name    string
		config  string
		profile string
	}{
		{name: "no credentials anywhere", config: ""},
		{
			name: "SSO profile with no cached token",
			config: "[profile sso-dev]\n" +
				"sso_start_url = https://example.awsapps.com/start\n" +
				"sso_region = us-east-1\n" +
				"sso_account_id = 111111111111\n" +
				"sso_role_name = Dev\n",
			profile: "sso-dev",
		},
		{name: "profile that doesn't exist", config: "", profile: "nope"},
	}
	for _, tt := range tests {
		for _, noCache := range []bool{true, false} {
			t.Run(tt.name, func(t *testing.T) {
				realSDKEnv(t, tt.config)
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()

				_, err := defaultResolver().secret(ctx, awsRef(awsSecret, "K"),
					Options{NoCache: noCache, AWS: AWSOptions{Profile: tt.profile}})

				require.ErrorIs(t, err, ErrNotSignedIn, "NoCache=%v: got %v", noCache, err)
			})
		}
	}
}
