//nolint:testpackage // Injecting fake backends needs the unexported resolver
package resolve

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	awssdk "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/smithy-go"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/sentiolabs/envctl/internal/aws"
	"github.com/sentiolabs/envctl/internal/cache"
	"github.com/sentiolabs/envctl/internal/onepassword"
)

const (
	testRegion = "us-east-1"
	awsSecret  = "app/dev"
	opItem     = "Dev/app"
	opField    = "token"
	jsonV1     = `{"K":"v1"}`
	opTokenRef = "op://Dev/app/token"
	opAccount  = "work"
	opValue    = "s3cret"
)

// fakeSecretsManager stands in for the Secrets Manager API. It counts calls
// so tests can tell a cache hit from a fetch.
type fakeSecretsManager struct {
	secrets   map[string]string
	binary    map[string][]byte
	err       error
	calls     int
	accessKey string // the identity the fake credentials report
}

// credentials reports f.accessKey, or a default when it's empty.
func (f *fakeSecretsManager) credentials() awssdk.CredentialsProvider {
	return awssdk.CredentialsProviderFunc(func(context.Context) (awssdk.Credentials, error) {
		key := f.accessKey
		if key == "" {
			key = "AKIATEST"
		}
		return awssdk.Credentials{AccessKeyID: key}, nil
	})
}

func (f *fakeSecretsManager) GetSecretValue(
	_ context.Context, in *secretsmanager.GetSecretValueInput, _ ...func(*secretsmanager.Options),
) (*secretsmanager.GetSecretValueOutput, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if b, ok := f.binary[*in.SecretId]; ok {
		return &secretsmanager.GetSecretValueOutput{SecretBinary: b}, nil
	}
	v, ok := f.secrets[*in.SecretId]
	if !ok {
		return nil, &types.ResourceNotFoundException{Message: awssdk.String("not found")}
	}
	return &secretsmanager.GetSecretValueOutput{SecretString: awssdk.String(v)}, nil
}

// fakeOP stands in for the op binary. It answers "op read op://..." from
// fields and fails every call with stderr when stderr is set.
type fakeOP struct {
	fields map[string]string
	stderr string
	calls  int
}

func (f *fakeOP) exec(_ context.Context, args ...string) (stdout, stderr []byte, err error) {
	f.calls++
	if f.stderr != "" {
		return nil, []byte(f.stderr), errors.New("exit status 1")
	}
	if len(args) >= 2 && args[0] == "read" {
		if v, ok := f.fields[args[1]]; ok {
			return []byte(v + "\n"), nil, nil
		}
	}
	return nil, []byte(`[ERROR] "x" isn't an item in the "Dev" vault.`), errors.New("exit status 1")
}

// newTestResolver wires r to the fakes and an encrypted file cache in a temp dir.
func newTestResolver(t *testing.T, sm *fakeSecretsManager, op *fakeOP) resolver {
	t.Helper()
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("OP_ACCOUNT", "")
	t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "")

	return resolver{
		newAWS: func(_ context.Context, o AWSOptions) (awsClient, error) {
			region := o.Region
			if region == "" {
				region = testRegion
			}
			return aws.NewSecretsClientWithAPI(sm, region, aws.ClientOptions{
				NoCache: true, Credentials: sm.credentials(),
			}), nil
		},
		newOnePassword: func(o OnePasswordOptions) (onePasswordClient, error) {
			return onepassword.NewClientWithExec(
				onepassword.ClientOptions{DefaultVault: o.Vault, Account: o.Account}, op.exec,
			), nil
		},
		cacheBackend: cache.BackendFile,
	}
}

