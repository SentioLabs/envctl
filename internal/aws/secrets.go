// Package aws provides AWS Secrets Manager integration.
package aws

import (
	"context"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"net"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/sentiolabs/envctl/internal/cache"
	"github.com/sentiolabs/envctl/internal/errors"
)

const (
	// maxRetries is the maximum number of retry attempts.
	maxRetries = 3
	// baseBackoff is the base backoff duration for retries.
	baseBackoff = 100 * time.Millisecond
)

// rawCachePrefix namespaces raw cache entries so they never collide with parsed ones.
const rawCachePrefix = "raw:"

// rawCacheKey is the single key inside a raw cache entry's map.
const rawCacheKey = "_raw"

// SecretValueAPI is the one Secrets Manager call this client needs.
// *secretsmanager.Client satisfies it. Tests pass a fake.
type SecretValueAPI interface {
	GetSecretValue(
		ctx context.Context,
		params *secretsmanager.GetSecretValueInput,
		optFns ...func(*secretsmanager.Options),
	) (*secretsmanager.GetSecretValueOutput, error)
}

// SecretsClient provides access to AWS Secrets Manager.
type SecretsClient struct {
	client         SecretValueAPI
	resolvedRegion string // region the SDK settled on
	cacheScope     string // keys the CLI cache by region and credential source
	credentials    aws.CredentialsProvider
	cache          *cache.Manager
	noCache        bool
	refresh        bool
}

// ClientOptions configures the secrets client.
type ClientOptions struct {
	Region  string
	Profile string
	Cache   *cache.Manager
	NoCache bool // Bypass cache for this request
	Refresh bool // Force refresh and update cache

	// Credentials answers Identity for a client built with
	// NewSecretsClientWithAPI. NewSecretsClientWithOptions ignores it.
	Credentials aws.CredentialsProvider
}

// NewSecretsClient creates a new Secrets Manager client.
func NewSecretsClient(ctx context.Context, region string) (*SecretsClient, error) {
	return NewSecretsClientWithOptions(ctx, ClientOptions{Region: region})
}

// NewSecretsClientWithOptions creates a new Secrets Manager client with options.
func NewSecretsClientWithOptions(ctx context.Context, opts ClientOptions) (*SecretsClient, error) {
	var loadOpts []func(*config.LoadOptions) error

	if opts.Region != "" {
		loadOpts = append(loadOpts, config.WithRegion(opts.Region))
	}
	if opts.Profile != "" {
		loadOpts = append(loadOpts, config.WithSharedConfigProfile(opts.Profile))
	}

	cfg, err := config.LoadDefaultConfig(ctx, loadOpts...)
	if err != nil {
		if _, ok := stderrors.AsType[config.SharedConfigProfileNotExistError](err); ok {
			return nil, &errors.CredentialsError{Message: err.Error(), Underlying: err}
		}
		return nil, &errors.AWSError{
			Operation:  "LoadConfig",
			Message:    err.Error(),
			Hint:       "Check your AWS configuration and AWS_* environment variables",
			Underlying: err,
		}
	}

	return &SecretsClient{
		client:         secretsmanager.NewFromConfig(cfg),
		resolvedRegion: cfg.Region,
		cacheScope:     cacheScope(cfg.Region, credentialSource(cfg, opts.Profile)),
		credentials:    cfg.Credentials,
		cache:          opts.Cache,
		noCache:        opts.NoCache,
		refresh:        opts.Refresh,
	}, nil
}

// NewSecretsClientWithAPI builds a client around an existing API value.
// region is the region api talks to. opts.Profile names the profile api
// uses, for the cache key only. opts.Region is ignored.
func NewSecretsClientWithAPI(api SecretValueAPI, region string, opts ClientOptions) *SecretsClient {
	profile := opts.Profile
	if profile == "" {
		profile = defaultProfile
	}
	return &SecretsClient{
		client:         api,
		resolvedRegion: region,
		cacheScope:     cacheScope(region, "profile="+profile),
		credentials:    opts.Credentials,
		cache:          opts.Cache,
		noCache:        opts.NoCache,
		refresh:        opts.Refresh,
	}
}

