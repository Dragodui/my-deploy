package authsvc

import (
	"fmt"
	"net/mail"
	"strings"

	"context"
	"database/sql"
	"errors"
	"github.com/lib/pq"

	"github.com/dragodui/my-deploy/internal/shared/auth"
	"github.com/dragodui/my-deploy/internal/shared/models"
)

type UserRepo interface {
	GetByEmail(ctx context.Context, email string) (*models.User, error)
	GetByID(ctx context.Context, id string) (*models.User, error)
	Create(ctx context.Context, email, name, password string) (*models.User, error)
}

var (
	ErrUserExists         = errors.New("user already exists")
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrUserNotFound       = errors.New("user not found")
)

// ValidationError is a bad request with a message for the user.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

const (
	minPasswordLen = 8
	maxPasswordLen = 72 // bcrypt limit
)

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

func validateSignUp(email, name, password string) error {
	if addr, err := mail.ParseAddress(email); err != nil || addr.Address != email || len(email) > 254 {
		return &ValidationError{"invalid email address"}
	}
	if len(name) > 100 {
		return &ValidationError{"name must be at most 100 characters"}
	}
	if len(password) < minPasswordLen || len(password) > maxPasswordLen {
		return &ValidationError{fmt.Sprintf("password must be %d-%d characters", minPasswordLen, maxPasswordLen)}
	}
	return nil
}

type AuthService struct {
	userRepo  UserRepo
	jwtSecret string
}

func NewAuthService(userRepo UserRepo, jwtSecret string) *AuthService {
	return &AuthService{userRepo, jwtSecret}
}

func (svc *AuthService) SignUp(ctx context.Context, email, name, password string) (string, string, error) {
	email = normalizeEmail(email)
	name = strings.TrimSpace(name)
	if err := validateSignUp(email, name, password); err != nil {
		return "", "", err
	}

	exists, err := svc.userRepo.GetByEmail(ctx, email)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", "", err
	}
	if exists != nil {
		return "", "", ErrUserExists
	}

	user, err := svc.userRepo.Create(ctx, email, name, password)
	if err != nil {
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23505" { // unique_violation (concurrent sign-up)
			return "", "", ErrUserExists
		}
		return "", "", err
	}

	token, err := auth.GenerateToken(user.ID, svc.jwtSecret)
	if err != nil {
		return "", "", err
	}

	return token, user.Name, nil
}

func (svc *AuthService) Me(ctx context.Context, userID string) (*models.User, error) {
	user, err := svc.userRepo.GetByID(ctx, userID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUserNotFound
	}
	return user, err
}

func (svc *AuthService) SignIn(ctx context.Context, email, password string) (string, string, error) {
	email = normalizeEmail(email)
	if email == "" || password == "" {
		return "", "", &ValidationError{"email and password are required"}
	}

	user, err := svc.userRepo.GetByEmail(ctx, email)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && user == nil) {
		return "", "", ErrInvalidCredentials
	}
	if err != nil {
		return "", "", err
	}

	if !auth.CheckPassword(password, user.Password) {
		return "", "", ErrInvalidCredentials
	}

	token, err := auth.GenerateToken(user.ID, svc.jwtSecret)
	if err != nil {
		return "", "", err
	}

	return token, user.Name, nil
}
