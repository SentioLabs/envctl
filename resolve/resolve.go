// Package resolve reads one secret from AWS Secrets Manager or 1Password.
//
// It is for programs that embed envctl as a library. It needs no
// .envctl.yaml: the caller passes backend settings in Options. AWS values
// are cached in envctl's encrypted cache (OS keyring, or AES-GCM files)
// unless Options.NoCache is set. 1Password values are cached only when
// OnePasswordOptions.Cache is set.
//
//	v, err := resolve.Secret(ctx, resolve.Ref{
//		Backend: resolve.AWS,
//		Secret:  "myapp/dev",
//		Key:     "DATABASE_URL",
//	}, resolve.Options{AWS: resolve.AWSOptions{Region: "us-east-1"}})
//	if errors.Is(err, resolve.ErrNotSignedIn) {
//		// ask the user to run "aws sso login"
//	}
package resolve

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"github.com/sentiolabs/envctl/internal/aws"
	"github.com/sentiolabs/envctl/internal/cache"
	"github.com/sentiolabs/envctl/internal/onepassword"
)

// Backend names a secret store. The values match the backend names in .envctl.yaml.
type Backend string

const (
	// AWS is AWS Secrets Manager.
	AWS Backend = "aws"
	// OnePassword is 1Password, read through the op CLI.
	OnePassword Backend = "1pass"
)

// DefaultCacheTTL applies when Options.CacheTTL is zero. It matches the CLI's default.
const DefaultCacheTTL = 15 * time.Minute

// Ref names one secret value.
type Ref struct {
	// Backend is the store to read from.
	Backend Backend

	// Secret is the AWS secret name or ARN, or the 1Password item.
	// A 1Password item can be "item", "vault/item", "vault/item/field"
	// or "op://vault/item[/section]/field".
	Secret string

	// Key selects one key of a JSON AWS secret, or one 1Password field.
	// A 1Password Ref names its field in Secret or in Key, not both.
	// When Key is empty, AWS returns the secret's stored value verbatim
	// (SecretString, or SecretBinary as bytes). 1Password then needs the
	// field in Secret and returns ErrKeyRequired without one.
	Key string
}

// String formats the reference as backend:secret#key.
func (r Ref) String() string {
	s := string(r.Backend) + ":" + r.Secret
	if r.Key != "" {
		s += "#" + r.Key
	}
	return s
}

// Options holds backend settings and cache behavior for one call.
type Options struct {
	AWS         AWSOptions
	OnePassword OnePasswordOptions

	// NoCache skips the cache for both reads and writes.
	NoCache bool

	// CacheTTL bounds how old a cached value may be, and how long a value
	// written by this call stays cached. Zero means DefaultCacheTTL. A
	// negative TTL skips the cache, like NoCache.
	CacheTTL time.Duration
}

// AWSOptions configures AWS Secrets Manager. Empty fields fall back to the
// AWS SDK's default chain (AWS_REGION, AWS_PROFILE, ~/.aws/config).
type AWSOptions struct {
	Region  string
	Profile string
}

// OnePasswordOptions configures 1Password.
type OnePasswordOptions struct {
	// Vault is used when Ref.Secret names no vault.
	Vault string
	// Account selects an account when several are signed in.
	Account string

	// Cache allows caching 1Password values. It's off by default, because
	// a cached value skips 1Password's unlock prompt until it expires.
	// Caching also needs a known account: Account, OP_ACCOUNT or
	// OP_SERVICE_ACCOUNT_TOKEN. Without one the call reads op directly.
	Cache bool
}

// Secret returns the value that ref names.
//
// Errors are *Error values. Check them with errors.Is against ErrNotFound,
// ErrKeyNotFound, ErrKeyRequired, ErrNotSignedIn, ErrAccessDenied,
// ErrBackendUnavailable and ErrInvalidRef. A canceled or expired ctx
// matches context.Canceled or context.DeadlineExceeded.
func Secret(ctx context.Context, ref Ref, opts Options) (string, error) {
	return defaultResolver().secret(ctx, ref, opts)
}

// awsClient is the part of the AWS client a resolver uses.
type awsClient interface {
	GetSecretKey(ctx context.Context, name, key string) (string, error)
	GetSecretRaw(ctx context.Context, name string) ([]byte, error)
	Region() string
	Identity(ctx context.Context) (string, error)
}

// onePasswordClient is the part of the 1Password client a resolver uses.
type onePasswordClient interface {
	GetSecretKey(ctx context.Context, ref, key string) (string, error)
}

// resolver holds the backend constructors, so tests can swap in fakes.
type resolver struct {
	newAWS         func(ctx context.Context, o AWSOptions) (awsClient, error)
	newOnePassword func(o OnePasswordOptions) (onePasswordClient, error)
	cacheBackend   cache.BackendType
}

func defaultResolver() resolver {
	return resolver{
		newAWS: func(ctx context.Context, o AWSOptions) (awsClient, error) {
			// The resolver caches values itself, keyed by identity too.
			return aws.NewSecretsClientWithOptions(ctx, aws.ClientOptions{
				Region:  o.Region,
				Profile: o.Profile,
				NoCache: true,
			})
		},
		newOnePassword: func(o OnePasswordOptions) (onePasswordClient, error) {
			return onepassword.NewClient(onepassword.ClientOptions{
				DefaultVault: o.Vault,
				Account:      o.Account,
			})
		},
		cacheBackend: cache.BackendAuto,
	}
}

