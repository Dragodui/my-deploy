package desktop

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/dragodui/my-deploy/internal/daemon"
	"github.com/dragodui/my-deploy/internal/shared/models"
)

const refreshEvery = 5 * time.Second

type mainView struct {
	app     *App
	content fyne.CanvasObject

	agents      []models.Agent
	agentSelect *widget.Select

	deployments []models.Deployment
	list        *widget.List
	selectedID  string

	daemonLabel  *widget.Label
	daemonButton *widget.Button

	details *detailsPanel

	stopOnce sync.Once
	quit     chan struct{}
	loading  sync.Mutex
}

func newMainView(a *App) *mainView {
	mv := &mainView{app: a, quit: make(chan struct{})}

	user := a.cfg.UserName
	if user == "" {
		user = "signed in"
	}
	who := widget.NewLabel(fmt.Sprintf("%s · %s", user, a.serverURL()))

	mv.agentSelect = widget.NewSelect(nil, mv.onAgentSelected)
	mv.agentSelect.PlaceHolder = "Select an agent"

	addAgent := widget.NewButtonWithIcon("Add agent", theme.ContentAddIcon(), func() {
		mv.showAddAgent()
	})

	mv.daemonLabel = widget.NewLabel("")
	mv.daemonButton = widget.NewButton("", mv.toggleDaemon)

	refresh := widget.NewButtonWithIcon("", theme.ViewRefreshIcon(), func() { mv.reload(true) })
	logout := widget.NewButtonWithIcon("Logout", theme.LogoutIcon(), func() {
		dialog.ShowConfirm("Logout", "Sign out of MyDeploy?", func(ok bool) {
			if ok {
				a.logout()
			}
		}, a.win)
	})

	top := container.NewBorder(nil, nil,
		container.NewHBox(widget.NewLabelWithStyle("Agent", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}), container.NewGridWrap(fyne.NewSize(280, 36), mv.agentSelect), addAgent),
		container.NewHBox(mv.daemonLabel, mv.daemonButton, refresh, logout),
		container.NewCenter(who),
	)

	mv.list = widget.NewList(
		func() int { return len(mv.deployments) },
		func() fyne.CanvasObject {
			name := widget.NewLabel("name")
			name.Truncation = fyne.TextTruncateEllipsis
			status := widget.NewLabel("deploying")
			status.Alignment = fyne.TextAlignTrailing
			return container.NewBorder(nil, nil, nil, status, name)
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			d := mv.deployments[id]
			row := o.(*fyne.Container)
			name := row.Objects[0].(*widget.Label)
			status := row.Objects[1].(*widget.Label)
			name.SetText(d.Name)
			status.SetText(d.Status)
			status.Importance = statusImportance(d.Status)
			status.Refresh()
		},
	)
	mv.list.OnSelected = func(id widget.ListItemID) {
		if id < len(mv.deployments) {
			mv.selectedID = mv.deployments[id].ID
			mv.details.show(&mv.deployments[id])
			mv.loadDetails()
		}
	}

	newDeploy := widget.NewButtonWithIcon("New deployment", theme.ContentAddIcon(), func() {
		if mv.currentAgent() == nil {
			dialog.ShowInformation("No agent", "Select or add an agent first.", a.win)
			return
		}
		mv.showCreateDeployment()
	})
	newDeploy.Importance = widget.HighImportance

	left := container.NewBorder(
		widget.NewLabelWithStyle("Deployments", fyne.TextAlignLeading, fyne.TextStyle{Bold: true}),
		newDeploy, nil, nil, mv.list,
	)

	mv.details = newDetailsPanel(mv)

	split := container.NewHSplit(left, mv.details.content)
	split.Offset = 0.34

	mv.content = container.NewBorder(container.NewVBox(top, widget.NewSeparator()), nil, nil, nil, split)
	mv.updateDaemon()
	return mv
}

func statusImportance(status string) widget.Importance {
	switch status {
	case "running":
		return widget.SuccessImportance
	case "deploying", "restarting", "created":
		return widget.WarningImportance
	case "error", "dead":
		return widget.DangerImportance
	default:
		return widget.MediumImportance
	}
}

func (mv *mainView) start() {
	mv.loadAgents()
	go func() {
		t := time.NewTicker(refreshEvery)
		defer t.Stop()
		for {
			select {
			case <-mv.quit:
				return
			case <-t.C:
				fyne.Do(func() {
					mv.updateDaemon()
					mv.reload(false)
				})
			}
		}
	}()
}

func (mv *mainView) stop() {
	mv.stopOnce.Do(func() { close(mv.quit) })
}

func (mv *mainView) jwt() string { return mv.app.cfg.JWT }

// handleAuthError sends the user back to login when the session expired.
func (mv *mainView) handleAuthError(err error) bool {
	if err != nil && strings.Contains(err.Error(), "401") {
		dialog.ShowInformation("Session expired", "Please sign in again.", mv.app.win)
		mv.app.logout()
		return true
	}
	return false
}

// ---------- agents ----------

