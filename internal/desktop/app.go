// Package desktop is the MyDeploy desktop client built with Fyne. It talks to
// the gateway through the same APIClient as the terminal CLI and shares its
// config file (~/.mydeploy/config.json).
package desktop

import (
	"errors"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/dialog"

	"github.com/dragodui/my-deploy/internal/agent"
)

const appID = "com.dragodui.mydeploy"

type App struct {
	fa  fyne.App
	win fyne.Window
	cfg *agent.LocalConfig
	api *agent.APIClient

	main *mainView // non-nil while the main screen is shown
}

// Run opens the window and blocks until it is closed.
func Run() {
	fa := app.NewWithID(appID)
	win := fa.NewWindow("MyDeploy")
	win.Resize(fyne.NewSize(1100, 700))

	a := &App{fa: fa, win: win}

	cfg, err := agent.Load()
	if err != nil {
		cfg = nil
	}
	if cfg == nil {
		cfg = &agent.LocalConfig{}
	}
	a.cfg = cfg
	a.api = agent.NewAPIClient(a.serverURL())

	if cfg.JWT == "" || agent.IsJWTExpired(cfg.JWT) {
		a.showLogin()
	} else {
		a.showMain()
	}

	win.SetOnClosed(func() {
		if a.main != nil {
			a.main.stop()
		}
	})
	win.ShowAndRun()
}

func (a *App) serverURL() string {
	url := strings.TrimRight(strings.TrimSpace(a.cfg.URL), "/")
	if url == "" {
		url = agent.DefaultServerURL
	}
	return url
}

func (a *App) saveConfig() error {
	return agent.Save(a.cfg)
}

// setContent swaps the window content, stopping the main view if it leaves.
func (a *App) setContent(c fyne.CanvasObject) {
	if a.main != nil {
		a.main.stop()
		a.main = nil
	}
	a.win.SetContent(c)
}

func (a *App) showLogin() {
	a.setContent(a.loginView())
}

func (a *App) showMain() {
	mv := newMainView(a)
	a.setContent(mv.content)
	a.main = mv
	mv.start()
}

func (a *App) logout() {
	a.cfg.JWT = ""
	a.cfg.UserName = ""
	if err := a.saveConfig(); err != nil {
		a.showError(err)
	}
	a.showLogin()
}

func (a *App) showError(err error) {
	if err == nil {
		return
	}
	dialog.ShowError(errors.New(cleanError(err)), a.win)
}

// cleanError trims the noisy prefixes the API client adds.
func cleanError(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, " — "); i >= 0 {
		msg = strings.TrimSpace(msg[i+len(" — "):])
	}
	return msg
}

// background runs fn off the UI thread and then done on it.
func background[T any](fn func() (T, error), done func(T, error)) {
	go func() {
		v, err := fn()
		fyne.Do(func() { done(v, err) })
	}()
}