func (r resolver) secret(ctx context.Context, ref Ref, opts Options) (string, error) {
	// A cache hit never touches ctx, so check it up front.
	if err := ctx.Err(); err != nil {
		return "", newError(ref, err)
	}
	if err := validate(ref); err != nil {
		return "", newError(ref, err)
	}

	var (
		v   string
		err error
	)
	switch ref.Backend {
	case AWS:
		v, err = r.fromAWS(ctx, ref, opts)
	case OnePassword:
		v, err = r.fromOnePassword(ctx, ref, opts)
	}
	if err != nil {
		return "", newError(ref, err)
	}
	return v, nil
}

func (r resolver) fromAWS(ctx context.Context, ref Ref, opts Options) (string, error) {
	client, err := r.newAWS(ctx, opts.AWS)
	if err != nil {
		return "", err
	}

	fetch := func() (string, error) {
		if ref.Key == "" {
			raw, err := client.GetSecretRaw(ctx, ref.Secret)
			return string(raw), err
		}
		return client.GetSecretKey(ctx, ref.Secret, ref.Key)
	}
	if !cacheEnabled(opts) {
		return fetch()
	}

	// Scope entries by the principal the SDK resolved (key ID or account),
	// so two principals never share one. Resolving it also means a cache
	// hit still needs valid credentials.
	identity, err := client.Identity(ctx)
	if err != nil {
		return "", err
	}
	if identity == "" {
		return fetch()
	}
	return r.cached(ctx, []string{"aws", client.Region(), identity}, ref, opts, fetch)
}

func (r resolver) fromOnePassword(ctx context.Context, ref Ref, opts Options) (string, error) {
	fetch := func() (string, error) {
		client, err := r.newOnePassword(opts.OnePassword)
		if err != nil {
			return "", err
		}
		return client.GetSecretKey(ctx, ref.Secret, ref.Key)
	}

	identity, ok := onePasswordIdentity(opts.OnePassword)
	if !opts.OnePassword.Cache || !ok || !cacheEnabled(opts) {
		return fetch()
	}
	return r.cached(ctx, []string{"1pass", identity, opts.OnePassword.Vault}, ref, opts, fetch)
}

// onePasswordIdentity names the 1Password account a call will read from.
// A service account token wins over any account, as it does for op. It
// returns false when op would pick the account itself, which can change
// between calls.
func onePasswordIdentity(o OnePasswordOptions) (string, bool) {
	if token := os.Getenv("OP_SERVICE_ACCOUNT_TOKEN"); token != "" {
		sum := sha256.Sum256([]byte(token))
		return "token=" + hex.EncodeToString(sum[:]), true
	}
	account := o.Account
	if account == "" {
		account = os.Getenv("OP_ACCOUNT")
	}
	return "account=" + account, account != ""
}

// cacheEnabled reports whether opts allow the cache at all.
func cacheEnabled(opts Options) bool {
	return !opts.NoCache && opts.CacheTTL >= 0
}

// cached serves ref from the cache when it holds a fresh value, and stores
// what fetch returns otherwise. Cache failures never fail the call, but a
// ctx that ends while the cache waits for the keyring does.
func (r resolver) cached(
	ctx context.Context, scope []string, ref Ref, opts Options, fetch func() (string, error),
) (string, error) {
	ttl := opts.CacheTTL
	if ttl == 0 {
		ttl = DefaultCacheTTL
	}

	mgr, err := cache.NewManagerContext(ctx, cache.Options{Enabled: true, TTL: ttl, Backend: r.cacheBackend})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		return fetch()
	}

	// JSON arrays keep the parts apart, so a "#" or ":" inside a name can't
	// make two references share an entry. The scope starts with "[", which
	// no CLI cache region does.
	scopeKey, nameKey := jsonKey(scope), jsonKey([]string{ref.Secret, ref.Key})
	if data, err := mgr.Get(scopeKey, nameKey); err == nil {
		if enc, ok := data[cacheValueKey]; ok {
			if v, err := base64.StdEncoding.DecodeString(enc); err == nil {
				return string(v), nil
			}
		}
	}

	v, err := fetch()
	if err != nil {
		return "", err
	}
	// Cache entries are JSON, which would mangle bytes that aren't UTF-8.
	_ = mgr.Set(scopeKey, nameKey, map[string]string{cacheValueKey: base64.StdEncoding.EncodeToString([]byte(v))})
	return v, nil
}

// jsonKey encodes parts as a JSON array. Marshaling strings can't fail.
func jsonKey(parts []string) string {
	b, _ := json.Marshal(parts)
	return string(b)
}

// cacheValueKey is the one key inside a resolver cache entry.
const cacheValueKey = "value"

// validate rejects references that can't name a value, before any backend call.
func validate(ref Ref) error {
	if ref.Secret == "" {
		return fmt.Errorf("%w: secret is empty", ErrInvalidRef)
	}

	switch ref.Backend {
	case AWS:
		return nil
	case OnePassword:
		parsed, err := onepassword.ParseReference(ref.Secret)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidRef, err)
		}
		if ref.Key == "" && parsed.Field == "" {
			return fmt.Errorf("%w: %q names a whole item", ErrKeyRequired, ref.Secret)
		}
		if ref.Key != "" && parsed.Field != "" {
			return fmt.Errorf("%w: field %q in Secret conflicts with Key %q", ErrInvalidRef, parsed.Field, ref.Key)
		}
		return nil
	default:
		return fmt.Errorf("%w: unknown backend %q (want %q or %q)", ErrInvalidRef, ref.Backend, AWS, OnePassword)
	}
}
