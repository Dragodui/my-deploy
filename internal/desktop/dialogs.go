package desktop

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/widget"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/dragodui/my-deploy/internal/daemon"
	"github.com/dragodui/my-deploy/internal/shared/models"
)

const customImage = "Custom image"

func envString(env map[string]string) string {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+env[k])
	}
	return strings.Join(parts, ", ")
}

func multiline(placeholder string) *widget.Entry {
	e := widget.NewMultiLineEntry()
	e.SetPlaceHolder(placeholder)
	e.Wrapping = fyne.TextWrapWord
	e.SetMinRowsVisible(3)
	return e
}

// ---------- create ----------

func (mv *mainView) showCreateDeployment() {
	ag := mv.currentAgent()
	agentID := ag.ID

	background(func() ([]models.AppTemplate, error) {
		return mv.app.api.ListTemplates(mv.jwt())
	}, func(templates []models.AppTemplate, err error) {
		if err != nil {
			// Templates are optional: a custom image still works.
			templates = nil
		}
		mv.createDialog(agentID, templates)
	})
}

func (mv *mainView) createDialog(agentID string, templates []models.AppTemplate) {
	options := []string{customImage}
	for _, t := range templates {
		options = append(options, t.Name)
	}

	name := widget.NewEntry()
	name.SetPlaceHolder("my-app (letters, digits, . _ -)")
	image := widget.NewEntry()
	image.SetPlaceHolder("nginx:alpine")
	ports := widget.NewEntry()
	ports.SetPlaceHolder("8080:80, 8443:443")
	env := multiline("KEY=value, OTHER=value")
	memory := widget.NewEntry()
	memory.SetPlaceHolder("512M, 1G (optional)")
	cpu := widget.NewEntry()
	cpu.SetPlaceHolder("cores (optional)")
	info := widget.NewLabel("")
	info.Wrapping = fyne.TextWrapWord

	var selected *models.AppTemplate
	source := widget.NewSelect(options, func(choice string) {
		selected = nil
		for i := range templates {
			if templates[i].Name == choice {
				selected = &templates[i]
			}
		}
		if selected == nil {
			image.Enable()
			image.SetText("")
			info.SetText("")
			ports.SetText("")
			env.SetText("")
			return
		}
		image.SetText(selected.Image)
		image.Disable()
		if name.Text == "" {
			name.SetText(selected.ID)
		}
		var ps []models.PortBinding
		for _, p := range selected.Ports {
			ps = append(ps, models.PortBinding{HostPort: p.Container, ContainerPort: p.Container})
		}
		ports.SetText(agent.FormatPorts(ps))
		env.SetText(envString(selected.Env))
		info.SetText(selected.Description)
	})
	source.SetSelected(customImage)

	items := []*widget.FormItem{
		widget.NewFormItem("Source", source),
		widget.NewFormItem("", info),
		widget.NewFormItem("Name", name),
		widget.NewFormItem("Image", image),
		widget.NewFormItem("Ports", ports),
		widget.NewFormItem("Env", env),
		widget.NewFormItem("Memory", memory),
		widget.NewFormItem("CPU", cpu),
	}

	d := dialog.NewForm("New deployment", "Deploy", "Cancel", items, func(ok bool) {
		if !ok {
			return
		}
		req, err := buildDeployRequest(selected, name.Text, image.Text, ports.Text, env.Text, memory.Text, cpu.Text)
		if err != nil {
			mv.app.showError(err)
			return
		}
		background(func() (*models.Deployment, error) {
			return mv.app.api.CreateDeployment(mv.jwt(), agentID, req)
		}, func(created *models.Deployment, err error) {
			if err != nil {
				if !mv.handleAuthError(err) {
					mv.app.showError(fmt.Errorf("Deploy: %s", cleanError(err)))
				}
				return
			}
			mv.selectedID = created.ID
			mv.reload(false)
		})
	}, mv.app.win)
	d.Resize(fyne.NewSize(560, 560))
	d.Show()
}

