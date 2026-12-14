package domain

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const TimestampLayout = time.RFC3339

var (
	idValuePattern      = regexp.MustCompile(`^[a-z0-9]{16,32}$`)
	timestampPattern    = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)
	httpURLPattern      = regexp.MustCompile(`^http://127\.0\.0\.1:\d{2,5}$`)
	hex40Pattern        = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hex64Pattern        = regexp.MustCompile(`^[0-9a-f]{64}$`)
	reasoningPattern    = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
	filenamePattern     = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	mediaTypePattern    = regexp.MustCompile(`^[a-z0-9.+-]+/[a-z0-9.+-]+$`)
	noncePattern        = regexp.MustCompile(`^nonce_[A-Za-z0-9._:-]{16,128}$`)
	projectSlugPattern  = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$`)
	absolutePathPattern = regexp.MustCompile(`^(?:/|[A-Za-z]:[\\/]).+`)
)

type ValidationError struct {
	Field   string
	Code    string
	Message string
}

func (e ValidationError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("%s: %s", e.Field, e.Code)
	}
	return fmt.Sprintf("%s: %s (%s)", e.Field, e.Code, e.Message)
}

func ValidateSchemaVersion(field, actual, expected string) error {
	if actual == expected {
		return nil
	}
	return ValidationError{Field: field, Code: "unsupported_schema_version", Message: fmt.Sprintf("got %q want %q", actual, expected)}
}

func ValidatePrefixedID(field, value, prefix string) error {
	if !strings.HasPrefix(value, prefix+"_") {
		return ValidationError{Field: field, Code: "invalid_identifier", Message: fmt.Sprintf("missing prefix %q", prefix+"_")}
	}
	if !idValuePattern.MatchString(strings.TrimPrefix(value, prefix+"_")) {
		return ValidationError{Field: field, Code: "invalid_identifier", Message: value}
	}
	return nil
}

func ValidateTimestamp(field, value string) error {
	if !timestampPattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_timestamp", Message: value}
	}
	if _, err := time.Parse(TimestampLayout, value); err != nil {
		return ValidationError{Field: field, Code: "invalid_timestamp", Message: err.Error()}
	}
	return nil
}

func ValidateOptionalTimestamp(field string, value *string) error {
	if value == nil {
		return nil
	}
	return ValidateTimestamp(field, *value)
}

func ValidateEpoch(field string, value int) error {
	if value <= 0 {
		return ValidationError{Field: field, Code: "invalid_value", Message: "must be positive"}
	}
	return nil
}

func ValidatePositiveInt(field string, value int) error {
	if value <= 0 {
		return ValidationError{Field: field, Code: "invalid_value", Message: "must be positive"}
	}
	return nil
}

func ValidateNonNegativeInt64(field string, value int64) error {
	if value < 0 {
		return ValidationError{Field: field, Code: "invalid_value", Message: "must be non-negative"}
	}
	return nil
}

func ValidateHex40(field, value string) error {
	if !hex40Pattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_hash", Message: value}
	}
	return nil
}

func ValidateHex64(field, value string) error {
	if !hex64Pattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_hash", Message: value}
	}
	return nil
}

func ValidateOptionalHex64(field string, value *string) error {
	if value == nil {
		return nil
	}
	return ValidateHex64(field, *value)
}

func ValidateOptionalHex40(field string, value *string) error {
	if value == nil {
		return nil
	}
	return ValidateHex40(field, *value)
}

func ValidateReasoningLevel(field string, value *string) error {
	if value == nil {
		return nil
	}
	switch *value {
	case "minimal", "standard", "deep":
		return nil
	default:
		return ValidationError{Field: field, Code: "invalid_enum", Message: *value}
	}
}

func ValidateProjectID(field, value string) error {
	if !projectSlugPattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_identifier", Message: value}
	}
	return nil
}

func ValidateLoopbackURL(field, value string) error {
	if !httpURLPattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_value", Message: value}
	}
	return nil
}

func ValidateAbsolutePath(field, value string) error {
	if !absolutePathPattern.MatchString(value) || strings.ContainsRune(value, '\x00') {
		return ValidationError{Field: field, Code: "invalid_value", Message: value}
	}
	normalized := strings.ReplaceAll(value, `\`, "/")
	if strings.HasSuffix(normalized, "/") || hasDotOrEmptyPathSegment(normalized) {
		return ValidationError{Field: field, Code: "invalid_value", Message: "path must be lexically canonical"}
	}
	return nil
}

func ValidateRelativePath(field, value string) error {
	if value == "" || len(value) > 4096 || strings.HasPrefix(value, "/") || strings.Contains(value, `\`) || strings.ContainsRune(value, '\x00') {
		return ValidationError{Field: field, Code: "path_not_allowed", Message: value}
	}
	segments := strings.Split(value, "/")
	for _, segment := range segments {
		if segment == "" || isForbiddenPathSegment(segment) {
			return ValidationError{Field: field, Code: "path_not_allowed", Message: value}
		}
	}
	return nil
}

// CheckoutPathPolicy screens repository-relative paths for source and Git.
type CheckoutPathPolicy struct {
	forbiddenSegments map[string]bool
	forbiddenPrefixes []string
}

const CheckoutEditPrefix = ".derby-edit-"

func NewCheckoutPathPolicy(forbiddenSegments, forbiddenPrefixes []string) CheckoutPathPolicy {
	segments := make(map[string]bool, len(forbiddenSegments))
	for _, segment := range forbiddenSegments {
		segments[segment] = true
	}
	return CheckoutPathPolicy{segments, slices.Clone(forbiddenPrefixes)}
}

func (p CheckoutPathPolicy) Allows(value string) bool {
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.ContainsRune(value, '\\') {
		return false
	}
	for segment := range strings.SplitSeq(value, "/") {
		if segment == "" || segment == "." || segment == ".." || strings.HasPrefix(segment, CheckoutEditPrefix) || p.forbiddenSegments[segment] {
			return false
		}
		for _, prefix := range p.forbiddenPrefixes {
			if strings.HasPrefix(segment, prefix) {
				return false
			}
		}
	}
	return true
}

func hasDotOrEmptyPathSegment(value string) bool {
	trimmed := strings.TrimPrefix(value, "/")
	if len(trimmed) >= 3 && trimmed[1] == ':' && trimmed[2] == '/' {
		trimmed = trimmed[3:]
	}
	for _, segment := range strings.Split(trimmed, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return true
		}
	}
	return false
}

func isForbiddenPathSegment(segment string) bool {
	switch segment {
	case ".", "..", ".git", "node_modules", "dist", "build", "vendor", "Pods", "DerivedData", ".build", ".gradle", ".ssh", ".aws", ".env", ".npmrc", ".pypirc", ".netrc":
		return true
	default:
		return strings.HasPrefix(segment, ".env.")
	}
}

func ValidateNonce(field, value string) error {
	if !noncePattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_identifier", Message: value}
	}
	return nil
}

func ValidateFilename(field, value string) error {
	if !filenamePattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_value", Message: value}
	}
	return nil
}

func ValidateMediaType(field, value string) error {
	if !mediaTypePattern.MatchString(value) {
		return ValidationError{Field: field, Code: "invalid_value", Message: value}
	}
	return nil
}

func ValidatePermissionMode(field, value string) error {
	switch value {
	case "read_only", "approval_required":
		return nil
	default:
		return ValidationError{Field: field, Code: "invalid_enum", Message: value}
	}
}

func ValidateOperation(field, value string) error {
	if !reasoningPattern.MatchString(strings.ReplaceAll(value, ".", "-")) {
		return ValidationError{Field: field, Code: "invalid_value", Message: value}
	}
	return nil
}

func FirstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
