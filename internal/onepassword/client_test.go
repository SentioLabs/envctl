//nolint:testpackage // Testing the exec seam requires same package
package onepassword

import (
	"context"
	stderrors "errors"
	"os/exec"
	"testing"

	"github.com/sentiolabs/envctl/internal/errors"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeExec returns an ExecFunc that answers every op call with the given
// stdout, stderr and error.
func fakeExec(stdout, stderr string, err error) ExecFunc {
	return func(_ context.Context, _ ...string) ([]byte, []byte, error) {
		return []byte(stdout), []byte(stderr), err
	}
}

// op subcommands the assertions below expect.
const (
	cmdRead  = "read"
	cmdGet   = "get"
	opRefDev = "Dev/app"
)

func newFakeClient(exec ExecFunc) *Client {
	return &Client{exec: exec}
}

func TestGetSecretKey_NotSignedInIsCredentialsError(t *testing.T) {
	stderrs := []string{
		"[ERROR] 2026/12/17 12:00:00 You are not currently signed in. Please run `op signin --help`",
		"[ERROR] 2026/12/17 12:00:00 account is not signed in",
		"[ERROR] 2026/12/17 12:00:00 session expired, sign in to create a new session",
	}
	for _, stderr := range stderrs {
		t.Run(stderr, func(t *testing.T) {
			c := newFakeClient(fakeExec("", stderr, stderrors.New("exit status 1")))

			_, err := c.GetSecretKey(context.Background(), opRefDev, "token")

			_, ok := stderrors.AsType[*errors.CredentialsError](err)
			require.True(t, ok, "want CredentialsError, got %T: %v", err, err)
		})
	}
}

func TestGetSecretKey_MissingItemIsSecretNotFound(t *testing.T) {
	stderr := `[ERROR] 2026/12/17 12:00:00 "app" isn't an item in the "Dev" vault.`
	c := newFakeClient(fakeExec("", stderr, stderrors.New("exit status 1")))

	_, err := c.GetSecretKey(context.Background(), opRefDev, "token")

	_, ok := stderrors.AsType[*errors.SecretNotFoundError](err)
	require.True(t, ok, "want SecretNotFoundError, got %T: %v", err, err)
}

func TestGetSecretKey_ReturnsFieldValue(t *testing.T) {
	var gotArgs []string
	c := newFakeClient(func(_ context.Context, args ...string) ([]byte, []byte, error) {
		gotArgs = args
		return []byte("s3cret\n"), nil, nil
	})

	got, err := c.GetSecretKey(context.Background(), opRefDev, "token")

	require.NoError(t, err)
	assert.Equal(t, "s3cret", got)
	assert.Equal(t, []string{cmdRead, "op://Dev/app/token"}, gotArgs)
}

func TestGetSecretKey_CanceledContextReturnsContextError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c := newFakeClient(fakeExec("", "", &exec.ExitError{}))

	_, err := c.GetSecretKey(ctx, opRefDev, "token")

	require.ErrorIs(t, err, context.Canceled)
}

func TestMapError_PassesTypedErrorsThrough(t *testing.T) {
	cred := &errors.CredentialsError{Backend: errors.BackendOnePassword, Message: "sign in"}

	got := (&Client{}).mapError("Dev/app", cred)

	assert.Same(t, cred, got)
}

func TestGetSecretKey_KeepsSection(t *testing.T) {
	var gotArgs []string
	c := newFakeClient(func(_ context.Context, args ...string) ([]byte, []byte, error) {
		gotArgs = args
		return []byte("pw"), nil, nil
	})

	_, err := c.GetSecretKey(context.Background(), "op://Shared/app/db/password", "")

	require.NoError(t, err)
	assert.Equal(t, []string{cmdRead, "op://Shared/app/db/password"}, gotArgs)
}

func TestGetSecretKey_FallbackFetchesWholeItem(t *testing.T) {
	var calls [][]string
	c := newFakeClient(func(_ context.Context, args ...string) ([]byte, []byte, error) {
		calls = append(calls, args)
		if args[0] == cmdRead {
			return nil, []byte("[ERROR] could not read secret"), stderrors.New("exit status 1")
		}
		return []byte(`{"fields":[{"label":"token","value":"s3cret"}]}`), nil, nil
	})

	got, err := c.GetSecretKey(context.Background(), opRefDev, "token")

	require.NoError(t, err)
	assert.Equal(t, "s3cret", got)
	require.Len(t, calls, 2)
	assert.Equal(t, []string{cmdItem, cmdGet, "app", flagFormat, formatJSON, flagVault, "Dev"}, calls[1])
}

// failRead fails every "op read" and answers "op item get" with itemJSON.
func failRead(itemJSON string) ExecFunc {
	return func(_ context.Context, args ...string) ([]byte, []byte, error) {
		if args[0] == cmdRead {
			return nil, []byte("[ERROR] could not read secret"), stderrors.New("exit status 1")
		}
		return []byte(itemJSON), nil, nil
	}
}

func TestGetSecretKey_FallbackHonorsSection(t *testing.T) {
	item := `{"fields":[
		{"label":"password","value":"admin-pw","section":{"id":"s1","label":"admin"}},
		{"label":"password","value":"db-pw","section":{"id":"s2","label":"db"}}
	]}`

	got, err := newFakeClient(failRead(item)).GetSecretKey(context.Background(), "op://Shared/app/db/password", "")
	require.NoError(t, err)
	assert.Equal(t, "db-pw", got)

	_, err = newFakeClient(failRead(item)).GetSecretKey(context.Background(), "op://Shared/app/web/password", "")
	_, ok := stderrors.AsType[*errors.KeyNotFoundError](err)
	require.True(t, ok, "a field in another section must not answer; got %v", err)
}

func TestGetSecretKey_FallbackReturnsEmptyField(t *testing.T) {
	item := `{"fields":[{"label":"token","value":""}]}`

	got, err := newFakeClient(failRead(item)).GetSecretKey(context.Background(), opRefDev, "token")

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGetSecretKey_PreservesWhitespace(t *testing.T) {
	c := newFakeClient(fakeExec("  padded secret \n", "", nil))

	got, err := c.GetSecretKey(context.Background(), opRefDev, "token")

	require.NoError(t, err)
	assert.Equal(t, "  padded secret ", got, "only op's trailing newline is removed")
}

func TestGetSecretKey_ItemNamedLikeSignInError(t *testing.T) {
	for _, name := range []string{"biometric-api", "not signed in", "session expired"} {
		t.Run(name, func(t *testing.T) {
			stderr := `[ERROR] 2026/12/17 12:00:00 "` + name + `" isn't an item in the "Dev" vault.`
			c := newFakeClient(fakeExec("", stderr, stderrors.New("exit status 1")))

			_, err := c.GetSecretKey(context.Background(), "Dev/"+name, "token")

			_, ok := stderrors.AsType[*errors.SecretNotFoundError](err)
			require.True(t, ok, "want SecretNotFoundError, got %T: %v", err, err)
		})
	}
}

func TestGetSecretKey_SignInFailureRunsOpOnce(t *testing.T) {
	calls := 0
	c := newFakeClient(func(_ context.Context, _ ...string) ([]byte, []byte, error) {
		calls++
		return nil, []byte("[ERROR] You are not currently signed in."), stderrors.New("exit status 1")
	})

	_, err := c.GetSecretKey(context.Background(), opRefDev, "token")

	_, ok := stderrors.AsType[*errors.CredentialsError](err)
	require.True(t, ok, "got %T: %v", err, err)
	assert.Equal(t, 1, calls, "no fallback, so op doesn't prompt for unlock twice")
}