// rotatingKeys builds AWS clients whose expiring credentials get a new key
// ID on every call, as SSO and assume-role do in each new process.
func rotatingKeys(sm *fakeSecretsManager, account string) func(context.Context, AWSOptions) (awsClient, error) {
	n := 0
	creds := awssdk.CredentialsProviderFunc(func(context.Context) (awssdk.Credentials, error) {
		n++
		return awssdk.Credentials{AccessKeyID: fmt.Sprintf("ASIA%d", n), CanExpire: true, AccountID: account}, nil
	})
	return func(context.Context, AWSOptions) (awsClient, error) {
		return aws.NewSecretsClientWithAPI(sm, testRegion, aws.ClientOptions{NoCache: true, Credentials: creds}), nil
	}
}

func awsRef(secret, key string) Ref { return Ref{Backend: AWS, Secret: secret, Key: key} }

func TestSecret_AWS(t *testing.T) {
	sm := &fakeSecretsManager{secrets: map[string]string{
		awsSecret:   `{"DATABASE_URL":"postgres://dev","API_KEY":"k"}`,
		"app/plain": "  token with spaces \n",
	}}
	r := newTestResolver(t, sm, &fakeOP{})
	ctx := context.Background()
	opts := Options{NoCache: true}

	t.Run("key from a JSON secret", func(t *testing.T) {
		got, err := r.secret(ctx, awsRef(awsSecret, "DATABASE_URL"), opts)
		require.NoError(t, err)
		assert.Equal(t, "postgres://dev", got)
	})

	t.Run("empty key returns the stored value verbatim", func(t *testing.T) {
		got, err := r.secret(ctx, awsRef("app/plain", ""), opts)
		require.NoError(t, err)
		assert.Equal(t, "  token with spaces \n", got)

		got, err = r.secret(ctx, awsRef(awsSecret, ""), opts)
		require.NoError(t, err)
		assert.JSONEq(t, `{"DATABASE_URL":"postgres://dev","API_KEY":"k"}`, got)
	})

	t.Run("missing secret", func(t *testing.T) {
		_, err := r.secret(ctx, awsRef("app/nope", "X"), opts)
		require.ErrorIs(t, err, ErrNotFound)
		assert.NotErrorIs(t, err, ErrNotSignedIn)
	})

	t.Run("missing key", func(t *testing.T) {
		_, err := r.secret(ctx, awsRef(awsSecret, "NOPE"), opts)
		require.ErrorIs(t, err, ErrKeyNotFound)
		assert.Contains(t, err.Error(), "API_KEY", "error lists the keys that do exist")
	})
}

func TestSecret_AWSErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want error
	}{
		{
			name: "expired SSO session",
			err: &smithy.OperationError{
				ServiceID: "Secrets Manager", OperationName: "GetSecretValue",
				Err: fmt.Errorf("get identity: get credentials: %w",
					errors.New("failed to refresh cached credentials, the SSO session has expired or is invalid")),
			},
			want: ErrNotSignedIn,
		},
		{
			name: "expired token",
			err:  &smithy.GenericAPIError{Code: "ExpiredTokenException", Message: "expired"},
			want: ErrNotSignedIn,
		},
		{
			name: "access denied",
			err:  &smithy.GenericAPIError{Code: "AccessDeniedException", Message: "no"},
			want: ErrAccessDenied,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sm := &fakeSecretsManager{err: tt.err}
			r := newTestResolver(t, sm, &fakeOP{})

			_, err := r.secret(context.Background(), awsRef(awsSecret, "K"), Options{NoCache: true})

			require.ErrorIs(t, err, tt.want)
			var rerr *Error
			require.ErrorAs(t, err, &rerr)
			assert.Equal(t, awsRef(awsSecret, "K"), rerr.Ref)
			assert.Equal(t, 1, sm.calls, "credential and permission failures are not retried")
		})
	}
}

