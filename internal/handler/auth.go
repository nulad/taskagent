package handler

import (
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/nulad/taskagent/internal/middleware"
	"github.com/nulad/taskagent/internal/store"
)

type AuthHandler struct {
	store  *store.Store
	logger *slog.Logger
}

func NewAuthHandler(store *store.Store, logger *slog.Logger) *AuthHandler {
	return &AuthHandler{store: store, logger: logger}
}

func RegisterAuthRoutes(mux *http.ServeMux, handler *AuthHandler) {
	mux.HandleFunc("POST /auth/keys", serverAdmin(handler.handleCreate))
	mux.HandleFunc("GET /auth/keys", serverAdmin(handler.handleGet))
	mux.HandleFunc("DELETE /auth/keys/{id}", serverAdmin(handler.handleDelete))
	mux.HandleFunc("POST /auth/users", serverAdmin(handler.handleCreateUser))
	mux.HandleFunc("GET /auth/me", func(w http.ResponseWriter, r *http.Request) {
		key, ok := middleware.GetApiKey(r.Context())
		if !ok {
			writeError(w, http.StatusUnauthorized, "missing API key")
			return
		}
		writeJSON(w, http.StatusOK, key)
	})
}

func serverAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		key, ok := middleware.GetApiKey(r.Context())
		if !ok || !key.IsAdmin {
			writeError(w, http.StatusForbidden, "server admin required")
			return
		}
		next(w, r)
	}
}

func (h *AuthHandler) handleCreateUser(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if readJSON(r, &req) != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	user, err := h.store.CreateUser(r.Context(), req.Name, false)
	switch {
	case errors.Is(err, store.ErrInvalidInput):
		writeError(w, http.StatusBadRequest, "name is required")
	case errors.Is(err, store.ErrUserExists):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to create user")
	default:
		writeJSON(w, http.StatusCreated, user)
	}
}

type createApiKeyRequest struct {
	Label    string `json:"label"`
	UserName string `json:"user_name"`
}

type createApiKeyResponse struct {
	Key   string `json:"key"`
	ID    int64  `json:"id"`
	Label string `json:"label"`
}

func (h *AuthHandler) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req createApiKeyRequest
	err := readJSON(r, &req)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	verrs := newValidationErrors()
	if req.Label == "" {
		verrs.add("label", "is required")
	}
	if req.UserName == "" {
		verrs.add("user_name", "is required")
	}
	if verrs.hasErrors() {
		writeValidationErrors(w, verrs)
		return
	}
	user, err := h.store.GetUserByName(r.Context(), req.UserName)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}

		h.logger.ErrorContext(r.Context(), "failed to get user by name",
			"error", err,
			"user_name", req.UserName,
		)
		writeError(w, http.StatusInternalServerError, "failed to get user")
		return
	}

	id, rawKey, err := h.store.CreateApiKey(r.Context(), req.Label, user.ID)
	if err != nil {
		h.logger.ErrorContext(r.Context(), "failed to create API key",
			"error", err,
			"user_id", user.ID,
			"user_name", req.UserName,
			"label", req.Label,
		)
		writeError(w, http.StatusInternalServerError, "failed to create API key")
		return
	}

	writeJSON(w, http.StatusCreated, createApiKeyResponse{Key: rawKey, ID: id, Label: req.Label})
}

type getKeyResponse struct {
	ID        int64  `json:"id"`
	Label     string `json:"label"`
	UserName  string `json:"user_name"`
	CreatedAt string `json:"created_at"`
}

func (h *AuthHandler) handleGet(w http.ResponseWriter, r *http.Request) {
	keys, err := h.store.ListApiKeys(r.Context())
	if err != nil {
		h.logger.ErrorContext(r.Context(), "failed to list API keys",
			"error", err,
		)
		writeError(w, http.StatusInternalServerError, "failed to list API keys")
		return
	}
	var response []getKeyResponse
	if len(keys) == 0 {
		response = []getKeyResponse{} // ensure we return an empty array instead of null
	}
	for i := range keys {
		response = append(response, getKeyResponse{
			ID:        keys[i].ID,
			Label:     keys[i].Label,
			UserName:  keys[i].UserName,
			CreatedAt: keys[i].CreatedAt,
		})
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *AuthHandler) handleDelete(w http.ResponseWriter, r *http.Request) {
	var keyID = pathParam(r, "id")
	if keyID == "" {
		writeError(w, http.StatusBadRequest, "API key ID is required")
		return
	}

	keyIDInt, err := strconv.ParseInt(keyID, 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "API key ID is invalid")
		return
	}
	caller, ok := middleware.GetApiKey(r.Context())
	if !ok {
		h.logger.ErrorContext(r.Context(), "failed to get caller API key from context",
			"error", "missing API key in request context",
			"api_key_id", keyIDInt,
		)
		writeError(w, http.StatusInternalServerError, "cannot retrieve API key from context")
		return
	}

	if caller.ID == keyIDInt {
		writeError(w, http.StatusBadRequest, "cannot delete own API key")
		return
	}

	err = h.store.DeleteApiKey(r.Context(), keyIDInt)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "API key not found")
			return
		}
		h.logger.ErrorContext(r.Context(), "failed to delete API key",
			"error", err,
			"api_key_id", keyIDInt,
		)
		writeError(w, http.StatusInternalServerError, "failed to delete API key")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
