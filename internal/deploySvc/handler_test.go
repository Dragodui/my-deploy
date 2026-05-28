package deploysvc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/dragodui/my-deploy/internal/shared/models"
	agentpb "github.com/dragodui/my-deploy/internal/shared/proto/agentpb/proto"
	"google.golang.org/grpc"
)

type fakeDeployService struct {
	deployment *models.Deployment
	listCalled bool
}

func (s *fakeDeployService) Create(context.Context, string, models.DeployRequest) (*models.Deployment, error) {
	return nil, nil
}

func (s *fakeDeployService) GetByID(context.Context, string) (*models.Deployment, error) {
	return s.deployment, nil
}

func (s *fakeDeployService) ListByAgent(context.Context, string) ([]models.Deployment, error) {
	s.listCalled = true
	return []models.Deployment{}, nil
}

func (s *fakeDeployService) UpdateStatus(context.Context, string, string) error { return nil }
func (s *fakeDeployService) UpdateContainerID(context.Context, string, string) error {
	return nil
}
func (s *fakeDeployService) Delete(context.Context, string, string) error { return nil }
func (s *fakeDeployService) GetProgress(context.Context, string) string   { return "" }
func (s *fakeDeployService) InspectDeployment(context.Context, string) (string, error) {
	return "", nil
}
func (s *fakeDeployService) Stop(context.Context, string, string) error  { return nil }
func (s *fakeDeployService) Start(context.Context, string, string) error { return nil }
func (s *fakeDeployService) Update(context.Context, string, string, models.UpdateDeploymentReq) (*models.Deployment, error) {
	return nil, nil
}

type fakeAgentClient struct {
	agentpb.AgentInternalClient
	agent *agentpb.GetAgentResponse
}

func (c fakeAgentClient) GetAgent(ctx context.Context, in *agentpb.GetAgentRequest, opts ...grpc.CallOption) (*agentpb.GetAgentResponse, error) {
	return c.agent, nil
}

func TestListByAgentRejectsForeignAgent(t *testing.T) {
	svc := &fakeDeployService{}
	handler := NewDeployHandler(svc, fakeAgentClient{
		agent: &agentpb.GetAgentResponse{Id: "agent-1", UserId: "other-user"},
	})

	req := httptest.NewRequest(http.MethodGet, "/api/deployments?agent_id=agent-1", nil)
	req.Header.Set("X-User-ID", "user-1")
	rr := httptest.NewRecorder()

	handler.ListByAgent(rr, req)

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d", rr.Code)
	}
	if svc.listCalled {
		t.Fatal("ListByAgent should not be called for a foreign agent")
	}
}

func TestGetByIDRejectsForeignDeployment(t *testing.T) {
	svc := &fakeDeployService{
		deployment: &models.Deployment{ID: "deploy-1", AgentID: "agent-1"},
	}
	handler := NewDeployHandler(svc, fakeAgentClient{
		agent: &agentpb.GetAgentResponse{Id: "agent-1", UserId: "other-user"},
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/deployments/{id}", handler.GetByID)

	req := httptest.NewRequest(http.MethodGet, "/api/deployments/deploy-1", nil)
	req.Header.Set("X-User-ID", "user-1")
	rr := httptest.NewRecorder()

	mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rr.Code)
	}
}

func TestGetByIDAllowsOwnedDeployment(t *testing.T) {
	svc := &fakeDeployService{
		deployment: &models.Deployment{ID: "deploy-1", AgentID: "agent-1", Status: "running"},
	}
	handler := NewDeployHandler(svc, fakeAgentClient{
		agent: &agentpb.GetAgentResponse{Id: "agent-1", UserId: "user-1"},
	})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/deployments/{id}", handler.GetByID)

	req := httptest.NewRequest(http.MethodGet, "/api/deployments/deploy-1", nil)
	req.Header.Set("X-User-ID", "user-1")
	rr := httptest.NewRecorder()

	mux.ServeHTTP(rr, req)

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
}
