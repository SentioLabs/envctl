package onepassword

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/sentiolabs/envctl/internal/errors"
)

// Client provides access to 1Password via the op CLI.
// It implements the secrets.Client interface.
type Client struct {
	defaultVault string   // Default vault to use when not specified in reference
	account      string   // Account shorthand for multi-account setups
	exec         ExecFunc // Runs the op binary; nil means execOP
}

// ExecFunc runs the op binary and returns its stdout and stderr.
// Tests replace it to fake op without the binary installed.
type ExecFunc func(ctx context.Context, args ...string) (stdout, stderr []byte, err error)

// opWaitDelay bounds how long a killed op may hold its output pipes.
const opWaitDelay = time.Second

// signInRequired is the message for every 1Password sign-in failure.
const signInRequired = "unlock 1Password or run 'op signin'"

// ClientOptions configures the 1Password client.
type ClientOptions struct {
	DefaultVault string // Default vault name or ID
	Account      string // Account shorthand (optional)
}

// NewClient creates a new 1Password client.
func NewClient(opts ClientOptions) (*Client, error) {
	// Verify op CLI is available
	if err := checkCLI(); err != nil {
		return nil, err
	}

	return &Client{
		defaultVault: opts.DefaultVault,
		account:      opts.Account,
	}, nil
}

// NewClientWithExec creates a client that runs op through exec.
// It skips the check for the op binary.
func NewClientWithExec(opts ClientOptions, exec ExecFunc) *Client {
	return &Client{
		defaultVault: opts.DefaultVault,
		account:      opts.Account,
		exec:         exec,
	}
}

// Name returns the backend name.
func (c *Client) Name() string {
	return "1password"
}

// GetSecret retrieves all key-value pairs from a 1Password item.
// secretRef can be:
//   - item name (uses default vault)
//   - vault/item
//   - op://vault/item
func (c *Client) GetSecret(ctx context.Context, secretRef string) (map[string]string, error) {
	ref, err := ParseReference(secretRef)
	if err != nil {
		return nil, &errors.SecretNotFoundError{Backend: errors.BackendOnePassword, SecretName: secretRef}
	}

	// Use default vault if not specified
	if ref.Vault == "" {
		ref.Vault = c.defaultVault
	}

	// Fetch the item
	item, err := c.getItem(ctx, ref)
	if err != nil {
		return nil, err
	}

	// Convert fields to map
	filter := DefaultFieldFilter()
	return item.ToMap(filter), nil
}

// GetSecretKey retrieves a specific field from a 1Password item.
func (c *Client) GetSecretKey(ctx context.Context, secretRef, key string) (string, error) {
	ref, err := ParseReference(secretRef)
	if err != nil {
		return "", &errors.SecretNotFoundError{Backend: errors.BackendOnePassword, SecretName: secretRef}
	}

	// Use default vault if not specified
	if ref.Vault == "" {
		ref.Vault = c.defaultVault
	}

	// If we have a field specified in the ref, use that instead of key parameter
	fieldName := key
	if ref.Field != "" {
		fieldName = ref.Field
	}

	// Try to read the field directly using op read
	fieldRef := &Reference{
		Vault:   ref.Vault,
		Item:    ref.Item,
		Section: ref.Section,
		Field:   fieldName,
	}

	value, err := c.readField(ctx, fieldRef)
	if err == nil {
		return value, nil
	}

	// A second op call can't help after a sign-in failure or a canceled
	// ctx. It would only prompt for unlock again.
	if _, ok := stderrors.AsType[*errors.CredentialsError](err); ok {
		return "", err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return "", ctxErr
	}
	return c.fieldFromItem(ctx, ref, fieldName, secretRef)
}

// fieldFromItem fetches the whole item and finds the field in it. It's the
// fallback when op read fails.
func (c *Client) fieldFromItem(ctx context.Context, ref *Reference, fieldName, secretRef string) (string, error) {
	// The ref must not name a field, or getItem would run "op read" again
	// instead of "op item get".
	item, err := c.getItem(ctx, &Reference{Vault: ref.Vault, Item: ref.Item})
	if err != nil {
		return "", err
	}

	if value, ok := item.LookupField(ref.Section, fieldName); ok {
		return value, nil
	}

	var fields []string
	for _, f := range item.Fields {
		if f.Label != "" {
			fields = append(fields, f.Label)
		}
	}
	return "", &errors.KeyNotFoundError{
		SecretName:    secretRef,
		Key:           fieldName,
		AvailableKeys: fields,
	}
}

// getItem fetches a full 1Password item.
func (c *Client) getItem(ctx context.Context, ref *Reference) (*Item, error) {
	args := ref.CLIArgs()
	if c.account != "" {
		args = append(args, flagAccount, c.account)
	}

	output, err := c.runOP(ctx, args...)
	if err != nil {
		return nil, c.mapError(ref.ItemRef(), err)
	}

	var item Item
	if err := json.Unmarshal(output, &item); err != nil {
		return nil, &errors.InvalidSecretFormatError{SecretName: ref.ItemRef()}
	}

	return &item, nil
}