func agentLabel(a models.Agent) string {
	seen := "never seen"
	if !a.LastSeen.IsZero() {
		ago := time.Since(a.LastSeen)
		if ago < time.Minute {
			seen = "online"
		} else {
			seen = "seen " + humanDuration(ago) + " ago"
		}
	}
	return fmt.Sprintf("%s (%s)", a.Name, seen)
}

func humanDuration(d time.Duration) string {
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func (mv *mainView) loadAgents() {
	background(func() ([]models.Agent, error) {
		return mv.app.api.ListAgents(mv.jwt())
	}, func(agents []models.Agent, err error) {
		if err != nil {
			if !mv.handleAuthError(err) {
				mv.app.showError(err)
			}
			return
		}
		mv.agents = agents
		options := make([]string, len(agents))
		selected := -1
		for i, ag := range agents {
			options[i] = agentLabel(ag)
			if ag.ID == mv.app.cfg.AgentID {
				selected = i
			}
		}
		mv.agentSelect.SetOptions(options)
		if selected >= 0 {
			mv.agentSelect.SetSelectedIndex(selected)
		} else if len(agents) == 0 {
			mv.showAddAgent()
		}
	})
}

func (mv *mainView) currentAgent() *models.Agent {
	i := mv.agentSelect.SelectedIndex()
	if i < 0 || i >= len(mv.agents) {
		return nil
	}
	return &mv.agents[i]
}

func (mv *mainView) onAgentSelected(string) {
	ag := mv.currentAgent()
	if ag == nil {
		return
	}
	if mv.app.cfg.AgentID != ag.ID {
		mv.app.cfg.AgentID = ag.ID
		mv.app.cfg.AgentName = ag.Name
		mv.app.cfg.AgentToken = ag.Token
		mv.app.cfg.MachineID = ag.MachineID
		if err := mv.app.saveConfig(); err != nil {
			mv.app.showError(err)
		}
	}
	mv.selectedID = ""
	mv.details.clear()
	mv.reload(true)
}

// ---------- local agent daemon ----------

func (mv *mainView) updateDaemon() {
	if mv.app.cfg.AgentMode == "remote" || mv.app.cfg.AgentToken == "" {
		mv.daemonLabel.SetText("")
		mv.daemonButton.Hide()
		return
	}
	mv.daemonButton.Show()
	if running, pid := daemon.IsRunning(); running {
		mv.daemonLabel.SetText(fmt.Sprintf("Local agent running (pid %d)", pid))
		mv.daemonButton.SetText("Stop local agent")
	} else {
		mv.daemonLabel.SetText("Local agent stopped")
		mv.daemonButton.SetText("Start local agent")
	}
}

func (mv *mainView) toggleDaemon() {
	if running, _ := daemon.IsRunning(); running {
		if err := daemon.Stop(); err != nil {
			mv.app.showError(fmt.Errorf("failed to stop agent: %w", err))
		}
	} else {
		binary, err := daemon.FindAgentBinary()
		if err != nil {
			mv.app.showError(fmt.Errorf("mydeploy-agent binary not found in PATH or next to this app"))
			return
		}
		if err := daemon.StartAgent(binary); err != nil {
			mv.app.showError(fmt.Errorf("failed to start agent: %w", err))
		}
	}
	mv.updateDaemon()
}

// ---------- deployments ----------

// reload refreshes the deployment list of the current agent.
func (mv *mainView) reload(showErrors bool) {
	ag := mv.currentAgent()
	if ag == nil {
		return
	}
	if !mv.loading.TryLock() {
		return // a refresh is already running
	}
	agentID := ag.ID
	background(func() ([]models.Deployment, error) {
		return mv.app.api.ListDeployments(mv.jwt(), agentID)
	}, func(ds []models.Deployment, err error) {
		mv.loading.Unlock()
		if cur := mv.currentAgent(); cur == nil || cur.ID != agentID {
			return // agent changed meanwhile
		}
		if err != nil {
			if !mv.handleAuthError(err) && showErrors {
				mv.app.showError(err)
			}
			return
		}
		mv.deployments = ds
		mv.list.Refresh()

		found := false
		for i, d := range ds {
			if d.ID == mv.selectedID {
				found = true
				mv.list.Select(i)
			}
		}
		if !found {
			mv.list.UnselectAll()
			mv.selectedID = ""
			mv.details.clear()
		} else {
			mv.loadDetails()
		}
	})
}

// loadDetails fetches live status/progress of the selected deployment.
func (mv *mainView) loadDetails() {
	id := mv.selectedID
	if id == "" {
		return
	}
	background(func() (*models.Deployment, error) {
		return mv.app.api.GetDeployment(mv.jwt(), id)
	}, func(d *models.Deployment, err error) {
		if err != nil || d == nil || mv.selectedID != id {
			return
		}
		mv.details.show(d)
	})
}

func (mv *mainView) apiCall(title string, fn func() error) {
	background(func() (struct{}, error) {
		return struct{}{}, fn()
	}, func(_ struct{}, err error) {
		if err != nil {
			if !mv.handleAuthError(err) {
				mv.app.showError(fmt.Errorf("%s: %s", title, cleanError(err)))
			}
		}
		mv.reload(false)
	})
}