func buildDeployRequest(tpl *models.AppTemplate, name, image, ports, env, memory, cpu string) (models.DeployRequest, error) {
	req := models.DeployRequest{Name: strings.TrimSpace(name)}
	if req.Name == "" {
		return req, errors.New("name is required")
	}

	if tpl != nil {
		id := tpl.ID
		req.AppID = &id
	} else {
		img := strings.TrimSpace(image)
		if img == "" {
			return req, errors.New("image is required")
		}
		req.Image = &img
	}

	ps, err := agent.ParsePorts(ports)
	if err != nil {
		return req, err
	}
	req.Ports = ps
	req.Env = agent.ParseEnv(strings.ReplaceAll(env, "\n", ","))
	req.Memory = strings.TrimSpace(memory)

	if c := strings.TrimSpace(cpu); c != "" {
		n, err := strconv.Atoi(c)
		if err != nil || n < 0 {
			return req, errors.New("cpu must be a whole number of cores")
		}
		req.CPU = n
	}
	return req, nil
}

// ---------- edit ----------

func (mv *mainView) showEditDeployment(d models.Deployment) {
	name := widget.NewEntry()
	name.SetText(d.Name)
	image := widget.NewEntry()
	image.SetText(d.Image)
	ports := widget.NewEntry()
	ports.SetText(agent.FormatPorts(d.Ports))
	env := multiline("KEY=value, one per line or comma separated")
	env.SetText(strings.Join(d.Env, "\n"))

	agentNames := make([]string, len(mv.agents))
	for i, a := range mv.agents {
		agentNames[i] = agentLabel(a)
	}
	agentSel := widget.NewSelect(agentNames, nil)
	for i, a := range mv.agents {
		if a.ID == d.AgentID {
			agentSel.SetSelectedIndex(i)
		}
	}

	note := widget.NewLabel("Saving recreates the container with the new settings. Volumes keep their data.")
	note.Wrapping = fyne.TextWrapWord

	items := []*widget.FormItem{
		widget.NewFormItem("Name", name),
		widget.NewFormItem("Image", image),
		widget.NewFormItem("Ports", ports),
		widget.NewFormItem("Env", env),
		widget.NewFormItem("Agent", agentSel),
		widget.NewFormItem("", note),
	}

	dlg := dialog.NewForm("Edit "+d.Name, "Save", "Cancel", items, func(ok bool) {
		if !ok {
			return
		}
		ps, err := agent.ParsePorts(ports.Text)
		if err != nil {
			mv.app.showError(err)
			return
		}
		if ps == nil {
			ps = []models.PortBinding{}
		}
		envList := []string{}
		for _, line := range strings.FieldsFunc(env.Text, func(r rune) bool { return r == '\n' || r == ',' }) {
			if line = strings.TrimSpace(line); line != "" {
				envList = append(envList, line)
			}
		}
		n, img := strings.TrimSpace(name.Text), strings.TrimSpace(image.Text)
		req := models.UpdateDeploymentReq{Name: &n, Image: &img, Ports: ps, Env: envList}
		if i := agentSel.SelectedIndex(); i >= 0 && mv.agents[i].ID != d.AgentID {
			id := mv.agents[i].ID
			req.AgentID = &id
		}

		background(func() (*models.Deployment, error) {
			return mv.app.api.UpdateDeployment(mv.jwt(), d.ID, req)
		}, func(_ *models.Deployment, err error) {
			if err != nil {
				if !mv.handleAuthError(err) {
					mv.app.showError(fmt.Errorf("Save: %s", cleanError(err)))
				}
				return
			}
			mv.reload(false)
		})
	}, mv.app.win)
	dlg.Resize(fyne.NewSize(560, 480))
	dlg.Show()
}

// ---------- agents ----------

func (mv *mainView) showAddAgent() {
	var dlg dialog.Dialog

	local := widget.NewButton("Use this computer", func() {
		dlg.Hide()
		mv.registerLocalAgent()
	})
	local.Importance = widget.HighImportance
	remote := widget.NewButton("Install on a Linux server", func() {
		dlg.Hide()
		mv.remoteInstall()
	})

	body := container.NewVBox(
		widget.NewLabel("Agents run Docker containers for you."),
		local,
		widget.NewLabel("Runs mydeploy-agent here, using the local Docker."),
		widget.NewSeparator(),
		remote,
		widget.NewLabel("Creates a one-time install command (valid 15 minutes)."),
	)
	dlg = dialog.NewCustom("Add agent", "Close", body, mv.app.win)
	dlg.Show()
}