// readField reads a single field value using op read.
func (c *Client) readField(ctx context.Context, ref *Reference) (string, error) {
	args := []string{"read", ref.String()}
	if c.account != "" {
		args = append(args, flagAccount, c.account)
	}

	output, err := c.runOP(ctx, args...)
	if err != nil {
		return "", err
	}

	// op read ends the value with one newline. Everything else is the value.
	return strings.TrimSuffix(string(output), "\n"), nil
}

// runOP executes the op CLI with the given arguments.
func (c *Client) runOP(ctx context.Context, args ...string) ([]byte, error) {
	run := c.exec
	if run == nil {
		run = execOP
	}

	stdout, stderr, err := run(ctx, args...)
	if err != nil {
		// A canceled or timed-out op reports "signal: killed". Return the
		// context's error so callers can tell a timeout from a backend failure.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		stderrStr := string(stderr)
		if isSignInError(withoutQuoted(stderrStr)) {
			return nil, &errors.CredentialsError{Backend: errors.BackendOnePassword, Message: signInRequired}
		}
		return nil, fmt.Errorf("op command failed: %s", stderrStr)
	}

	return stdout, nil
}

// execOP runs the real op binary. CommandContext kills it when ctx ends.
func execOP(ctx context.Context, args ...string) (stdout, stderr []byte, err error) {
	cmd := exec.CommandContext(ctx, "op", args...)
	// Bound how long Run waits on op's pipes after ctx ends, in case a
	// child process still holds them.
	cmd.WaitDelay = opWaitDelay

	var out, errOut bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errOut

	err = cmd.Run()
	return out.Bytes(), errOut.Bytes(), err
}

// quoted matches the item, vault and field names op quotes in its errors.
var quoted = regexp.MustCompile(`"[^"]*"`)

// withoutQuoted drops quoted names from an op error, so an item named
// "biometric-api" can't read as a sign-in failure.
func withoutQuoted(msg string) string {
	return quoted.ReplaceAllString(msg, `""`)
}

// isSignInError reports whether op's stderr says the session is missing or locked.
func isSignInError(stderr string) bool {
	return strings.Contains(stderr, "not signed in") ||
		strings.Contains(stderr, "not currently signed in") ||
		strings.Contains(stderr, "session expired") ||
		strings.Contains(stderr, "biometric")
}

// mapError converts op CLI errors to envctl error types.
func (c *Client) mapError(secretRef string, err error) error {
	// runOP already classified these. Matching their text below would turn
	// a sign-in failure into "not found".
	if _, ok := stderrors.AsType[*errors.CredentialsError](err); ok {
		return err
	}
	if stderrors.Is(err, context.Canceled) || stderrors.Is(err, context.DeadlineExceeded) {
		return err
	}

	errStr := withoutQuoted(err.Error())

	if strings.Contains(errStr, "isn't an item") ||
		strings.Contains(errStr, "isn't a vault") ||
		strings.Contains(errStr, "not found") ||
		strings.Contains(errStr, "doesn't exist") {
		return &errors.SecretNotFoundError{Backend: errors.BackendOnePassword, SecretName: secretRef}
	}

	if strings.Contains(errStr, "not signed in") ||
		strings.Contains(errStr, "session expired") {
		return &errors.CredentialsError{Backend: errors.BackendOnePassword, Message: signInRequired}
	}

	if strings.Contains(errStr, "access denied") ||
		strings.Contains(errStr, "permission") {
		return &errors.AccessDeniedError{SecretName: secretRef}
	}

	return err
}

// checkCLI verifies the op CLI is installed and accessible.
func checkCLI() error {
	_, err := exec.LookPath("op")
	if err != nil {
		return &errors.BackendUnavailableError{
			Backend: errors.BackendOnePassword,
			Message: "1Password CLI (op) not found. " +
				"Please install it: https://developer.1password.com/docs/cli/get-started/",
		}
	}
	return nil
}

// CheckAuth verifies 1Password authentication status.
// Returns nil if authenticated, error otherwise.
func (c *Client) CheckAuth(ctx context.Context) error {
	// Try to list vaults as a quick auth check
	_, err := c.runOP(ctx, "vault", "list", flagFormat, formatJSON)
	return err
}

// ListVaults returns available vaults.
func (c *Client) ListVaults(ctx context.Context) ([]VaultRef, error) {
	output, err := c.runOP(ctx, "vault", "list", flagFormat, formatJSON)
	if err != nil {
		return nil, err
	}

	var vaults []VaultRef
	if err := json.Unmarshal(output, &vaults); err != nil {
		return nil, fmt.Errorf("failed to parse vault list: %w", err)
	}

	return vaults, nil
}