func TestSecret_AWSCache(t *testing.T) {
	ctx := context.Background()
	ref := awsRef(awsSecret, "K")

	t.Run("second call is served from the cache", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})

		for range 2 {
			got, err := r.secret(ctx, ref, Options{})
			require.NoError(t, err)
			assert.Equal(t, "v1", got)
		}
		assert.Equal(t, 1, sm.calls)
	})

	t.Run("NoCache neither reads nor writes the cache", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})

		_, err := r.secret(ctx, ref, Options{NoCache: true})
		require.NoError(t, err)
		sm.secrets[awsSecret] = `{"K":"v2"}`

		got, err := r.secret(ctx, ref, Options{})
		require.NoError(t, err)
		assert.Equal(t, "v2", got)
		assert.Equal(t, 2, sm.calls)
	})

	t.Run("a short TTL ignores an older entry", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})

		_, err := r.secret(ctx, ref, Options{CacheTTL: time.Hour})
		require.NoError(t, err)
		sm.secrets[awsSecret] = `{"K":"v2"}`
		time.Sleep(5 * time.Millisecond)

		got, err := r.secret(ctx, ref, Options{CacheTTL: time.Millisecond})
		require.NoError(t, err)
		assert.Equal(t, "v2", got)
	})

	t.Run("credentials do not share entries", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: `{"K":"dev"}`}, accessKey: "AKIADEV"}
		r := newTestResolver(t, sm, &fakeOP{})

		_, err := r.secret(ctx, ref, Options{})
		require.NoError(t, err)

		sm.secrets[awsSecret] = `{"K":"prod"}`
		sm.accessKey = "AKIAPROD"
		got, err := r.secret(ctx, ref, Options{})
		require.NoError(t, err)
		assert.Equal(t, "prod", got)

		sm.accessKey = "AKIADEV"
		got, err = r.secret(ctx, ref, Options{})
		require.NoError(t, err)
		assert.Equal(t, "dev", got, "the first identity's entry is still served to it")
	})

	t.Run("expiring keys share entries by account", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})
		r.newAWS = rotatingKeys(sm, "111111111111")

		for range 2 {
			_, err := r.secret(ctx, ref, Options{})
			require.NoError(t, err)
		}
		assert.Equal(t, 1, sm.calls, "a new key per process must still hit the cache")
	})

	t.Run("expiring keys without an account skip the cache", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})
		r.newAWS = rotatingKeys(sm, "")

		for range 2 {
			_, err := r.secret(ctx, ref, Options{})
			require.NoError(t, err)
		}
		assert.Equal(t, 2, sm.calls)
	})

	t.Run("binary secrets survive the cache", func(t *testing.T) {
		bin := []byte{0x00, 0xff, 0xfe, 'a', 0x80}
		sm := &fakeSecretsManager{binary: map[string][]byte{"app/cert": bin}}
		r := newTestResolver(t, sm, &fakeOP{})

		for range 2 {
			got, err := r.secret(ctx, awsRef("app/cert", ""), Options{})
			require.NoError(t, err)
			assert.Equal(t, string(bin), got)
		}
		assert.Equal(t, 1, sm.calls)
	})

	t.Run("separators in names don't collide", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{
			"app#prod": `{"token":"a"}`,
			"app":      `{"prod#token":"b"}`,
		}}
		r := newTestResolver(t, sm, &fakeOP{})

		a, err := r.secret(ctx, awsRef("app#prod", "token"), Options{})
		require.NoError(t, err)
		b, err := r.secret(ctx, awsRef("app", "prod#token"), Options{})
		require.NoError(t, err)
		assert.Equal(t, []string{"a", "b"}, []string{a, b})
	})

	t.Run("negative TTL skips the cache", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})

		for range 2 {
			_, err := r.secret(ctx, ref, Options{CacheTTL: -time.Second})
			require.NoError(t, err)
		}
		assert.Equal(t, 2, sm.calls)
	})

	t.Run("canceled context beats a cache hit", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: jsonV1}}
		r := newTestResolver(t, sm, &fakeOP{})
		_, err := r.secret(ctx, ref, Options{})
		require.NoError(t, err)

		canceled, cancel := context.WithCancel(ctx)
		cancel()
		got, err := r.secret(canceled, ref, Options{})

		require.ErrorIs(t, err, context.Canceled)
		assert.Empty(t, got)
	})

	t.Run("regions do not share entries", func(t *testing.T) {
		sm := &fakeSecretsManager{secrets: map[string]string{awsSecret: `{"K":"east"}`}}
		r := newTestResolver(t, sm, &fakeOP{})

		_, err := r.secret(ctx, ref, Options{AWS: AWSOptions{Region: "us-east-1"}})
		require.NoError(t, err)
		sm.secrets[awsSecret] = `{"K":"west"}`

		got, err := r.secret(ctx, ref, Options{AWS: AWSOptions{Region: "us-west-2"}})
		require.NoError(t, err)
		assert.Equal(t, "west", got)
	})
}