// defaultProfile is the shared config profile the SDK uses when none is set.
const defaultProfile = "default"

// credentialSource names where the SDK takes credentials from, in the SDK's
// own order. A profile set in code wins. Then come the AWS_ACCESS_KEY_ID
// keys, a web identity token file, and last the AWS_PROFILE profile. It reads
// only what LoadDefaultConfig already loaded, so it makes no network call.
func credentialSource(cfg aws.Config, explicitProfile string) string {
	if explicitProfile != "" {
		return "profile=" + explicitProfile
	}

	var (
		env    config.EnvConfig
		shared config.SharedConfig
	)
	for _, src := range cfg.ConfigSources {
		switch v := src.(type) {
		case config.EnvConfig:
			env = v
		case config.SharedConfig:
			shared = v
		}
	}

	switch {
	case env.Credentials.HasKeys():
		return "key=" + env.Credentials.AccessKeyID
	case env.WebIdentityTokenFilePath != "":
		return "role=" + env.RoleARN
	case shared.Profile != "":
		return "profile=" + shared.Profile
	default:
		return "profile=" + defaultProfile
	}
}

// cacheScope keys CLI cache entries by region and credential source, so two
// profiles in one region never share an entry. Quoting keeps the parts apart,
// and the leading quote keeps these keys apart from the resolve package's
// keys, which start with "[".
func cacheScope(region, source string) string {
	return strconv.Quote(region) + "|" + strconv.Quote(source)
}

// Identity names whose secrets the client reads, so callers can keep cached
// values from different principals apart. Static keys are named by their
// key ID. Expiring credentials (SSO, assume-role) get a new key ID in every
// process, so they're named by account. Identity returns "" when expiring
// credentials don't report an account. It resolves credentials, which may
// call AWS, and classifies failures as mapAWSError does.
func (c *SecretsClient) Identity(ctx context.Context) (string, error) {
	if c.credentials == nil {
		return "", &errors.CredentialsError{Message: "no credential provider configured"}
	}
	creds, err := c.credentials.Retrieve(ctx)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", ctxErr
		}
		if isAccessDenied(err) {
			return "", &errors.AccessDeniedError{}
		}
		if credentialFailure(err, true) {
			return "", &errors.CredentialsError{Message: err.Error(), Underlying: err}
		}
		return "", &errors.AWSError{
			Operation:  "RetrieveCredentials",
			Message:    err.Error(),
			Hint:       "Check your network connectivity",
			Underlying: err,
		}
	}

	switch {
	case !creds.CanExpire:
		return "key=" + creds.AccessKeyID, nil
	case creds.AccountID != "":
		return "account=" + creds.AccountID, nil
	default:
		return "", nil
	}
}

// GetSecret retrieves all key-value pairs from a secret.
func (c *SecretsClient) GetSecret(ctx context.Context, secretName string) (map[string]string, error) {
	// Check cache first (unless disabled or refresh requested)
	if c.cache != nil && !c.noCache && !c.refresh {
		if cached, err := c.cache.Get(c.cacheScope, secretName); err == nil && cached != nil {
			return cached, nil
		}
	}

	// Fetch from AWS
	secrets, err := c.fetchSecret(ctx, secretName)
	if err != nil {
		return nil, err
	}

	// Store in cache
	if c.cache != nil && !c.noCache {
		_ = c.cache.Set(c.cacheScope, secretName, secrets)
	}

	return secrets, nil
}

// fetchSecret retrieves a secret from AWS and parses it into key-value pairs.
func (c *SecretsClient) fetchSecret(ctx context.Context, secretName string) (map[string]string, error) {
	result, err := c.getSecretValue(ctx, secretName)
	if err != nil {
		return nil, err
	}

	if result.SecretString == nil {
		return nil, &errors.InvalidSecretFormatError{SecretName: secretName}
	}

	// Try a JSON object first. Non-string values come back as their JSON
	// text, so one number in the object doesn't hide every other key.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*result.SecretString), &fields); err == nil && fields != nil {
		return jsonFieldsToStrings(fields), nil
	}

	// Fall back to plain text - expose as "_value" key
	return map[string]string{"_value": strings.TrimSpace(*result.SecretString)}, nil
}

