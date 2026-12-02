package deploysvc

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/dragodui/my-deploy/internal/shared/models"
	agentpb "github.com/dragodui/my-deploy/internal/shared/proto/agentpb/proto"
	"github.com/gorilla/websocket"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const maxBodyBytes = 1 << 20

type DeployServicer interface {
	Create(ctx context.Context, userID, agentID string, req models.DeployRequest) (*models.Deployment, error)
	Get(ctx context.Context, userID, id string) (*models.Deployment, error)
	ListByAgent(ctx context.Context, userID, agentID string) ([]models.Deployment, error)
	Update(ctx context.Context, userID, id string, params models.UpdateDeploymentReq) (*models.Deployment, error)
	Delete(ctx context.Context, userID, id string, force bool) error
	Start(ctx context.Context, userID, id string) error
	Stop(ctx context.Context, userID, id string) error
	OpenLogs(ctx context.Context, userID, id string) (agentpb.AgentInternal_StreamLogsClient, error)
}

type DeployHandler struct {
	svc DeployServicer
}

func NewDeployHandler(svc DeployServicer) *DeployHandler {
	return &DeployHandler{svc: svc}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError maps service errors to HTTP responses.
func writeError(w http.ResponseWriter, op string, err error) {
	var vErr *ValidationError
	var aErr *AgentError
	switch {
	case errors.As(err, &vErr):
		http.Error(w, vErr.Msg, http.StatusBadRequest)
	case errors.Is(err, ErrNotFound):
		http.Error(w, "deployment not found", http.StatusNotFound)
	case errors.Is(err, ErrAgentNotFound):
		http.Error(w, "agent not found", http.StatusNotFound)
	case errors.Is(err, ErrNoContainer):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrBusy):
		http.Error(w, err.Error(), http.StatusConflict)
	case errors.Is(err, ErrAgentOffline):
		http.Error(w, "agent is offline", http.StatusServiceUnavailable)
	case errors.As(err, &aErr):
		http.Error(w, aErr.Error(), http.StatusBadGateway)
	default:
		log.Printf("[ERROR] deploy.%s: %v", op, err)
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func userID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.Header.Get("X-User-ID")
	if id == "" {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return "", false
	}
	return id, true
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, "invalid request body", http.StatusBadRequest)
		return false
	}
	return true
}

func (h *DeployHandler) Create(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	var req struct {
		AgentID string `json:"agent_id"`
		models.DeployRequest
	}
	if !decode(w, r, &req) {
		return
	}
	if req.AgentID == "" || req.Name == "" {
		http.Error(w, "agent_id and name are required", http.StatusBadRequest)
		return
	}

	deploy, err := h.svc.Create(r.Context(), uid, req.AgentID, req.DeployRequest)
	if err != nil {
		writeError(w, "Create", err)
		return
	}

	writeJSON(w, http.StatusAccepted, struct {
		Deployment models.Deployment `json:"deployment"`
	}{*deploy})
}

func (h *DeployHandler) GetByID(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	deploy, err := h.svc.Get(r.Context(), uid, r.PathValue("id"))
	if err != nil {
		writeError(w, "Get", err)
		return
	}
	writeJSON(w, http.StatusOK, deploy)
}

func (h *DeployHandler) ListByAgent(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	agentID := r.URL.Query().Get("agent_id")
	if agentID == "" {
		http.Error(w, "agent_id query param is required", http.StatusBadRequest)
		return
	}

	deployments, err := h.svc.ListByAgent(r.Context(), uid, agentID)
	if err != nil {
		writeError(w, "ListByAgent", err)
		return
	}
	writeJSON(w, http.StatusOK, deployments)
}

func (h *DeployHandler) Update(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	var req models.UpdateDeploymentReq
	if !decode(w, r, &req) {
		return
	}

	updated, err := h.svc.Update(r.Context(), uid, r.PathValue("id"), req)
	if err != nil {
		writeError(w, "Update", err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// Delete removes the deployment and its container. ?force=true deletes the
// record even if the container cannot be removed (agent offline or gone).
func (h *DeployHandler) Delete(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	force := r.URL.Query().Get("force") == "true"
	if err := h.svc.Delete(r.Context(), uid, r.PathValue("id"), force); err != nil {
		if errors.Is(err, ErrAgentOffline) {
			http.Error(w, "agent is offline; retry later or delete with ?force=true (the container stays on the server)", http.StatusServiceUnavailable)
			return
		}
		writeError(w, "Delete", err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *DeployHandler) Start(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	if err := h.svc.Start(r.Context(), uid, r.PathValue("id")); err != nil {
		writeError(w, "Start", err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (h *DeployHandler) Stop(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}
	if err := h.svc.Stop(r.Context(), uid, r.PathValue("id")); err != nil {
		writeError(w, "Stop", err)
		return
	}
	w.WriteHeader(http.StatusOK)
}

var logsUpgrader = websocket.Upgrader{
	// Requests arrive through the gateway, which already checked the origin.
	CheckOrigin: func(r *http.Request) bool { return true },
}

// Logs streams container logs over a WebSocket as agent.LogChunk JSON messages.
func (h *DeployHandler) Logs(w http.ResponseWriter, r *http.Request) {
	uid, ok := userID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	stream, err := h.svc.OpenLogs(ctx, uid, r.PathValue("id"))
	if err != nil {
		writeError(w, "Logs", err)
		return
	}

	conn, err := logsUpgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("logs: upgrade failed: %v", err)
		return
	}
	defer conn.Close()

	// The client only closes; reading detects that and stops the stream.
	go func() {
		defer cancel()
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	send := func(chunk agent.LogChunk) error {
		data, _ := json.Marshal(chunk)
		_ = conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteMessage(websocket.TextMessage, data)
	}

	for {
		msg, err := stream.Recv()
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			errText := "log stream ended"
			if status.Code(err) == codes.Unavailable {
				errText = "agent is offline"
			}
			_ = send(agent.LogChunk{Type: "logs", Done: true, Error: errText})
			break
		}
		if err := send(agent.LogChunk{Type: "logs", Data: msg.Data, Done: msg.Done, Error: msg.Error}); err != nil {
			return
		}
		if msg.Done {
			break
		}
	}

	_ = conn.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
}
