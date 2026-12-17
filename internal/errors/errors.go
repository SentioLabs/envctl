// Package errors provides custom error types for envctl.
//
//nolint:revive // Package name "errors" is intentional; imported as "envctlerrors" where needed
package errors

import (
	"fmt"
	"strings"
)

// ConfigError represents an error in the configuration file.
type ConfigError struct {
	Path    string
	Line    int
	Message string
}

func (e *ConfigError) Error() string {
	if e.Line > 0 {
		return fmt.Sprintf("%s:%d: %s", e.Path, e.Line, e.Message)
	}
	return fmt.Sprintf("%s: %s", e.Path, e.Message)
}

// ConfigNotFoundError is returned when no config file is found.
type ConfigNotFoundError struct {
	SearchPath string
}

func (e *ConfigNotFoundError) Error() string {
	return fmt.Sprintf("config file not found (searched from %s) - run 'envctl init' to create one", e.SearchPath)
}

// AWSError represents an AWS-related error with helpful context.
type AWSError struct {
	SecretName string
	Operation  string
	Message    string
	Hint       string
	Underlying error
}

func (e *AWSError) Error() string {
	var sb strings.Builder
	if e.SecretName == "" {
		fmt.Fprintf(&sb, "AWS %s failed: %s", e.Operation, e.Message)
	} else {
		fmt.Fprintf(&sb, "AWS %s failed for %q: %s", e.Operation, e.SecretName, e.Message)
	}
	if e.Hint != "" {
		sb.WriteString("\n  Hint: ")
		sb.WriteString(e.Hint)
	}
	return sb.String()
}

func (e *AWSError) Unwrap() error {
	return e.Underlying
}

// SecretNotFoundError is returned when a secret doesn't exist.
// Backend is empty for AWS and BackendOnePassword for 1Password.
type SecretNotFoundError struct {
	Backend    string
	SecretName string
}

func (e *SecretNotFoundError) Error() string {
	if e.Backend == BackendOnePassword {
		return fmt.Sprintf("1Password item %q not found - check the vault and item name", e.SecretName)
	}
	return fmt.Sprintf("secret %q not found - check the secret name in AWS console", e.SecretName)
}

// AccessDeniedError is returned when access to a secret is denied.
type AccessDeniedError struct {
	SecretName string
}

func (e *AccessDeniedError) Error() string {
	if e.SecretName == "" {
		return "access denied while resolving AWS credentials - check the role's trust policy and your IAM permissions"
	}
	return fmt.Sprintf("access denied to %q - check your IAM permissions", e.SecretName)
}

// InvalidSecretFormatError is returned when a secret has an unsupported format.
type InvalidSecretFormatError struct {
	SecretName string
}

func (e *InvalidSecretFormatError) Error() string {
	return fmt.Sprintf("secret %q has no string value (binary secrets are not supported)", e.SecretName)
}

// KeyNotFoundError is returned when a key doesn't exist in a secret.
type KeyNotFoundError struct {
	SecretName    string
	Key           string
	AvailableKeys []string
}

func (e *KeyNotFoundError) Error() string {
	available := strings.Join(e.AvailableKeys, ", ")
	if available == "" {
		available = "(none)"
	}
	return fmt.Sprintf("key %q not found in secret %q - available keys: %s", e.Key, e.SecretName, available)
}

// BackendOnePassword names the 1Password backend in error values.
const BackendOnePassword = "1password"

// CredentialsError is returned when backend credentials are missing, invalid
// or expired. Backend is empty for AWS and BackendOnePassword for 1Password.
type CredentialsError struct {
	Backend    string
	Message    string
	Underlying error
}

func (e *CredentialsError) Unwrap() error {
	return e.Underlying
}

func (e *CredentialsError) Error() string {
	if e.Backend == BackendOnePassword {
		return "1Password sign-in required: " + e.Message
	}
	return fmt.Sprintf(
		"AWS credentials not found: %s\n  Run 'aws configure' or 'aws sso login' to set up credentials",
		e.Message,
	)
}

// BackendUnavailableError is returned when a backend's tooling is missing,
// such as the 1Password CLI not being on PATH.
type BackendUnavailableError struct {
	Backend string
	Message string
}

func (e *BackendUnavailableError) Error() string {
	return fmt.Sprintf("%s backend unavailable: %s", e.Backend, e.Message)
}

// SecretRefError is returned when a secret reference is invalid.
type SecretRefError struct {
	Ref     string
	Message string
}

func (e *SecretRefError) Error() string {
	return fmt.Sprintf("invalid secret reference %q: %s", e.Ref, e.Message)
}

// IncludeAllRequiredError is returned when an include entry doesn't specify a key
// and include_all is not enabled.
type IncludeAllRequiredError struct {
	Secret string
}

func (e *IncludeAllRequiredError) Error() string {
	return fmt.Sprintf("include entry for %q must specify 'key' (or set include_all: true to include all keys)", e.Secret)
}

// FileSinkKeyRequiredError is returned when a file sink has no key: and the
// backend cannot return raw content.
type FileSinkKeyRequiredError struct {
	Secret  string
	Backend string
}

func (e *FileSinkKeyRequiredError) Error() string {
	return fmt.Sprintf(
		"file sink for %q: backend %s cannot return raw content; set 'key:' to choose a field",
		e.Secret, e.Backend,
	)
}
