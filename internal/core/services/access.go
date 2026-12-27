package services

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/spartaskai/gozcutelemetri/internal/core/domain"
	"github.com/spartaskai/gozcutelemetri/internal/core/ports"
)

const (
	keyPrefix      = "gzt"
	keyIDBytes     = 8
	secretBytes    = 32
	SessionLength  = 12 * time.Hour
	MinPassword    = 12
	maxPassword    = 256 // characters; bounds the work of a sign-in attempt
	argonTime      = 2
	argonMemoryKiB = 19 * 1024
	argonThreads   = 1
	argonSaltBytes = 16
	argonKeyBytes  = 32
	passwordScheme = "argon2id"
)

// Access creates and checks agent keys, the panel password and panel sessions.
type Access struct {
	Agents ports.AgentStore
	Store  ports.AccessStore
	Now    func() time.Time
	// hashing limits password checks to one at a time, because each one needs 19 MiB.
	hashing chan struct{}
}

func NewAccess(agents ports.AgentStore, store ports.AccessStore, now func() time.Time) *Access {
	return &Access{Agents: agents, Store: store, Now: now, hashing: make(chan struct{}, 1)}
}

// AddAgent registers a server and returns its key. The key cannot be shown again.
func (s *Access) AddAgent(ctx context.Context, name string) (string, error) {
	if name == "" || len(name) > domain.MaxNameLength || strings.TrimSpace(name) != name {
		return "", fmt.Errorf("%w: a server name has 1 to %d characters", domain.ErrInvalid, domain.MaxNameLength)
	}
	text, key, err := newKey()
	if err != nil {
		return "", err
	}
	if err := s.Agents.CreateAgent(ctx, name, key, s.Now().UTC()); err != nil {
		return "", fmt.Errorf("add server %s: %w", name, err)
	}
	return text, nil
}

// ReplaceKey gives an existing server a new key; the old one stops working at once.
func (s *Access) ReplaceKey(ctx context.Context, name string) (string, error) {
	text, key, err := newKey()
	if err != nil {
		return "", err
	}
	if err := s.Agents.ReplaceAgentKey(ctx, name, key); err != nil {
		return "", fmt.Errorf("replace key of %s: %w", name, err)
	}
	return text, nil
}

func newKey() (string, ports.AgentKey, error) {
	random := make([]byte, keyIDBytes+secretBytes)
	if _, err := rand.Read(random); err != nil {
		return "", ports.AgentKey{}, fmt.Errorf("create key: %w", err)
	}
	id, secret := hex.EncodeToString(random[:keyIDBytes]), hex.EncodeToString(random[keyIDBytes:])
	hash := sha256.Sum256([]byte(secret))
	return strings.Join([]string{keyPrefix, id, secret}, "_"), ports.AgentKey{ID: id, Hash: hash[:]}, nil
}

// AuthenticateAgent returns the agent a key belongs to, or domain.ErrUnauthorized.
func (s *Access) AuthenticateAgent(ctx context.Context, key string) (int64, error) {
	parts := strings.Split(key, "_")
	if len(parts) != 3 || parts[0] != keyPrefix {
		return 0, domain.ErrUnauthorized
	}
	agentID, want, err := s.Agents.AgentByKey(ctx, parts[1])
	if errors.Is(err, domain.ErrNotFound) {
		return 0, domain.ErrUnauthorized
	}
	if err != nil {
		return 0, fmt.Errorf("find agent key: %w", err)
	}
	got := sha256.Sum256([]byte(parts[2]))
	if subtle.ConstantTimeCompare(got[:], want) != 1 {
		return 0, domain.ErrUnauthorized
	}
	return agentID, nil
}

// SetPassword replaces the panel password and signs everyone out.
func (s *Access) SetPassword(ctx context.Context, password string) error {
	if n := utf8.RuneCountInString(password); n < MinPassword || n > maxPassword {
		return fmt.Errorf("%w: the password must have %d to %d characters", domain.ErrInvalid, MinPassword, maxPassword)
	}
	salt := make([]byte, argonSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("create salt: %w", err)
	}
	hash := strings.Join([]string{passwordScheme, encode(salt), encode(derive(password, salt))}, "$")
	if err := s.Store.SetPasswordHash(ctx, hash); err != nil {
		return fmt.Errorf("save password: %w", err)
	}
	return nil
}

// SignIn returns a session token, domain.ErrUnauthorized for a wrong password, or domain.ErrNotFound
// when no password was set yet.
func (s *Access) SignIn(ctx context.Context, password string) (string, error) {
	if utf8.RuneCountInString(password) > maxPassword {
		return "", domain.ErrUnauthorized
	}
	stored, err := s.Store.PasswordHash(ctx)
	if err != nil {
		return "", fmt.Errorf("read password: %w", err)
	}
	ok, err := s.checkPassword(ctx, password, stored)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", domain.ErrUnauthorized
	}
	token := make([]byte, secretBytes)
	if _, err := rand.Read(token); err != nil {
		return "", fmt.Errorf("create session: %w", err)
	}
	text := hex.EncodeToString(token)
	if err := s.Store.CreateSession(ctx, sessionHash(text), s.Now().Add(SessionLength)); err != nil {
		return "", fmt.Errorf("save session: %w", err)
	}
	return text, nil
}

func (s *Access) checkPassword(ctx context.Context, password, stored string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 3 || parts[0] != passwordScheme {
		return false, errors.New("stored password has an unknown form")
	}
	salt, saltErr := base64.RawStdEncoding.DecodeString(parts[1])
	want, wantErr := base64.RawStdEncoding.DecodeString(parts[2])
	if err := errors.Join(saltErr, wantErr); err != nil {
		return false, fmt.Errorf("read stored password: %w", err)
	}
	select {
	case s.hashing <- struct{}{}:
		defer func() { <-s.hashing }()
	case <-ctx.Done():
		return false, ctx.Err()
	}
	return subtle.ConstantTimeCompare(derive(password, salt), want) == 1, nil
}

// SignedIn reports whether a session token is valid.
func (s *Access) SignedIn(ctx context.Context, token string) (bool, error) {
	if token == "" {
		return false, nil
	}
	ok, err := s.Store.SessionValid(ctx, sessionHash(token), s.Now())
	if err != nil {
		return false, fmt.Errorf("check session: %w", err)
	}
	return ok, nil
}

func (s *Access) SignOut(ctx context.Context, token string) error {
	if err := s.Store.DeleteSession(ctx, sessionHash(token)); err != nil {
		return fmt.Errorf("end session: %w", err)
	}
	return nil
}

func derive(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, argonTime, argonMemoryKiB, argonThreads, argonKeyBytes)
}

func encode(b []byte) string { return base64.RawStdEncoding.EncodeToString(b) }

func sessionHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}
