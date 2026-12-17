//nolint:testpackage // Testing internal error classification requires same package
package aws

import (
	"context"
	stderrors "errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/sentiolabs/envctl/internal/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Fixture values shared by the AWS tests.
const (
	testRegionEast   = "us-east-1"
	opGetSecretValue = "GetSecretValue"
	svcSecretsMgr    = "Secrets Manager"
	codeExpiredToken = "ExpiredTokenException"
)

// identityErr wraps cause the way the SDK reports a credential failure.
func identityErr(cause error) error {
	return &smithy.OperationError{
		ServiceID: svcSecretsMgr, OperationName: opGetSecretValue,
		Err: fmt.Errorf("get identity: %w", fmt.Errorf("get credentials: %w", cause)),
	}
}

func TestMapAWSError_IdentityFailuresThatAreNotSignIn(t *testing.T) {
	t.Run("deadline keeps the context error", func(t *testing.T) {
		err := mapAWSError("s", identityErr(context.DeadlineExceeded))

		require.ErrorIs(t, err, context.DeadlineExceeded)
		_, isCred := stderrors.AsType[*errors.CredentialsError](err)
		assert.False(t, isCred)
	})

	t.Run("network failure is a retryable AWS error", func(t *testing.T) {
		dnsErr := &net.DNSError{Err: "no such host", Name: "portal.sso.us-east-1.amazonaws.com"}
		netErr := &smithyhttp.RequestSendError{Err: dnsErr}
		raw := identityErr(netErr)

		err := mapAWSError("s", raw)

		_, isCred := stderrors.AsType[*errors.CredentialsError](err)
		assert.False(t, isCred, "got %v", err)
		assert.False(t, isNonRetryableError(raw))
	})

	t.Run("access denied while assuming a role", func(t *testing.T) {
		denied := &mockAPIError{code: "AccessDenied", message: "not authorized to assume role"}
		err := mapAWSError("s", identityErr(denied))

		_, ok := stderrors.AsType[*errors.AccessDeniedError](err)
		require.True(t, ok, "got %T: %v", err, err)
	})
}

func TestCredentialsError_KeepsCause(t *testing.T) {
	cause := stderrors.New("the SSO session has expired")

	err := mapAWSError("s", identityErr(cause))

	require.ErrorIs(t, err, cause)
}

// fakeCreds is a credentials provider with a fixed result.
type fakeCreds struct {
	creds awssdk.Credentials
	err   error
}

func (f fakeCreds) Retrieve(context.Context) (awssdk.Credentials, error) { return f.creds, f.err }

func identityOf(t *testing.T, creds awssdk.Credentials) string {
	t.Helper()
	c := NewSecretsClientWithAPI(nil, testRegionEast, ClientOptions{Credentials: fakeCreds{creds: creds}})
	id, err := c.Identity(context.Background())
	require.NoError(t, err)
	return id
}

func TestIdentity(t *testing.T) {
	assert.Equal(t, "key=AKIASTATIC",
		identityOf(t, awssdk.Credentials{AccessKeyID: "AKIASTATIC"}), "static keys are named by key ID")
	assert.Equal(t, "account=111111111111",
		identityOf(t, awssdk.Credentials{AccessKeyID: "ASIA1", CanExpire: true, AccountID: "111111111111"}),
		"expiring keys rotate per process, so they're named by account")
	assert.Empty(t,
		identityOf(t, awssdk.Credentials{AccessKeyID: "ASIA1", CanExpire: true}),
		"expiring keys with no account can't be named")

	_, err := NewSecretsClientWithAPI(nil, testRegionEast, ClientOptions{}).Identity(context.Background())
	_, ok := stderrors.AsType[*errors.CredentialsError](err)
	require.True(t, ok, "no provider: got %T: %v", err, err)
}

// Identity and mapAWSError must agree, so a failure gets the same kind with
// the cache on (Identity runs first) and off (GetSecretValue runs first).
func TestCredentialFailures_SameKindOnBothPaths(t *testing.T) {
	type kind string
	const (
		deadline     kind = "deadline"
		credentials  kind = "credentials"
		accessDenied kind = "access denied"
		other        kind = "other"
	)
	kindOf := func(err error) kind {
		switch {
		case stderrors.Is(err, context.DeadlineExceeded):
			return deadline
		case isType[*errors.CredentialsError](err):
			return credentials
		case isType[*errors.AccessDeniedError](err):
			return accessDenied
		default:
			return other
		}
	}
	apiErr := func(code string) error { return &mockAPIError{code: code, message: "expired or invalid"} }
	tests := []struct {
		name  string
		cause error
		want  kind
	}{
		{"SSO token revoked", apiErr("UnauthorizedException"), credentials},
		{"SSO refresh token expired", apiErr("InvalidGrantException"), credentials},
		{"SSO client expired", apiErr("InvalidClientException"), credentials},
		{"STS token expired", apiErr(codeExpiredToken), credentials},
		{"no token file", fmt.Errorf("failed to read cached SSO token file, %w", os.ErrNotExist), credentials},
		{"role access denied", apiErr("AccessDenied"), accessDenied},
		{"throttled", apiErr("TooManyRequestsException"), other},
		{"deadline", context.DeadlineExceeded, deadline},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			viaGet := mapAWSError("s", identityErr(tt.cause))

			ctx := context.Background()
			if tt.want == deadline {
				var cancel context.CancelFunc
				ctx, cancel = context.WithDeadline(ctx, time.Unix(0, 0))
				defer cancel()
			}
			c := NewSecretsClientWithAPI(nil, testRegionEast, ClientOptions{Credentials: fakeCreds{err: tt.cause}})
			_, viaIdentity := c.Identity(ctx)

			assert.Equal(t, tt.want, kindOf(viaGet), "GetSecretValue path: %v", viaGet)
			assert.Equal(t, tt.want, kindOf(viaIdentity), "Identity path: %v", viaIdentity)
		})
	}
}

