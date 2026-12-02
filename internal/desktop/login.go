package desktop

import (
	"errors"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/dragodui/my-deploy/internal/agent"
)

func (a *App) loginView() fyne.CanvasObject {
	server := widget.NewEntry()
	server.SetText(a.serverURL())
	email := widget.NewEntry()
	email.SetPlaceHolder("you@example.com")
	password := widget.NewPasswordEntry()
	name := widget.NewEntry()
	name.SetPlaceHolder("Your name")

	status := widget.NewLabel("")
	status.Wrapping = fyne.TextWrapWord
	status.Importance = widget.DangerImportance

	nameItem := widget.NewFormItem("Name", name)
	form := widget.NewForm(
		widget.NewFormItem("Server", server),
		widget.NewFormItem("Email", email),
		widget.NewFormItem("Password", password),
	)

	register := false
	var submit *widget.Button
	var toggle *widget.Button

	setMode := func(reg bool) {
		register = reg
		if reg {
			form.AppendItem(nameItem)
			submit.SetText("Create account")
			toggle.SetText("I already have an account")
		} else {
			form.Items = form.Items[:3]
			form.Refresh()
			submit.SetText("Sign in")
			toggle.SetText("Create an account")
		}
		status.SetText("")
	}

	submit = widget.NewButton("Sign in", nil)
	submit.Importance = widget.HighImportance
	toggle = widget.NewButton("Create an account", func() { setMode(!register) })
	toggle.Importance = widget.LowImportance

	submit.OnTapped = func() {
		url := strings.TrimRight(strings.TrimSpace(server.Text), "/")
		if url == "" {
			url = agent.DefaultServerURL
		}
		if strings.TrimSpace(email.Text) == "" || password.Text == "" {
			status.SetText("Email and password are required")
			return
		}

		api := agent.NewAPIClient(url)
		submit.Disable()
		status.SetText("")

		type result struct{ token, user string }
		background(func() (result, error) {
			var r result
			var err error
			if register {
				r.token, r.user, err = api.SignUp(strings.TrimSpace(email.Text), strings.TrimSpace(name.Text), password.Text)
			} else {
				r.token, r.user, err = api.SignIn(strings.TrimSpace(email.Text), password.Text)
			}
			if err == nil && r.token == "" {
				err = errors.New("server returned no token")
			}
			return r, err
		}, func(r result, err error) {
			submit.Enable()
			if err != nil {
				status.SetText(cleanError(err))
				return
			}
			a.cfg.URL = url
			a.cfg.JWT = r.token
			a.cfg.UserName = r.user
			a.api = agent.NewAPIClient(url)
			if err := a.saveConfig(); err != nil {
				status.SetText("Signed in, but the config could not be saved: " + err.Error())
			}
			a.showMain()
		})
	}
	password.OnSubmitted = func(string) { submit.OnTapped() }

	title := widget.NewLabelWithStyle("MyDeploy", fyne.TextAlignCenter, fyne.TextStyle{Bold: true})
	subtitle := widget.NewLabelWithStyle("Deploy Docker containers to your servers", fyne.TextAlignCenter, fyne.TextStyle{})

	card := container.NewVBox(title, subtitle, form, submit, toggle, status)
	return container.NewCenter(container.NewGridWrap(fyne.NewSize(420, 380), card))
}
