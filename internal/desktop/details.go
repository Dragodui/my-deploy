package desktop

import (
	"fmt"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/dragodui/my-deploy/internal/shared/models"
)

type detailsPanel struct {
	mv      *mainView
	current *models.Deployment

	empty   fyne.CanvasObject
	body    fyne.CanvasObject
	content *fyne.Container

	name, image, status, progress, errText, ports, env, created *widget.Label
	start, stop, edit, del, logs                                *widget.Button
}

func newDetailsPanel(mv *mainView) *detailsPanel {
	p := &detailsPanel{mv: mv}

	label := func() *widget.Label {
		l := widget.NewLabel("")
		l.Wrapping = fyne.TextWrapWord
		return l
	}
	p.name = widget.NewLabelWithStyle("", fyne.TextAlignLeading, fyne.TextStyle{Bold: true})
	p.image, p.status, p.progress, p.errText = label(), label(), label(), label()
	p.ports, p.env, p.created = label(), label(), label()
	p.errText.Importance = widget.DangerImportance

	p.start = widget.NewButtonWithIcon("Start", theme.MediaPlayIcon(), func() {
		id := p.current.ID
		mv.apiCall("Start", func() error { return mv.app.api.StartDeployment(mv.jwt(), id) })
	})
	p.stop = widget.NewButtonWithIcon("Stop", theme.MediaStopIcon(), func() {
		id := p.current.ID
		mv.apiCall("Stop", func() error { return mv.app.api.StopDeployment(mv.jwt(), id) })
	})
	p.edit = widget.NewButtonWithIcon("Edit", theme.DocumentCreateIcon(), func() {
		mv.showEditDeployment(*p.current)
	})
	p.logs = widget.NewButtonWithIcon("Logs", theme.ListIcon(), func() {
		mv.app.showLogs(*p.current)
	})
	p.del = widget.NewButtonWithIcon("Delete", theme.DeleteIcon(), func() { p.confirmDelete() })
	p.del.Importance = widget.DangerImportance

	form := widget.NewForm(
		widget.NewFormItem("Image", p.image),
		widget.NewFormItem("Status", p.status),
		widget.NewFormItem("Progress", p.progress),
		widget.NewFormItem("Error", p.errText),
		widget.NewFormItem("Ports", p.ports),
		widget.NewFormItem("Env", p.env),
		widget.NewFormItem("Created", p.created),
	)
	actions := container.NewHBox(p.start, p.stop, p.edit, p.logs, p.del)
	p.body = container.NewBorder(container.NewVBox(p.name, actions, widget.NewSeparator()), nil, nil, nil, container.NewVScroll(form))
	p.empty = container.NewCenter(widget.NewLabel("Select a deployment"))
	p.content = container.NewStack(p.empty)
	return p
}

func (p *detailsPanel) clear() {
	p.current = nil
	p.content.Objects = []fyne.CanvasObject{p.empty}
	p.content.Refresh()
}

func orDash(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}

func (p *detailsPanel) show(d *models.Deployment) {
	c := *d
	p.current = &c

	p.name.SetText(d.Name)
	p.image.SetText(d.Image)
	p.status.SetText(d.Status)
	p.status.Importance = statusImportance(d.Status)
	p.status.Refresh()
	p.progress.SetText(orDash(d.Progress))
	p.errText.SetText(orDash(d.Error))
	p.ports.SetText(orDash(agent.FormatPorts(d.Ports)))
	p.env.SetText(orDash(strings.Join(d.Env, "\n")))
	p.created.SetText(d.CreatedAt.Local().Format("2006-01-02 15:04"))

	busy := d.Status == "deploying"
	hasContainer := d.ContainerID != nil && *d.ContainerID != ""
	setEnabled(p.start, !busy && hasContainer && d.Status != "running")
	setEnabled(p.stop, !busy && hasContainer && d.Status == "running")
	setEnabled(p.edit, !busy)
	setEnabled(p.logs, hasContainer)
	setEnabled(p.del, true)

	if len(p.content.Objects) == 0 || p.content.Objects[0] != p.body {
		p.content.Objects = []fyne.CanvasObject{p.body}
		p.content.Refresh()
	}
}

func setEnabled(b *widget.Button, on bool) {
	if on {
		b.Enable()
	} else {
		b.Disable()
	}
}

func (p *detailsPanel) confirmDelete() {
	d := *p.current
	mv := p.mv
	msg := fmt.Sprintf("Delete %q and remove its container from the server?", d.Name)
	dialog.ShowConfirm("Delete deployment", msg, func(ok bool) {
		if !ok {
			return
		}
		background(func() (struct{}, error) {
			return struct{}{}, mv.app.api.DeleteDeployment(mv.jwt(), d.ID, false)
		}, func(_ struct{}, err error) {
			if err == nil {
				mv.reload(false)
				return
			}
			if mv.handleAuthError(err) {
				return
			}
			// The agent is offline: offer to drop the record anyway.
			if strings.Contains(err.Error(), "503") {
				dialog.ShowConfirm("Agent is offline",
					"The container cannot be removed right now. Delete the deployment record anyway? The container will keep running on the server.",
					func(force bool) {
						if force {
							mv.apiCall("Delete", func() error { return mv.app.api.DeleteDeployment(mv.jwt(), d.ID, true) })
						}
					}, mv.app.win)
				return
			}
			mv.app.showError(fmt.Errorf("Delete: %s", cleanError(err)))
		})
	}, mv.app.win)
}