func isType[T error](err error) bool {
	_, ok := stderrors.AsType[T](err)
	return ok
}

// offlineSDKEnv points the SDK at a temp config so tests never read real credentials.
func offlineSDKEnv(t *testing.T, config string) {
	t.Helper()
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config")
	require.NoError(t, os.WriteFile(cfg, []byte(config), 0o600))
	t.Setenv("HOME", dir)
	t.Setenv("AWS_CONFIG_FILE", cfg)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", filepath.Join(dir, "credentials"))
	t.Setenv("AWS_PROFILE", "")
	t.Setenv("AWS_REGION", "")
	t.Setenv("AWS_DEFAULT_REGION", "")
}

func TestNewSecretsClient_ConfigErrors(t *testing.T) {
	t.Run("missing profile is a credentials error", func(t *testing.T) {
		offlineSDKEnv(t, "")

		opts := ClientOptions{Region: testRegionEast, Profile: "nope"}
		_, err := NewSecretsClientWithOptions(context.Background(), opts)

		_, ok := stderrors.AsType[*errors.CredentialsError](err)
		require.True(t, ok, "got %T: %v", err, err)
	})

	t.Run("invalid setting is not a credentials error", func(t *testing.T) {
		offlineSDKEnv(t, "")
		t.Setenv("AWS_MAX_ATTEMPTS", "invalid")

		_, err := NewSecretsClientWithOptions(context.Background(), ClientOptions{Region: testRegionEast})

		require.Error(t, err)
		_, ok := stderrors.AsType[*errors.CredentialsError](err)
		assert.False(t, ok, "got %v", err)
	})
}

func TestNewSecretsClient_CacheKeyKeepsConfiguredRegion(t *testing.T) {
	offlineSDKEnv(t, "")
	t.Setenv("AWS_REGION", "us-west-2")

	c, err := NewSecretsClientWithOptions(context.Background(), ClientOptions{})

	require.NoError(t, err)
	assert.Equal(t, "us-west-2", c.Region(), "Region reports what the SDK resolved")
	assert.Empty(t, c.region, "the CLI cache key stays on the configured region")
}

func TestFetchSecret_NonStringJSONValues(t *testing.T) {
	fake := &fakeSecretValueAPI{output: &secretsmanager.GetSecretValueOutput{
		SecretString: awssdk.String(`{"password":"pw","port":5432,"tls":true,"none":null,"opts":{"a":1}}`),
	}}
	c := NewSecretsClientWithAPI(fake, testRegionEast, ClientOptions{})

	got, err := c.GetSecret(context.Background(), "app/dev")

	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"password": "pw", "port": "5432", "tls": "true", "none": "", "opts": `{"a":1}`,
	}, got)
}

func TestMapAWSError_MissingSSOTokenFileIsSignIn(t *testing.T) {
	// The SDK reports a missing token file through *fs.PathError wrapping
	// syscall.ENOENT. ENOENT satisfies net.Error, which must not make it a
	// network failure.
	_, statErr := os.Stat(filepath.Join(t.TempDir(), "missing.json"))

	err := mapAWSError("s", identityErr(fmt.Errorf("failed to read cached SSO token file, %w", statErr)))

	_, ok := stderrors.AsType[*errors.CredentialsError](err)
	require.True(t, ok, "got %T: %v", err, err)
}
