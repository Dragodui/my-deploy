package authsvc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"

	"github.com/dragodui/my-deploy/internal/shared/http/middleware"
	"github.com/dragodui/my-deploy/internal/shared/models"
)

type AuthServicer interface {
	SignUp(ctx context.Context, email, name, password string) (string, string, error)
	SignIn(ctx context.Context, email, password string) (string, string, error)
	Me(ctx context.Context, userID string) (*models.User, error)
}

// writeError maps service errors to HTTP responses without leaking internals.
func writeError(w http.ResponseWriter, op string, err error) {
	var vErr *ValidationError
	switch {
	case errors.As(err, &vErr):
		http.Error(w, vErr.Msg, http.StatusBadRequest)
	case errors.Is(err, ErrUserExists):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrInvalidCredentials):
		http.Error(w, err.Error(), http.StatusUnauthorized)
	case errors.Is(err, ErrUserNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		log.Printf("[ERROR] auth.%s: %v", op, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

type AuthHandler struct {
	svc AuthServicer
}

func NewAuthHandler(svc AuthServicer) *AuthHandler {
	return &AuthHandler{
		svc: svc,
	}
}

func (h *AuthHandler) SignUp(w http.ResponseWriter, r *http.Request) {
	type signUpReq struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}

	var req signUpReq

	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	token, name, err := h.svc.SignUp(
		r.Context(),
		req.Email,
		req.Name,
		req.Password,
	)

	if err != nil {
		writeError(w, "SignUp", err)
		return
	}

	type response struct {
		Token string `json:"token"`
		Name  string `json:"name"`
	}

	w.Header().Set("Content-Type", "application/json")

	json.NewEncoder(w).Encode(response{
		Token: token,
		Name:  name,
	})
}

func (h *AuthHandler) Me(w http.ResponseWriter, r *http.Request) {
	userID, ok := middleware.UserIDFromContext(r.Context())
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	user, err := h.svc.Me(r.Context(), userID)
	if err != nil {
		writeError(w, "Me", err)
		return
	}

	type response struct {
		ID    string `json:"id"`
		Name  string `json:"name"`
		Email string `json:"email"`
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(response{
		ID:    user.ID,
		Name:  user.Name,
		Email: user.Email,
	})
}

func (h *AuthHandler) SignIn(w http.ResponseWriter, r *http.Request) {
	type signInReq struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}

	var req signInReq

	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return
	}

	token, name, err := h.svc.SignIn(
		r.Context(),
		req.Email,
		req.Password,
	)

	if err != nil {
		writeError(w, "SignIn", err)
		return
	}

	type response struct {
		Token string `json:"token"`
		Name  string `json:"name"`
	}

	w.Header().Set("Content-Type", "application/json")

	json.NewEncoder(w).Encode(response{
		Token: token,
		Name:  name,
	})
}
