package deploysvc

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/dragodui/my-deploy/internal/shared/models"
	agentpb "github.com/dragodui/my-deploy/internal/shared/proto/agentpb/proto"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ---------- fakes ----------

type fakeRepo struct {
	mu      sync.Mutex
	items   map[string]*models.Deployment
	updates []models.UpdateDeploymentReq
}

func newFakeRepo(ds ...*models.Deployment) *fakeRepo {
	r := &fakeRepo{items: map[string]*models.Deployment{}}
	for _, d := range ds {
		r.items[d.ID] = d
	}
	return r
}

func (r *fakeRepo) get(id string) *models.Deployment {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.items[id]; ok {
		c := *d
		return &c
	}
	return nil
}

func (r *fakeRepo) Create(_ context.Context, d *models.Deployment) (*models.Deployment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := *d
	c.ID = "new"
	r.items[c.ID] = &c
	out := c
	return &out, nil
}

func (r *fakeRepo) GetByID(_ context.Context, id string) (*models.Deployment, error) {
	return r.get(id), nil
}

func (r *fakeRepo) ListByAgent(_ context.Context, agentID string) ([]models.Deployment, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []models.Deployment
	for _, d := range r.items {
		if d.AgentID == agentID {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (r *fakeRepo) UpdateContainerID(_ context.Context, id, containerID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if containerID == "" {
		r.items[id].ContainerID = nil
	} else {
		r.items[id].ContainerID = &containerID
	}
	return nil
}

func (r *fakeRepo) SetResult(_ context.Context, id, st, errText string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.items[id].Status = st
	r.items[id].Error = errText
	return nil
}

func (r *fakeRepo) Update(_ context.Context, id string, p models.UpdateDeploymentReq) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.updates = append(r.updates, p)
	d := r.items[id]
	if p.Name != nil {
		d.Name = *p.Name
	}
	if p.Image != nil {
		d.Image = *p.Image
	}
	if p.Ports != nil {
		d.Ports = p.Ports
	}
	if p.Env != nil {
		d.Env = p.Env
	}
	if p.AgentID != nil {
		d.AgentID = *p.AgentID
	}
	return nil
}

func (r *fakeRepo) Delete(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, id)
	return nil
}

func (r *fakeRepo) MarkInterrupted(context.Context) (int64, error) { return 0, nil }

type fakeAgents struct {
	agentpb.AgentInternalClient
	owners  map[string]string // agent id -> user id
	offline bool
	fail    string // agent reports failure with this message

	mu   sync.Mutex
	cmds []string
}

func (a *fakeAgents) GetAgent(_ context.Context, in *agentpb.GetAgentRequest, _ ...grpc.CallOption) (*agentpb.GetAgentResponse, error) {
	owner, ok := a.owners[in.Id]
	if !ok {
		return nil, status.Error(codes.NotFound, "agent not found")
	}
	return &agentpb.GetAgentResponse{Id: in.Id, UserId: owner}, nil
}

func (a *fakeAgents) SendCommand(_ context.Context, in *agentpb.SendCommandRequest, _ ...grpc.CallOption) (*agentpb.SendCommandResponse, error) {
	a.mu.Lock()
	a.cmds = append(a.cmds, in.AgentId+":"+in.Cmd.Type)
	a.mu.Unlock()
	if a.offline {
		return nil, status.Error(codes.Unavailable, "agent not connected")
	}
	if a.fail != "" {
		return &agentpb.SendCommandResponse{Id: in.Cmd.Id, Success: false, Error: a.fail}, nil
	}
	return &agentpb.SendCommandResponse{Id: in.Cmd.Id, Success: true, ContainerId: "c-new", Status: "running"}, nil
}

func (a *fakeAgents) commands() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.cmds...)
}

type noTemplates struct{}

func (noTemplates) Get(string) (*models.AppTemplate, bool) { return nil, false }

func strp(s string) *string { return &s }

func deployment() *models.Deployment {
	return &models.Deployment{
		ID: "d1", AgentID: "agent-1", Name: "web", Image: "nginx:1",
		ContainerID: strp("c-old"), Status: StatusRunning, Env: []string{"A=1"},
	}
}