func TestSecret_OnePassword(t *testing.T) {
	op := &fakeOP{fields: map[string]string{
		opTokenRef:                    opValue,
		"op://Shared/app/db/password": "pw",
	}}
	r := newTestResolver(t, &fakeSecretsManager{}, op)
	ctx := context.Background()
	opts := Options{NoCache: true}

	t.Run("field from Key", func(t *testing.T) {
		got, err := r.secret(ctx, Ref{Backend: OnePassword, Secret: opItem, Key: opField}, opts)
		require.NoError(t, err)
		assert.Equal(t, opValue, got)
	})

	t.Run("item from the default vault", func(t *testing.T) {
		o := Options{NoCache: true, OnePassword: OnePasswordOptions{Vault: "Dev"}}
		got, err := r.secret(ctx, Ref{Backend: OnePassword, Secret: "app", Key: opField}, o)
		require.NoError(t, err)
		assert.Equal(t, opValue, got)
	})

	t.Run("field in an op:// reference", func(t *testing.T) {
		got, err := r.secret(ctx, Ref{Backend: OnePassword, Secret: "op://Shared/app/db/password"}, opts)
		require.NoError(t, err)
		assert.Equal(t, "pw", got)
	})

	t.Run("whole item without a field", func(t *testing.T) {
		before := op.calls
		_, err := r.secret(ctx, Ref{Backend: OnePassword, Secret: opItem}, opts)
		require.ErrorIs(t, err, ErrKeyRequired)
		assert.Equal(t, before, op.calls, "rejected before running op")
	})

	t.Run("missing item", func(t *testing.T) {
		_, err := r.secret(ctx, Ref{Backend: OnePassword, Secret: "Dev/nope", Key: opField}, opts)
		require.ErrorIs(t, err, ErrNotFound)
	})
}

func TestSecret_OnePasswordErrors(t *testing.T) {
	tests := []struct {
		name   string
		stderr string
		want   error
	}{
		{"not signed in", "[ERROR] You are not currently signed in. Please run `op signin --help`", ErrNotSignedIn},
		{"session expired", "[ERROR] session expired, sign in to create a new session", ErrNotSignedIn},
		{"locked app", "[ERROR] error initializing client: biometric unlock was dismissed", ErrNotSignedIn},
		{"missing vault", `[ERROR] "Nope" isn't a vault in this account.`, ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newTestResolver(t, &fakeSecretsManager{}, &fakeOP{stderr: tt.stderr})

			ref := Ref{Backend: OnePassword, Secret: opItem, Key: opField}

			_, err := r.secret(context.Background(), ref, Options{})

			require.ErrorIs(t, err, tt.want)
			assert.NotContains(t, err.Error(), "AWS")
		})
	}
}