// jsonFieldsToStrings turns a JSON object's values into strings. Strings are
// unquoted, null becomes empty and anything else keeps its JSON text.
func jsonFieldsToStrings(fields map[string]json.RawMessage) map[string]string {
	out := make(map[string]string, len(fields))
	for k, raw := range fields {
		var str string
		switch {
		case json.Unmarshal(raw, &str) == nil:
			out[k] = str
		case string(raw) == "null":
			out[k] = ""
		default:
			out[k] = string(raw)
		}
	}
	return out
}

// getSecretValue calls GetSecretValue with exponential backoff on retryable errors.
func (c *SecretsClient) getSecretValue(
	ctx context.Context, secretName string,
) (*secretsmanager.GetSecretValueOutput, error) {
	input := &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(secretName),
	}

	var result *secretsmanager.GetSecretValueOutput
	var err error

	for attempt := 0; attempt < maxRetries; attempt++ {
		result, err = c.client.GetSecretValue(ctx, input)
		if err == nil {
			break
		}
		if isNonRetryableError(err) {
			break
		}
		if attempt < maxRetries-1 {
			backoff := baseBackoff * time.Duration(1<<uint(attempt))
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(backoff):
			}
		}
	}

	if err != nil {
		return nil, mapAWSError(secretName, err)
	}
	return result, nil
}

// GetSecretKey retrieves a specific key from a secret.
func (c *SecretsClient) GetSecretKey(ctx context.Context, secretName, key string) (string, error) {
	secrets, err := c.GetSecret(ctx, secretName)
	if err != nil {
		return "", err
	}

	value, ok := secrets[key]
	if !ok {
		// Collect available keys for error message
		keys := make([]string, 0, len(secrets))
		for k := range secrets {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		return "", &errors.KeyNotFoundError{
			SecretName:    secretName,
			Key:           key,
			AvailableKeys: keys,
		}
	}

	return value, nil
}

// GetSecretRaw returns the secret's content verbatim. SecretString is returned
// byte-for-byte with no JSON parsing and no whitespace trimming. SecretBinary is
// returned when the secret holds binary data. Raw entries share the cache TTL
// and the noCache/refresh flags with parsed entries but live under their own key.
func (c *SecretsClient) GetSecretRaw(ctx context.Context, secretName string) ([]byte, error) {
	cacheName := rawCachePrefix + secretName

	if c.cache != nil && !c.noCache && !c.refresh {
		if data, ok := c.rawFromCache(cacheName); ok {
			return data, nil
		}
	}

	result, err := c.getSecretValue(ctx, secretName)
	if err != nil {
		return nil, err
	}

	var data []byte
	switch {
	case result.SecretString != nil:
		data = []byte(*result.SecretString)
	case len(result.SecretBinary) > 0:
		data = result.SecretBinary
	default:
		return nil, &errors.InvalidSecretFormatError{SecretName: secretName}
	}

	if c.cache != nil && !c.noCache {
		_ = c.cache.Set(c.cacheScope, cacheName, map[string]string{
			rawCacheKey: base64.StdEncoding.EncodeToString(data),
		})
	}

	return data, nil
}

// rawFromCache looks up a raw entry and decodes its base64 payload.
// It returns false on any cache miss or decode failure so the caller falls
// back to fetching from AWS.
func (c *SecretsClient) rawFromCache(cacheName string) ([]byte, bool) {
	cached, err := c.cache.Get(c.cacheScope, cacheName)
	if err != nil || cached == nil {
		return nil, false
	}
	enc, ok := cached[rawCacheKey]
	if !ok {
		return nil, false
	}
	data, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return nil, false
	}
	return data, true
}

