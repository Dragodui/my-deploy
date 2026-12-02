package desktop

import (
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/dragodui/my-deploy/internal/agent"
	"github.com/dragodui/my-deploy/internal/shared/models"
)

func newTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	fa := test.NewTempApp(t)
	w := test.NewWindow(nil)
	w.Resize(fyne.NewSize(1100, 700))
	a := &App{fa: fa, win: w, cfg: &agent.LocalConfig{UserName: "u", URL: "http://127.0.0.1:1", AgentMode: "remote"}}
	a.api = agent.NewAPIClient(a.serverURL())
	return a
}

// Builds every screen offline to catch layout panics.
func TestViewsBuild(t *testing.T) {
	a := newTestApp(t)
	a.win.SetContent(a.loginView())

	mv := newMainView(a)
	defer mv.stop()
	a.win.SetContent(mv.content)

	cid := "c1"
	running := models.Deployment{ID: "d1", Name: "web", Image: "nginx", Status: "running", ContainerID: &cid,
		Ports: []models.PortBinding{{HostPort: 8080, ContainerPort: 80}}, Env: []string{"A=1"}, CreatedAt: time.Now()}
	failed := models.Deployment{ID: "d2", Name: "db", Image: "postgres", Status: "error", Error: "boom"}
	mv.deployments = []models.Deployment{running, failed}
	mv.list.Refresh()

	mv.details.show(&running)
	if mv.details.start.Disabled() == false || mv.details.stop.Disabled() {
		t.Error("running deployment: expected Start disabled and Stop enabled")
	}
	mv.details.show(&failed)
	if !mv.details.logs.Disabled() {
		t.Error("deployment without container: Logs should be disabled")
	}
	mv.details.clear()
}

func TestLogsWindowOpens(t *testing.T) {
	a := newTestApp(t)
	cid := "c1"
	a.showLogs(models.Deployment{ID: "d1", Name: "web", ContainerID: &cid})
	if n := len(a.fa.Driver().AllWindows()); n < 2 {
		t.Fatalf("logs window not opened, windows: %d", n)
	}
}

func TestBuildDeployRequest(t *testing.T) {
	req, err := buildDeployRequest(nil, " web ", "nginx", "8080:80", "A=1\nB=2", "512M", "2")
	if err != nil {
		t.Fatal(err)
	}
	if req.Name != "web" || *req.Image != "nginx" || len(req.Ports) != 1 || req.Env["B"] != "2" || req.CPU != 2 {
		t.Fatalf("unexpected request %+v", req)
	}

	tpl := &models.AppTemplate{ID: "redis", Image: "redis:7"}
	req, err = buildDeployRequest(tpl, "cache", "", "", "", "", "")
	if err != nil || req.AppID == nil || *req.AppID != "redis" || req.Image != nil {
		t.Fatalf("template request: %+v %v", req, err)
	}

	for _, bad := range [][]string{{"", "nginx", "", "", "", ""}, {"x", "", "", "", "", ""}, {"x", "nginx", "80", "", "", ""}, {"x", "nginx", "", "", "", "two"}} {
		if _, err := buildDeployRequest(nil, bad[0], bad[1], bad[2], bad[3], bad[4], bad[5]); err == nil {
			t.Errorf("expected error for %v", bad)
		}
	}
}