func (mv *mainView) registerLocalAgent() {
	nameEntry := widget.NewEntry()
	if host, err := os.Hostname(); err == nil {
		nameEntry.SetText(host)
	}

	dialog.ShowForm("Use this computer", "Register", "Cancel",
		[]*widget.FormItem{widget.NewFormItem("Agent name", nameEntry)},
		func(ok bool) {
			if !ok {
				return
			}
			name := strings.TrimSpace(nameEntry.Text)
			if name == "" {
				name = "agent"
			}
			machineID := mv.app.cfg.MachineID
			if machineID == "" || mv.app.cfg.AgentMode == "remote" {
				machineID = agent.GenerateMachineID()
			}

			type reg struct{ id, token string }
			background(func() (reg, error) {
				id, token, err := mv.app.api.RegisterAgent(mv.jwt(), name, machineID)
				return reg{id, token}, err
			}, func(r reg, err error) {
				if err != nil {
					if !mv.handleAuthError(err) {
						mv.app.showError(err)
					}
					return
				}
				cfg := mv.app.cfg
				cfg.AgentID, cfg.AgentToken, cfg.AgentName, cfg.MachineID = r.id, r.token, name, machineID
				cfg.AgentMode = ""
				if err := mv.app.saveConfig(); err != nil {
					mv.app.showError(err)
					return
				}
				if running, _ := daemon.IsRunning(); !running {
					if binary, err := daemon.FindAgentBinary(); err == nil {
						if err := daemon.StartAgent(binary); err != nil {
							mv.app.showError(fmt.Errorf("agent registered, but failed to start: %w", err))
						}
					} else {
						dialog.ShowInformation("Agent registered",
							"Install the mydeploy-agent binary (go build -o mydeploy-agent ./cmd/agent) next to this app or in PATH, then press \"Start local agent\".",
							mv.app.win)
					}
				}
				mv.updateDaemon()
				mv.loadAgents()
			})
		}, mv.app.win)
}

func (mv *mainView) remoteInstall() {
	nameEntry := widget.NewEntry()
	nameEntry.SetPlaceHolder("srv-01")
	binaryEntry := widget.NewEntry()
	binaryEntry.SetPlaceHolder("leave empty to use the server default")

	dialog.ShowForm("Install on a Linux server", "Create command", "Cancel",
		[]*widget.FormItem{
			widget.NewFormItem("Agent name", nameEntry),
			widget.NewFormItem("Agent binary URL", binaryEntry),
		},
		func(ok bool) {
			if !ok {
				return
			}
			name := strings.TrimSpace(nameEntry.Text)
			if name == "" {
				mv.app.showError(errors.New("agent name is required"))
				return
			}
			binaryURL := strings.TrimSpace(binaryEntry.Text)

			type result struct{ command, expires string }
			background(func() (result, error) {
				meta, err := mv.app.api.GetInstallMeta(mv.jwt())
				if err != nil {
					return result{}, err
				}
				serverURL := strings.TrimRight(strings.TrimSpace(meta.PublicURL), "/")
				if serverURL == "" {
					return result{}, errors.New("the server has no PUBLIC_URL configured")
				}
				if binaryURL == "" && strings.TrimSpace(meta.DefaultBinaryURL) == "" {
					return result{}, errors.New("the server has no AGENT_BINARY_URL; enter the agent binary URL")
				}
				token, expires, err := mv.app.api.CreateBootstrapToken(mv.jwt(), name)
				if err != nil {
					return result{}, err
				}
				installURL := serverURL + "/install/agent.sh?token=" + url.QueryEscape(token)
				if binaryURL != "" {
					installURL += "&binary_url=" + url.QueryEscape(binaryURL)
				}
				return result{command: fmt.Sprintf("curl -fsSL %q | sh", installURL), expires: expires}, nil
			}, func(r result, err error) {
				if err != nil {
					if !mv.handleAuthError(err) {
						mv.app.showError(err)
					}
					return
				}
				cmd := widget.NewMultiLineEntry()
				cmd.SetText(r.command)
				cmd.Wrapping = fyne.TextWrapBreak
				cmd.SetMinRowsVisible(4)
				copyBtn := widget.NewButton("Copy", func() {
					mv.app.win.Clipboard().SetContent(r.command)
				})
				body := container.NewVBox(
					widget.NewLabel("Run as root on the Linux (x86_64) server:"),
					cmd, copyBtn,
					widget.NewLabel("Expires: "+r.expires+". The new agent appears in the list after it connects."),
				)
				d := dialog.NewCustom("Install command", "Done", body, mv.app.win)
				d.Resize(fyne.NewSize(620, 300))
				d.SetOnClosed(mv.loadAgents)
				d.Show()
			})
		}, mv.app.win)
}
