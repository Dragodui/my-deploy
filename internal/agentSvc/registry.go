package agentsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/gorilla/websocket"
)

const (
	commandTimeout = 5 * time.Minute
	writeTimeout   = 10 * time.Second
	logBuffer      = 256
)

type AgentConn struct {
	conn *websocket.Conn

	writeMu sync.Mutex // serializes all writes to conn

	mu       sync.Mutex
	pending  map[string]chan agent.Result
	progress map[string]string
	logSubs  map[string]chan agent.LogChunk
}

func newAgentConn(conn *websocket.Conn) *AgentConn {
	return &AgentConn{
		conn:     conn,
		pending:  make(map[string]chan agent.Result),
		progress: make(map[string]string),
		logSubs:  make(map[string]chan agent.LogChunk),
	}
}

// Write sends a text message. gorilla/websocket allows one concurrent writer,
// so every write must go through here.
func (ac *AgentConn) Write(data []byte) error {
	ac.writeMu.Lock()
	defer ac.writeMu.Unlock()
	_ = ac.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return ac.conn.WriteMessage(websocket.TextMessage, data)
}

func (ac *AgentConn) writeJSON(v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return ac.Write(data)
}

func (ac *AgentConn) HandleProgress(prog agent.Progress) {
	ac.mu.Lock()
	ac.progress[prog.ID] = prog.Message
	ac.mu.Unlock()
}

func (ac *AgentConn) GetProgress(cmdID string) string {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	return ac.progress[cmdID]
}

// SendCommand sends a command to the agent and waits for its result.
func (ac *AgentConn) SendCommand(ctx context.Context, cmd agent.Command) (agent.Result, error) {
	ch := make(chan agent.Result, 1)

	ac.mu.Lock()
	ac.pending[cmd.ID] = ch
	ac.mu.Unlock()

	defer func() {
		ac.mu.Lock()
		delete(ac.pending, cmd.ID)
		delete(ac.progress, cmd.ID)
		ac.mu.Unlock()
	}()

	if err := ac.writeJSON(cmd); err != nil {
		return agent.Result{}, fmt.Errorf("failed to send command: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, commandTimeout)
	defer cancel()

	select {
	case result := <-ch:
		return result, nil
	case <-ctx.Done():
		return agent.Result{}, fmt.Errorf("timeout waiting for agent response")
	}
}

// SendNoWait sends a command without waiting for a result.
func (ac *AgentConn) SendNoWait(cmd agent.Command) error {
	return ac.writeJSON(cmd)
}

// SubscribeLogs registers a channel for log chunks of a command. Subscribe
// before sending the command so no chunk is lost.
func (ac *AgentConn) SubscribeLogs(cmdID string) <-chan agent.LogChunk {
	ch := make(chan agent.LogChunk, logBuffer)

	ac.mu.Lock()
	ac.logSubs[cmdID] = ch
	ac.mu.Unlock()

	return ch
}

// HandleLogChunk forwards a chunk to its subscriber. The send happens under
// the lock so it cannot race with UnsubscribeLogs closing the channel.
func (ac *AgentConn) HandleLogChunk(chunk agent.LogChunk) {
	ac.mu.Lock()
	defer ac.mu.Unlock()

	ch, ok := ac.logSubs[chunk.ID]
	if !ok {
		return
	}

	if chunk.Done {
		// Make room so the final chunk is never dropped.
		select {
		case ch <- chunk:
		default:
			select {
			case <-ch:
			default:
			}
			ch <- chunk
		}
		return
	}

	select {
	case ch <- chunk:
	default: // slow reader: drop the line
	}
}

func (ac *AgentConn) UnsubscribeLogs(cmdID string) {
	ac.mu.Lock()
	defer ac.mu.Unlock()

	if ch, ok := ac.logSubs[cmdID]; ok {
		delete(ac.logSubs, cmdID)
		close(ch)
	}
}

// HandleResult routes a result to the waiting sender.
func (ac *AgentConn) HandleResult(result agent.Result) {
	ac.mu.Lock()
	ch, ok := ac.pending[result.ID]
	delete(ac.progress, result.ID)
	ac.mu.Unlock()

	if ok {
		select {
		case ch <- result:
		default:
		}
	}
}

// closeSubscribers ends all log streams when the agent disconnects.
func (ac *AgentConn) closeSubscribers() {
	ac.mu.Lock()
	defer ac.mu.Unlock()
	for id, ch := range ac.logSubs {
		select {
		case ch <- agent.LogChunk{Type: "logs", ID: id, Done: true, Error: "agent disconnected"}:
		default:
		}
		close(ch)
		delete(ac.logSubs, id)
	}
}

func (ac *AgentConn) Close() {
	ac.closeSubscribers()
	ac.conn.Close()
}

// AgentRegistry tracks connected agents by agent ID.
type AgentRegistry struct {
	mu     sync.RWMutex
	agents map[string]*AgentConn
}

func NewAgentRegistry() *AgentRegistry {
	return &AgentRegistry{
		agents: make(map[string]*AgentConn),
	}
}

// Register stores a new connection for the agent, closing an older one.
func (r *AgentRegistry) Register(agentID string, conn *websocket.Conn) *AgentConn {
	ac := newAgentConn(conn)

	r.mu.Lock()
	old, hadOld := r.agents[agentID]
	r.agents[agentID] = ac
	r.mu.Unlock()

	if hadOld {
		old.Close()
	}

	return ac
}

// Unregister removes the agent only if ac is still its current connection,
// so a closing old connection cannot remove a newer one.
func (r *AgentRegistry) Unregister(agentID string, ac *AgentConn) {
	r.mu.Lock()
	if r.agents[agentID] == ac {
		delete(r.agents, agentID)
	}
	r.mu.Unlock()
}

func (r *AgentRegistry) Get(agentID string) (*AgentConn, bool) {
	r.mu.RLock()
	ac, ok := r.agents[agentID]
	r.mu.RUnlock()
	return ac, ok
}
