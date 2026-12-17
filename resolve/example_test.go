package resolve_test

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/sentiolabs/envctl/resolve"
)

// Reading one key of a JSON secret, with no cache.
func ExampleSecret() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dbURL, err := resolve.Secret(ctx, resolve.Ref{
		Backend: resolve.AWS,
		Secret:  "myapp/prod",
		Key:     "DATABASE_URL",
	}, resolve.Options{
		AWS:     resolve.AWSOptions{Region: "us-east-1", Profile: "prod"},
		NoCache: true,
	})
	switch {
	case errors.Is(err, resolve.ErrNotSignedIn):
		log.Println("run: aws sso login --profile prod")
	case err != nil:
		log.Println(err)
	default:
		_ = dbURL
	}
}

// Reading a 1Password field, cached for five minutes. Caching 1Password
// values is opt-in and needs a known account.
func ExampleSecret_onePassword() {
	apiKey, err := resolve.Secret(context.Background(), resolve.Ref{
		Backend: resolve.OnePassword,
		Secret:  "op://Development/My App Dev/api_key",
	}, resolve.Options{
		OnePassword: resolve.OnePasswordOptions{Account: "my-team", Cache: true},
		CacheTTL:    5 * time.Minute,
	})
	if err != nil {
		log.Println(err)
		return
	}
	_ = apiKey
}
