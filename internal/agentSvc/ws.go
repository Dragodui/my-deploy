package agentsvc

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/dragodui/my-deploy/internal/shared/models"
	"github.com/gorilla/websocket"
)

const (
	maxWSMessageBytes = 1 << 20
	// Agents ping every 30s; drop connections that stay silent much longer.
	readIdleTimeout = 90 * time.Second
)

var upgrader = websocket.Upgrader{
	CheckOrigin: sameOriginOrNoOrigin,
}

func sameOriginOrNoOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}

	u, err := url.Parse(origin)
	if err != nil {
		return false
	}

	return strings.EqualFold(u.Host, r.Host)
}

// AgentLookup is the part of the repository the WebSocket handler needs.
type AgentLookup interface {
	GetByToken(ctx context.Context, token string) (*models.Agent, error)
	UpdateLastSeen(ctx context.Context, agentID string) error
}

type WSHandler struct {
	registry *AgentRegistry
	repo     AgentLookup
}

func NewWSHandler(reg *AgentRegistry, repo AgentLookup) *WSHandler {
	return &WSHandler{registry: reg, repo: repo}
}

func (h *WSHandler) touch(agentID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.repo.UpdateLastSeen(ctx, agentID); err != nil {
		log.Printf("[WARN] update last_seen for %s: %v", agentID, err)
	}
}

func (h *WSHandler) HandleAgentWS(w http.ResponseWriter, r *http.Request) {
	token := r.Header.Get("X-Agent-Token")
	if token == "" {
		http.Error(w, "missing agent token", http.StatusUnauthorized)
		return
	}

	ag, err := h.repo.GetByToken(r.Context(), token)
	if err != nil {
		log.Printf("[ERROR] agent lookup: %v", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	if ag == nil {
		http.Error(w, "invalid agent token", http.StatusUnauthorized)
		return
	}

	agentID := ag.ID

	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		log.Printf("websocket upgrade failed: %v", err)
		return
	}
	conn.SetReadLimit(maxWSMessageBytes)

	ac := h.registry.Register(agentID, conn)
	log.Printf("agent connected: %s", agentID)
	h.touch(agentID)

	defer func() {
		h.registry.Unregister(agentID, ac)
		ac.Close()
		h.touch(agentID)
		log.Printf("agent disconnected: %s", agentID)
	}()

	for {
		_ = conn.SetReadDeadline(time.Now().Add(readIdleTimeout))
		_, msg, err := conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure) {
				log.Printf("agent read error: %v", err)
			}
			return
		}

		var head struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal(msg, &head); err != nil {
			continue
		}

		switch head.Type {
		case "ping":
			if err := ac.writeJSON(map[string]string{"type": "pong"}); err != nil {
				return
			}
			go h.touch(agentID)
		case "result":
			var result agent.Result
			if err := json.Unmarshal(msg, &result); err != nil {
				log.Printf("invalid result: %v", err)
				continue
			}
			ac.HandleResult(result)
		case "progress":
			var prog agent.Progress
			if err := json.Unmarshal(msg, &prog); err != nil {
				log.Printf("invalid progress: %v", err)
				continue
			}
			ac.HandleProgress(prog)
		case "logs":
			var chunk agent.LogChunk
			if err := json.Unmarshal(msg, &chunk); err != nil {
				log.Printf("invalid log chunk: %v", err)
				continue
			}
			ac.HandleLogChunk(chunk)
		}
	}
}