func waitStatus(t *testing.T, repo *fakeRepo, id, want string) *models.Deployment {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if d := repo.get(id); d != nil && d.Status == want {
			return d
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("status did not become %q, got %+v", want, repo.get(id))
	return nil
}

// ---------- service ----------

func TestGetRejectsForeignDeployment(t *testing.T) {
	svc := NewDeployService(newFakeRepo(deployment()), &fakeAgents{owners: map[string]string{"agent-1": "other"}}, noTemplates{})
	if _, err := svc.Get(context.Background(), "user-1", "d1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}

func TestListRejectsForeignAgent(t *testing.T) {
	svc := NewDeployService(newFakeRepo(), &fakeAgents{owners: map[string]string{"agent-1": "other"}}, noTemplates{})
	if _, err := svc.ListByAgent(context.Background(), "user-1", "agent-1"); !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("expected ErrAgentNotFound, got %v", err)
	}
}

func TestUpdateRejectsMovingToForeignAgent(t *testing.T) {
	repo := newFakeRepo(deployment())
	agents := &fakeAgents{owners: map[string]string{"agent-1": "user-1", "agent-2": "other"}}
	svc := NewDeployService(repo, agents, noTemplates{})

	_, err := svc.Update(context.Background(), "user-1", "d1", models.UpdateDeploymentReq{AgentID: strp("agent-2")})
	if !errors.Is(err, ErrAgentNotFound) {
		t.Fatalf("expected ErrAgentNotFound, got %v", err)
	}
	if got := repo.get("d1").AgentID; got != "agent-1" {
		t.Fatalf("agent changed to %s", got)
	}
}

func TestUpdateRecreatesContainer(t *testing.T) {
	repo := newFakeRepo(deployment())
	agents := &fakeAgents{owners: map[string]string{"agent-1": "user-1"}}
	svc := NewDeployService(repo, agents, noTemplates{})

	if _, err := svc.Update(context.Background(), "user-1", "d1", models.UpdateDeploymentReq{Image: strp("nginx:2")}); err != nil {
		t.Fatal(err)
	}
	d := waitStatus(t, repo, "d1", StatusRunning)
	if d.Image != "nginx:2" || d.ContainerID == nil || *d.ContainerID != "c-new" {
		t.Fatalf("not redeployed: %+v", d)
	}
	cmds := agents.commands()
	if len(cmds) != 2 || cmds[0] != "agent-1:remove" || cmds[1] != "agent-1:create" {
		t.Fatalf("unexpected commands %v", cmds)
	}
}

func TestUpdateWithoutChangesDoesNothing(t *testing.T) {
	repo := newFakeRepo(deployment())
	agents := &fakeAgents{owners: map[string]string{"agent-1": "user-1"}}
	svc := NewDeployService(repo, agents, noTemplates{})

	if _, err := svc.Update(context.Background(), "user-1", "d1", models.UpdateDeploymentReq{Env: []string{"A=1"}}); err != nil {
		t.Fatal(err)
	}
	if len(agents.commands()) != 0 || len(repo.updates) != 0 {
		t.Fatalf("expected no changes, got commands %v updates %v", agents.commands(), repo.updates)
	}
}

func TestStopReportsAgentFailure(t *testing.T) {
	repo := newFakeRepo(deployment())
	agents := &fakeAgents{owners: map[string]string{"agent-1": "user-1"}, fail: "boom"}
	svc := NewDeployService(repo, agents, noTemplates{})

	var aErr *AgentError
	if err := svc.Stop(context.Background(), "user-1", "d1"); !errors.As(err, &aErr) {
		t.Fatalf("expected AgentError, got %v", err)
	}
	if got := repo.get("d1").Status; got != StatusRunning {
		t.Fatalf("status changed to %s despite failure", got)
	}
}

func TestDeleteOfflineAgent(t *testing.T) {
	repo := newFakeRepo(deployment())
	agents := &fakeAgents{owners: map[string]string{"agent-1": "user-1"}, offline: true}
	svc := NewDeployService(repo, agents, noTemplates{})

	if err := svc.Delete(context.Background(), "user-1", "d1", false); !errors.Is(err, ErrAgentOffline) {
		t.Fatalf("expected ErrAgentOffline, got %v", err)
	}
	if repo.get("d1") == nil {
		t.Fatal("deployment deleted although container was not removed")
	}
	if err := svc.Delete(context.Background(), "user-1", "d1", true); err != nil {
		t.Fatalf("forced delete: %v", err)
	}
	if repo.get("d1") != nil {
		t.Fatal("forced delete kept the deployment")
	}
}

func TestCreateFailureIsRecorded(t *testing.T) {
	repo := newFakeRepo()
	agents := &fakeAgents{owners: map[string]string{"agent-1": "user-1"}, fail: "pull failed"}
	svc := NewDeployService(repo, agents, noTemplates{})

	d, err := svc.Create(context.Background(), "user-1", "agent-1", models.DeployRequest{Name: "web", Image: strp("nginx")})
	if err != nil {
		t.Fatal(err)
	}
	got := waitStatus(t, repo, d.ID, StatusError)
	if got.Error == "" {
		t.Fatal("error message not stored")
	}
}

func TestCreateValidatesName(t *testing.T) {
	svc := NewDeployService(newFakeRepo(), &fakeAgents{owners: map[string]string{"agent-1": "user-1"}}, noTemplates{})
	_, err := svc.Create(context.Background(), "user-1", "agent-1", models.DeployRequest{Name: "bad name", Image: strp("nginx")})
	var vErr *ValidationError
	if !errors.As(err, &vErr) {
		t.Fatalf("expected ValidationError, got %v", err)
	}
}

// ---------- handler ----------

func TestHandlerMapsErrors(t *testing.T) {
	repo := newFakeRepo(deployment())
	svc := NewDeployService(repo, &fakeAgents{owners: map[string]string{"agent-1": "other"}}, noTemplates{})
	handler := NewDeployHandler(svc)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/deployments/{id}", handler.GetByID)
	mux.HandleFunc("GET /api/deployments", handler.ListByAgent)

	cases := []struct {
		url    string
		user   string
		status int
	}{
		{"/api/deployments/d1", "user-1", http.StatusNotFound},
		{"/api/deployments?agent_id=agent-1", "user-1", http.StatusNotFound},
		{"/api/deployments/d1", "", http.StatusUnauthorized},
		{"/api/deployments/d1", "other", http.StatusOK},
	}
	for _, c := range cases {
		req := httptest.NewRequest(http.MethodGet, c.url, nil)
		if c.user != "" {
			req.Header.Set("X-User-ID", c.user)
		}
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code != c.status {
			t.Errorf("%s as %q: expected %d, got %d (%s)", c.url, c.user, c.status, rr.Code, rr.Body.String())
		}
	}
}
