package agent

import (
	"context"
	"encoding/json"
	"log"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type Agent struct {
	serverURL string
	token     string
	handler   *Handler
}

func New(serverURL, token string, handler *Handler) *Agent {
	return &Agent{
		serverURL: serverURL,
		token:     token,
		handler:   handler,
	}
}

// Run connects to the server and reconnects on disconnect.
func (a *Agent) Run(ctx context.Context) {
	backoff := time.Second

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		err := a.connect(ctx)
		if err != nil {
			log.Printf("disconnected: %v, reconnecting in %s...", err, backoff)
			time.Sleep(backoff)
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = time.Second
	}
}

func (a *Agent) connect(ctx context.Context) error {
	var mu sync.Mutex

	header := make(map[string][]string)
	header["X-Agent-Token"] = []string{a.token}

	conn, _, err := websocket.DefaultDialer.DialContext(ctx, a.serverURL, header)
	if err != nil {
		return err
	}
	defer conn.Close()
	notify := func(p Progress) {
		data, _ := json.Marshal(p)
		mu.Lock()
		conn.WriteMessage(websocket.TextMessage, data)
		mu.Unlock()
	}

	logFunc := func(log LogChunk) {
		data, _ := json.Marshal(log)
		mu.Lock()
		conn.WriteMessage(websocket.TextMessage, data)
		mu.Unlock()
	}

	log.Println("connected to server")

	// ping loop
	go a.pingLoop(ctx, conn, &mu)

	// Commands still running on this connection. Log streams are tied to the
	// connection and can be cancelled by the server.
	connCtx, cancelConn := context.WithCancel(ctx)
	defer cancelConn()
	var running sync.Map // command id -> context.CancelFunc

	// read messages in a goroutine so we can select on ctx.Done
	type readResult struct {
		msg []byte
		err error
	}
	msgCh := make(chan readResult, 1)

	go func() {
		for {
			_, msg, err := conn.ReadMessage()
			select {
			case msgCh <- readResult{msg, err}:
			case <-connCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			mu.Lock()
			conn.WriteMessage(websocket.CloseMessage,
				websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
			mu.Unlock()

			return ctx.Err()
		case r := <-msgCh:
			if r.err != nil {
				return r.err
			}

			var cmd Command
			if err := json.Unmarshal(r.msg, &cmd); err != nil {
				log.Printf("invalid command: %v", err)
				continue
			}

			switch cmd.Type {
			case "pong":
				continue
			case "cancel":
				var p CancelPayload
				if err := json.Unmarshal(cmd.Payload, &p); err == nil {
					if cancel, ok := running.LoadAndDelete(p.CommandID); ok {
						cancel.(context.CancelFunc)()
					}
				}
				continue
			}

			// Log streams end with the connection; other commands (e.g. a
			// long image pull) keep running and report on the next one.
			parent := ctx
			if cmd.Type == "logs" {
				parent = connCtx
			}
			cmdCtx, cancel := context.WithCancel(parent)
			running.Store(cmd.ID, cancel)

			go func(cmd Command) {
				defer func() {
					running.Delete(cmd.ID)
					cancel()
				}()
				result := a.handler.Handle(cmdCtx, cmd, notify, logFunc)
				data, _ := json.Marshal(result)
				mu.Lock()
				err := conn.WriteMessage(websocket.TextMessage, data)
				mu.Unlock()

				if err != nil {
					log.Printf("failed to send result: %v", err)
				}
			}(cmd)
		}
	}
}

func (a *Agent) pingLoop(ctx context.Context, conn *websocket.Conn, mu *sync.Mutex) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			ping := map[string]string{"type": "ping"}
			data, _ := json.Marshal(ping)
			mu.Lock()
			err := conn.WriteMessage(websocket.TextMessage, data)
			mu.Unlock()

			if err != nil {
				return
			}
		}
	}
}