// isNonRetryableError checks if an error should not be retried.
func isNonRetryableError(err error) bool {
	if _, ok := stderrors.AsType[*types.ResourceNotFoundException](err); ok {
		return true
	}
	if _, ok := stderrors.AsType[*types.InvalidParameterException](err); ok {
		return true
	}
	if _, ok := stderrors.AsType[*types.InvalidRequestException](err); ok {
		return true
	}

	if isAccessDenied(err) || isCredentialsError(err) {
		return true
	}

	return false
}

// credentialErrorCodes are API error codes for missing, invalid or expired
// credentials, from Secrets Manager, STS, SSO and SSO OIDC. Signing in again
// fixes each of them.
var credentialErrorCodes = map[string]bool{
	"ExpiredTokenException":       true, // STS, SSO OIDC
	"ExpiredToken":                true,
	"UnrecognizedClientException": true,
	"InvalidClientTokenId":        true,
	"InvalidIdentityToken":        true, // STS web identity
	"UnauthorizedException":       true, // SSO GetRoleCredentials: revoked or expired token
	"InvalidGrantException":       true, // SSO OIDC: refresh token expired
	"InvalidClientException":      true, // SSO OIDC: registered client expired
	"UnauthorizedClientException": true,
}

// isCredentialsError reports whether err means the caller has no usable
// credentials. The SDK resolves credentials lazily on the first request and
// wraps a failure as "get identity: ...". An expired SSO session lands there.
// So do timeouts, network failures and access denied while assuming a role.
// Those are excluded, because signing in again wouldn't fix them.
func isCredentialsError(err error) bool {
	return credentialFailure(err, strings.Contains(err.Error(), "get identity:"))
}

// credentialFailure reports whether err means the caller must sign in.
// resolving says err came from resolving credentials, where an error with
// no API code (a missing SSO token file, no provider at all) means that too.
func credentialFailure(err error, resolving bool) bool {
	if isContextError(err) || isNetworkError(err) || isAccessDenied(err) {
		return false
	}
	if apiErr, ok := stderrors.AsType[smithy.APIError](err); ok {
		return credentialErrorCodes[apiErr.ErrorCode()]
	}
	return resolving
}

// isContextError reports whether err came from a canceled or expired context.
func isContextError(err error) bool {
	return stderrors.Is(err, context.Canceled) || stderrors.Is(err, context.DeadlineExceeded)
}

// isNetworkError reports whether err is a failure to reach AWS at all.
// It doesn't match net.Error, because syscall.Errno satisfies that too and
// a missing SSO token file would look like a network failure.
func isNetworkError(err error) bool {
	if _, ok := stderrors.AsType[*smithyhttp.RequestSendError](err); ok {
		return true
	}
	if _, ok := stderrors.AsType[*net.OpError](err); ok {
		return true
	}
	_, ok := stderrors.AsType[*net.DNSError](err)
	return ok
}

// isAccessDenied checks if an error is an access denied error.
func isAccessDenied(err error) bool {
	if apiErr, ok := stderrors.AsType[smithy.APIError](err); ok {
		code := apiErr.ErrorCode()
		return code == "AccessDeniedException" ||
			code == "UnauthorizedAccess" ||
			strings.Contains(code, "AccessDenied")
	}
	return false
}

// Region returns the region the client talks to. It is empty only when no
// region was configured anywhere.
func (c *SecretsClient) Region() string {
	return c.resolvedRegion
}

// Name returns the backend name.
func (c *SecretsClient) Name() string {
	return "aws"
}

// mapAWSError converts AWS errors to user-friendly error types.
func mapAWSError(secretName string, err error) error {
	if _, ok := stderrors.AsType[*types.ResourceNotFoundException](err); ok {
		return &errors.SecretNotFoundError{SecretName: secretName}
	}

	if isAccessDenied(err) {
		return &errors.AccessDeniedError{SecretName: secretName}
	}

	if isCredentialsError(err) {
		return &errors.CredentialsError{Message: err.Error(), Underlying: err}
	}

	// Generic AWS error
	return &errors.AWSError{
		SecretName: secretName,
		Operation:  "GetSecretValue",
		Message:    err.Error(),
		Hint:       "Check your AWS credentials and network connectivity",
		Underlying: err,
	}
}
