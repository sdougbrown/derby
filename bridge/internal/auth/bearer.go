package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

var bearerTokenPattern = regexp.MustCompile(`^[A-Za-z0-9._~+/-]+=*$`)

var (
	ErrMissingAuthorization = errors.New("missing authorization header")
	ErrMalformedBearer      = errors.New("malformed bearer authorization")
	ErrInvalidBearerToken   = errors.New("invalid bearer token")
)

type UnauthorizedHandler func(http.ResponseWriter, *http.Request, error)

type Bearer struct {
	digest [32]byte
}

func NewBearer(expected string) (*Bearer, error) {
	if strings.TrimSpace(expected) == "" {
		return nil, fmt.Errorf("expected bearer token is required")
	}
	if expected != strings.TrimSpace(expected) || !bearerTokenPattern.MatchString(expected) {
		return nil, fmt.Errorf("expected bearer token is malformed")
	}
	return &Bearer{digest: sha256.Sum256([]byte(expected))}, nil
}

func NewBearerWithMinimumBits(expected string, minimumBits int) (*Bearer, error) {
	if minimumBits <= 0 {
		return nil, fmt.Errorf("minimum bearer token bits must be positive")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(expected)
	if err != nil || base64.RawURLEncoding.EncodeToString(decoded) != expected {
		return nil, fmt.Errorf("expected bearer token must use canonical unpadded base64url")
	}
	if len(decoded)*8 < minimumBits {
		return nil, fmt.Errorf("expected bearer token does not meet the %d-bit minimum", minimumBits)
	}
	return NewBearer(expected)
}

// NewBearerFromSHA256 initializes the verifier from a durable lowercase SHA-256
// digest. It permits service-manager restarts without persisting the plaintext
// owner token.
func NewBearerFromSHA256(encoded string) (*Bearer, error) {
	if len(encoded) != sha256.Size*2 || encoded != strings.ToLower(encoded) {
		return nil, fmt.Errorf("expected bearer digest must be lowercase SHA-256")
	}
	decoded, err := hex.DecodeString(encoded)
	if err != nil || len(decoded) != sha256.Size {
		return nil, fmt.Errorf("expected bearer digest must be lowercase SHA-256")
	}
	var digest [sha256.Size]byte
	copy(digest[:], decoded)
	return &Bearer{digest: digest}, nil
}

func (b *Bearer) Check(header string) error {
	if b == nil {
		return fmt.Errorf("bearer validator is required")
	}
	if strings.TrimSpace(header) == "" {
		return ErrMissingAuthorization
	}
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || !bearerTokenPattern.MatchString(token) {
		return ErrMalformedBearer
	}
	if !b.match(token) {
		return ErrInvalidBearerToken
	}
	return nil
}

func (b *Bearer) Middleware(onUnauthorized UnauthorizedHandler) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := b.Check(r.Header.Get("Authorization")); err != nil {
				if onUnauthorized != nil {
					onUnauthorized(w, r, err)
					return
				}
				http.Error(w, http.StatusText(http.StatusUnauthorized), http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (b *Bearer) match(provided string) bool {
	providedDigest := sha256.Sum256([]byte(provided))
	return subtle.ConstantTimeCompare(b.digest[:], providedDigest[:]) == 1
}