func TestSecret_OnePasswordCache(t *testing.T) {
	ref := Ref{Backend: OnePassword, Secret: opItem, Key: opField}
	read := func(t *testing.T, r resolver, o OnePasswordOptions) string {
		t.Helper()
		got, err := r.secret(context.Background(), ref, Options{OnePassword: o})
		require.NoError(t, err)
		return got
	}

	t.Run("off by default", func(t *testing.T) {
		op := &fakeOP{fields: map[string]string{opTokenRef: opValue}}
		r := newTestResolver(t, &fakeSecretsManager{}, op)

		read(t, r, OnePasswordOptions{Account: opAccount})
		read(t, r, OnePasswordOptions{Account: opAccount})
		assert.Equal(t, 2, op.calls)
	})

	t.Run("opt-in with an account", func(t *testing.T) {
		op := &fakeOP{fields: map[string]string{opTokenRef: opValue}}
		r := newTestResolver(t, &fakeSecretsManager{}, op)
		o := OnePasswordOptions{Account: opAccount, Cache: true}

		assert.Equal(t, opValue, read(t, r, o))
		assert.Equal(t, opValue, read(t, r, o))
		assert.Equal(t, 1, op.calls)

		op.fields[opTokenRef] = "other"
		assert.Equal(t, "other", read(t, r, OnePasswordOptions{Account: "personal", Cache: true}),
			"accounts do not share entries")
	})

	t.Run("opt-in without a known account reads op every time", func(t *testing.T) {
		op := &fakeOP{fields: map[string]string{opTokenRef: opValue}}
		r := newTestResolver(t, &fakeSecretsManager{}, op)

		read(t, r, OnePasswordOptions{Cache: true})
		read(t, r, OnePasswordOptions{Cache: true})
		assert.Equal(t, 2, op.calls)
	})

	t.Run("service account tokens do not share entries", func(t *testing.T) {
		op := &fakeOP{fields: map[string]string{opTokenRef: "a"}}
		r := newTestResolver(t, &fakeSecretsManager{}, op)
		o := OnePasswordOptions{Cache: true}

		t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "ops_token_a")
		assert.Equal(t, "a", read(t, r, o))

		op.fields[opTokenRef] = "b"
		t.Setenv("OP_SERVICE_ACCOUNT_TOKEN", "ops_token_b")
		assert.Equal(t, "b", read(t, r, o))
	})
}

func TestSecret_OnePasswordWithoutCLI(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := defaultResolver()

	_, err := r.secret(context.Background(),
		Ref{Backend: OnePassword, Secret: opItem, Key: opField}, Options{NoCache: true})

	require.ErrorIs(t, err, ErrBackendUnavailable)
	assert.NotErrorIs(t, err, ErrNotSignedIn)
}

func TestSecret_ContextErrors(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer cancel()
	<-ctx.Done()

	op := &fakeOP{stderr: "signal: killed"}
	r := newTestResolver(t, &fakeSecretsManager{}, op)

	_, err := r.secret(ctx, Ref{Backend: OnePassword, Secret: opItem, Key: opField}, Options{NoCache: true})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	var rerr *Error
	require.ErrorAs(t, err, &rerr)
	assert.NoError(t, rerr.Kind)
}

func TestSecret_InvalidRef(t *testing.T) {
	r := newTestResolver(t, &fakeSecretsManager{}, &fakeOP{})
	refs := []Ref{
		{Backend: AWS},
		{Backend: "gcp", Secret: "x"},
		{Backend: OnePassword, Secret: "a/b/c/d/e"},
	}
	for _, ref := range refs {
		t.Run(ref.String(), func(t *testing.T) {
			_, err := r.secret(context.Background(), ref, Options{})
			require.ErrorIs(t, err, ErrInvalidRef)
		})
	}
}

func TestError_Message(t *testing.T) {
	sm := &fakeSecretsManager{secrets: map[string]string{}}
	r := newTestResolver(t, sm, &fakeOP{})

	_, err := r.secret(context.Background(), awsRef(awsSecret, "K"), Options{NoCache: true})

	require.Error(t, err)
	assert.True(t, strings.HasPrefix(err.Error(), "resolve aws:app/dev#K: "), err.Error())
}

func TestSecret_OnePasswordFieldInBothPlaces(t *testing.T) {
	op := &fakeOP{}
	r := newTestResolver(t, &fakeSecretsManager{}, op)

	_, err := r.secret(context.Background(),
		Ref{Backend: OnePassword, Secret: "op://Dev/app/password", Key: opField}, Options{})

	require.ErrorIs(t, err, ErrInvalidRef)
	assert.Zero(t, op.calls)
}
