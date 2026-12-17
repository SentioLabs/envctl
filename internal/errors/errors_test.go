//nolint:testpackage // Testing internal error types requires same package
package errors

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Fixture values shared by the error type tests.
const (
	testSecretName  = "my-secret"
	testOperation   = "GetSecretValue"
	testEmptySecret = "empty-secret"
	testAnyKey      = "ANY_KEY"
)

func TestConfigError_Error(t *testing.T) {
	tests := []struct {
		name string
		err  ConfigError
		want string
	}{
		{
			name: "with line number",
			err:  ConfigError{Path: "/path/to/.envctl.yaml", Line: 10, Message: "invalid syntax"},
			want: "/path/to/.envctl.yaml:10: invalid syntax",
		},
		{
			name: "without line number",
			err:  ConfigError{Path: "/path/to/.envctl.yaml", Line: 0, Message: "missing required field"},
			want: "/path/to/.envctl.yaml: missing required field",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.err.Error())
		})
	}
}

func TestConfigNotFoundError_Error(t *testing.T) {
	err := ConfigNotFoundError{SearchPath: "/home/user/project"}
	assert.Contains(t, err.Error(), "/home/user/project")
	assert.Contains(t, err.Error(), "config file not found")
	assert.Contains(t, err.Error(), "envctl init")
}

func TestAWSError_Error(t *testing.T) {
	tests := []struct {
		name string
		err  AWSError
		want string
	}{
		{
			name: "without hint",
			err: AWSError{
				SecretName: testSecretName,
				Operation:  testOperation,
				Message:    "access denied",
			},
			want: `AWS GetSecretValue failed for "my-secret": access denied`,
		},
		{
			name: "with hint",
			err: AWSError{
				SecretName: testSecretName,
				Operation:  testOperation,
				Message:    "access denied",
				Hint:       "Check your IAM permissions",
			},
			want: "AWS GetSecretValue failed for \"my-secret\": access denied\n  Hint: Check your IAM permissions",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, tt.err.Error())
		})
	}
}

func TestAWSError_Unwrap(t *testing.T) {
	underlying := errors.New("underlying error")
	err := &AWSError{
		SecretName: "test",
		Operation:  testOperation,
		Message:    "failed",
		Underlying: underlying,
	}

	assert.Equal(t, underlying, err.Unwrap())
	assert.ErrorIs(t, err, underlying)
}

func TestSecretNotFoundError_Error(t *testing.T) {
	err := SecretNotFoundError{SecretName: "my-app/prod"}
	assert.Contains(t, err.Error(), "my-app/prod")
	assert.Contains(t, err.Error(), "not found")
}

func TestAccessDeniedError_Error(t *testing.T) {
	err := AccessDeniedError{SecretName: "my-app/prod"}
	assert.Contains(t, err.Error(), "my-app/prod")
	assert.Contains(t, err.Error(), "access denied")
	assert.Contains(t, err.Error(), "IAM permissions")
}

func TestInvalidSecretFormatError_Error(t *testing.T) {
	err := InvalidSecretFormatError{SecretName: "my-binary-secret"}
	assert.Contains(t, err.Error(), "my-binary-secret")
	assert.Contains(t, err.Error(), "binary")
	assert.Contains(t, err.Error(), "not supported")
}

func TestKeyNotFoundError_Error(t *testing.T) {
	tests := []struct {
		name string
		err  KeyNotFoundError
		want []string // substrings to check
	}{
		{
			name: "with available keys",
			err: KeyNotFoundError{
				SecretName:    testSecretName,
				Key:           "DB_PASSWORD",
				AvailableKeys: []string{"DB_HOST", "DB_USER", "DB_NAME"},
			},
			want: []string{"DB_PASSWORD", testSecretName, "DB_HOST", "DB_USER", "DB_NAME"},
		},
		{
			name: "no available keys",
			err: KeyNotFoundError{
				SecretName:    testEmptySecret,
				Key:           testAnyKey,
				AvailableKeys: nil,
			},
			want: []string{testAnyKey, testEmptySecret, "(none)"},
		},
		{
			name: "empty available keys",
			err: KeyNotFoundError{
				SecretName:    testEmptySecret,
				Key:           testAnyKey,
				AvailableKeys: []string{},
			},
			want: []string{testAnyKey, testEmptySecret, "(none)"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			errMsg := tt.err.Error()
			for _, substr := range tt.want {
				assert.Contains(t, errMsg, substr)
			}
		})
	}
}

func TestCredentialsError_Error(t *testing.T) {
	err := CredentialsError{Message: "no valid credential sources found"}
	assert.Contains(t, err.Error(), "no valid credential sources found")
	assert.Contains(t, err.Error(), "aws configure")
	assert.Contains(t, err.Error(), "aws sso login")
}

func TestSecretRefError_Error(t *testing.T) {
	err := SecretRefError{
		Ref:     "invalid#ref#format",
		Message: "too many # characters",
	}
	assert.Contains(t, err.Error(), "invalid#ref#format")
	assert.Contains(t, err.Error(), "too many # characters")
}

func TestIncludeAllRequiredError_Error(t *testing.T) {
	err := IncludeAllRequiredError{Secret: "shared/common"}
	assert.Contains(t, err.Error(), "shared/common")
	assert.Contains(t, err.Error(), "key")
	assert.Contains(t, err.Error(), "include_all")
}

func TestFileSinkKeyRequiredError(t *testing.T) {
	err := &FileSinkKeyRequiredError{Secret: "op://vault/item", Backend: "1password"}
	msg := err.Error()
	if !strings.Contains(msg, "op://vault/item") || !strings.Contains(msg, "set 'key:'") {
		t.Fatalf("unexpected message: %s", msg)
	}
}

func TestCredentialsError_OnePassword(t *testing.T) {
	err := CredentialsError{Backend: BackendOnePassword, Message: "run 'op signin'"}
	assert.Equal(t, "1Password sign-in required: run 'op signin'", err.Error())
	assert.NotContains(t, err.Error(), "AWS")
}

func TestBackendUnavailableError_Error(t *testing.T) {
	err := BackendUnavailableError{Backend: "1password", Message: "op not found"}
	assert.Equal(t, "1password backend unavailable: op not found", err.Error())
}

func TestSecretNotFoundError_OnePassword(t *testing.T) {
	err := SecretNotFoundError{Backend: BackendOnePassword, SecretName: "Dev/app"}
	assert.Contains(t, err.Error(), "1Password item \"Dev/app\" not found")
	assert.NotContains(t, err.Error(), "AWS")
}
