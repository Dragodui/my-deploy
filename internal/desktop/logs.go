package desktop

import (
	"encoding/json"
	"strings"
	"sync"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/dragodui/my-deploy/internal/shared/models"
	"github.com/gorilla/websocket"
)

const maxLogLines = 5000

// showLogs opens a window that follows the deployment's container logs.
func (a *App) showLogs(d models.Deployment) {
	w := a.fa.NewWindow("Logs · " + d.Name)
	w.Resize(fyne.NewSize(900, 560))

	var (
		mu    sync.Mutex
		lines []string
	)
	follow := true

	list := widget.NewList(
		func() int {
			mu.Lock()
			defer mu.Unlock()
			return len(lines)
		},
		func() fyne.CanvasObject {
			l := widget.NewLabel("")
			l.TextStyle = fyne.TextStyle{Monospace: true}
			l.Truncation = fyne.TextTruncateEllipsis
			return l
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			mu.Lock()
			text := ""
			if id < len(lines) {
				text = lines[id]
			}
			mu.Unlock()
			o.(*widget.Label).SetText(text)
		},
	)

	status := widget.NewLabel("Connecting…")
	followCheck := widget.NewCheck("Follow", nil)
	// Set the initial state before the handler: scrolling a list that has not
	// been rendered yet panics.
	followCheck.Checked = true
	followCheck.OnChanged = func(on bool) {
		follow = on
		if on {
			list.ScrollToBottom()
		}
	}
	copyBtn := widget.NewButton("Copy all", func() {
		mu.Lock()
		text := strings.Join(lines, "\n")
		mu.Unlock()
		w.Clipboard().SetContent(text)
	})

	w.SetContent(container.NewBorder(nil, container.NewHBox(status, followCheck, copyBtn), nil, nil, list))

	var (
		connMu sync.Mutex
		conn   *websocket.Conn
		closed bool
	)
	w.SetOnClosed(func() {
		connMu.Lock()
		closed = true
		if conn != nil {
			conn.Close()
		}
		connMu.Unlock()
	})
	w.Show()

	setStatus := func(s string) { fyne.Do(func() { status.SetText(s) }) }

	go func() {
		c, err := a.api.ConnectLogs(a.cfg.JWT, d.ID)
		if err != nil {
			setStatus("Error: " + cleanError(err))
			return
		}
		connMu.Lock()
		if closed {
			connMu.Unlock()
			c.Close()
			return
		}
		conn = c
		connMu.Unlock()
		setStatus("Streaming")

		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				connMu.Lock()
				wasClosed := closed
				connMu.Unlock()
				if !wasClosed {
					setStatus("Disconnected")
				}
				return
			}
			var chunk agent.LogChunk
			if err := json.Unmarshal(msg, &chunk); err != nil {
				continue
			}
			if chunk.Data != "" {
				mu.Lock()
				lines = append(lines, chunk.Data)
				if len(lines) > maxLogLines {
					lines = append([]string(nil), lines[len(lines)-maxLogLines:]...)
				}
				mu.Unlock()
				fyne.Do(func() {
					list.Refresh()
					if follow {
						list.ScrollToBottom()
					}
				})
			}
			if chunk.Done {
				if chunk.Error != "" {
					setStatus("Stopped: " + chunk.Error)
				} else {
					setStatus("Container stopped logging")
				}
				return
			}
		}
	}()
}
