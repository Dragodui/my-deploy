package deploysvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/dragodui/my-deploy/internal/shared/models"
	agentpb "github.com/dragodui/my-deploy/internal/shared/proto/agentpb/proto"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	agentCreateTimeout   = 10 * time.Minute
	agentCommandTimeout  = 30 * time.Second
	agentProgressTimeout = 5 * time.Second

	StatusDeploying = "deploying"
	StatusRunning   = "running"
	StatusExited    = "exited"
	StatusError     = "error"
)

var (
	ErrNotFound      = errors.New("deployment not found")
	ErrAgentNotFound = errors.New("agent not found")
	ErrAgentOffline  = errors.New("agent is offline")
	ErrBusy          = errors.New("deployment is being deployed, try again when it finishes")
	ErrNoContainer   = errors.New("deployment has no container")
)

// ValidationError is a bad request with a message for the user.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// AgentError is a failure reported by the agent itself.
type AgentError struct{ Msg string }

func (e *AgentError) Error() string { return "agent: " + e.Msg }

// Same rule the agent applies to container names.
var deployNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

type DeployRepo interface {
	Create(ctx context.Context, d *models.Deployment) (*models.Deployment, error)
	GetByID(ctx context.Context, id string) (*models.Deployment, error)
	ListByAgent(ctx context.Context, agentID string) ([]models.Deployment, error)
	UpdateContainerID(ctx context.Context, id, containerID string) error
	SetResult(ctx context.Context, id, status, errText string) error
	Update(ctx context.Context, id string, params models.UpdateDeploymentReq) error
	Delete(ctx context.Context, id string) error
	MarkInterrupted(ctx context.Context) (int64, error)
}

type TemplateGetter interface {
	Get(id string) (*models.AppTemplate, bool)
}

func mergeEnv(defaults, overrides map[string]string) map[string]string {
	merged := make(map[string]string, len(defaults)+len(overrides))
	maps.Copy(merged, defaults)
	maps.Copy(merged, overrides)
	return merged
}

// envList turns a map into sorted KEY=VALUE pairs.
func envList(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// envMap parses KEY=VALUE pairs.
func envMap(list []string) (map[string]string, error) {
	env := make(map[string]string, len(list))
	for _, item := range list {
		k, v, ok := strings.Cut(item, "=")
		k = strings.TrimSpace(k)
		if !ok || k == "" {
			return nil, &ValidationError{fmt.Sprintf("invalid env entry %q, expected KEY=VALUE", item)}
		}
		env[k] = v
	}
	return env, nil
}

type deployTask struct {
	cmdID   string
	agentID string
}

type DeployService struct {
	repo        DeployRepo
	agentClient agentpb.AgentInternalClient
	templates   TemplateGetter
	tasks       sync.Map // deployment id -> deployTask
}

func NewDeployService(repo DeployRepo, agentClient agentpb.AgentInternalClient, templates TemplateGetter) *DeployService {
	return &DeployService{repo: repo, agentClient: agentClient, templates: templates}
}

// RecoverInterrupted marks deployments that were in progress when the
// service stopped as failed (their progress lived only in memory).
func (svc *DeployService) RecoverInterrupted(ctx context.Context) error {
	n, err := svc.repo.MarkInterrupted(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		log.Printf("marked %d interrupted deployments as failed", n)
	}
	return nil
}

// ---------- access ----------

// checkAgent verifies that agentID belongs to userID.
func (svc *DeployService) checkAgent(ctx context.Context, userID, agentID string) error {
	if agentID == "" || userID == "" {
		return ErrAgentNotFound
	}
	ag, err := svc.agentClient.GetAgent(ctx, &agentpb.GetAgentRequest{Id: agentID})
	if status.Code(err) == codes.NotFound {
		return ErrAgentNotFound
	}
	if err != nil {
		return fmt.Errorf("agent lookup: %w", err)
	}
	if ag == nil || ag.UserId != userID {
		return ErrAgentNotFound
	}
	return nil
}

// owned loads a deployment that belongs to userID.
func (svc *DeployService) owned(ctx context.Context, userID, id string) (*models.Deployment, error) {
	d, err := svc.repo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if d == nil {
		return nil, ErrNotFound
	}
	if err := svc.checkAgent(ctx, userID, d.AgentID); err != nil {
		if errors.Is(err, ErrAgentNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return d, nil
}

// ---------- agent commands ----------

func containerPayload(containerID string) []byte {
	b, _ := json.Marshal(map[string]string{"container_id": containerID})
	return b
}

// run sends a command and treats an unsuccessful result as an error.
func (svc *DeployService) run(ctx context.Context, agentID, cmdType, cmdID string, payload []byte) (*agentpb.SendCommandResponse, error) {
	if cmdID == "" {
		cmdID = uuid.New().String()
	}
	res, err := svc.agentClient.SendCommand(ctx, &agentpb.SendCommandRequest{
		AgentId: agentID,
		Cmd:     &agentpb.Command{Type: cmdType, Id: cmdID, Payload: payload},
	})
	if status.Code(err) == codes.Unavailable {
		return nil, ErrAgentOffline
	}
	if err != nil {
		return nil, err
	}
	if !res.Success {
		return res, &AgentError{Msg: res.Error}
	}
	return res, nil
}

func (svc *DeployService) removeContainer(ctx context.Context, agentID, containerID string) error {
	ctx, cancel := context.WithTimeout(ctx, agentCommandTimeout)
	defer cancel()
	_, err := svc.run(ctx, agentID, "remove", "", containerPayload(containerID))
	return err
}

// ---------- create / redeploy ----------

// buildPayload turns a deployment request into the agent's create payload.
func (svc *DeployService) buildPayload(req models.DeployRequest) (*models.CreatePayload, error) {
	if !deployNamePattern.MatchString(req.Name) {
		return nil, &ValidationError{"name must start with a letter or digit and contain only letters, digits, '_', '.', '-' (max 128)"}
	}

	var tpl *models.AppTemplate
	if req.AppID != nil && *req.AppID != "" {
		var found bool
		tpl, found = svc.templates.Get(*req.AppID)
		if !found {
			return nil, &ValidationError{fmt.Sprintf("template %q not found", *req.AppID)}
		}
	}

	payload := models.CreatePayload{Name: req.Name}

	switch {
	case tpl != nil:
		payload.Image = tpl.Image
		payload.Env = mergeEnv(tpl.Env, req.Env)
	case req.Image != nil && strings.TrimSpace(*req.Image) != "":
		payload.Image = strings.TrimSpace(*req.Image)
		payload.Env = req.Env
	default:
		return nil, &ValidationError{"image or app_id is required"}
	}

	if tpl != nil && len(tpl.Ports) > 0 {
		for _, p := range tpl.Ports {
			hostPort := p.Container
			for _, pb := range req.Ports {
				if pb.ContainerPort == p.Container {
					hostPort = pb.HostPort
				}
			}
			payload.Ports = append(payload.Ports, models.PortBinding{HostPort: hostPort, ContainerPort: p.Container})
		}
	} else {
		payload.Ports = append(payload.Ports, req.Ports...)
	}

	if tpl != nil {
		for _, vol := range tpl.Volumes {
			payload.Volumes = append(payload.Volumes, models.VolumeBinding{
				HostPath:      fmt.Sprintf("/var/lib/mydeploy/%s/%s", req.Name, vol.Name),
				ContainerPath: vol.ContainerPath,
			})
		}
		if tpl.Resources != nil {
			payload.Memory = tpl.Resources.Memory
			payload.CPU = tpl.Resources.CPU
		}
	}
	if req.Memory != "" {
		payload.Memory = req.Memory
	}
	if req.CPU > 0 {
		payload.CPU = req.CPU
	}

	return &payload, nil
}

// payloadFromDeployment rebuilds the create payload from a stored deployment.
// Volumes keep their stored host paths, so renaming does not lose data.
func payloadFromDeployment(d *models.Deployment) (*models.CreatePayload, error) {
	env, err := envMap(d.Env)
	if err != nil {
		return nil, err
	}
	return &models.CreatePayload{
		Name:    d.Name,
		Image:   d.Image,
		Env:     env,
		Ports:   d.Ports,
		Volumes: d.Volumes,
		Memory:  d.Memory,
		CPU:     d.CPU,
	}, nil
}

// launch runs the deployment on the agent in the background. When
// oldContainerID is set, that container is removed from oldAgentID first.
func (svc *DeployService) launch(deployID, agentID string, payload *models.CreatePayload, oldAgentID, oldContainerID string) {
	cmdID := uuid.New().String()
	svc.tasks.Store(deployID, deployTask{cmdID: cmdID, agentID: agentID})

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), agentCreateTimeout)
		defer cancel()
		defer svc.tasks.Delete(deployID)

		fail := func(err error) {
			log.Printf("[ERROR] deployment %s: %v", deployID, err)
			if e := svc.repo.SetResult(ctx, deployID, StatusError, err.Error()); e != nil {
				log.Printf("[ERROR] deployment %s: save status: %v", deployID, e)
			}
		}

		if oldContainerID != "" {
			if err := svc.removeContainer(ctx, oldAgentID, oldContainerID); err != nil {
				fail(fmt.Errorf("remove old container: %w", err))
				return
			}
			if err := svc.repo.UpdateContainerID(ctx, deployID, ""); err != nil {
				fail(err)
				return
			}
		}

		payloadJSON, err := json.Marshal(payload)
		if err != nil {
			fail(err)
			return
		}

		res, err := svc.run(ctx, agentID, "create", cmdID, payloadJSON)
		if res != nil && res.ContainerId != "" {
			// Created but maybe not started: keep the id so it can be managed.
			_ = svc.repo.UpdateContainerID(ctx, deployID, res.ContainerId)
		}
		if err != nil {
			fail(err)
			return
		}
		if err := svc.repo.SetResult(ctx, deployID, StatusRunning, ""); err != nil {
			log.Printf("[ERROR] deployment %s: save status: %v", deployID, err)
		}
	}()
}

// Create stores a deployment and starts it on the agent.
func (svc *DeployService) Create(ctx context.Context, userID, agentID string, req models.DeployRequest) (*models.Deployment, error) {
	if err := svc.checkAgent(ctx, userID, agentID); err != nil {
		return nil, err
	}

	payload, err := svc.buildPayload(req)
	if err != nil {
		return nil, err
	}

	saved, err := svc.repo.Create(ctx, &models.Deployment{
		AgentID: agentID,
		Name:    payload.Name,
		AppID:   req.AppID,
		Image:   payload.Image,
		Ports:   payload.Ports,
		Volumes: payload.Volumes,
		Env:     envList(payload.Env),
		Memory:  payload.Memory,
		CPU:     payload.CPU,
		Status:  StatusDeploying,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to create deployment: %w", err)
	}

	svc.launch(saved.ID, agentID, payload, "", "")
	return saved, nil
}

// Update changes a deployment. If anything that affects the container
// changed, the container is recreated (on the new agent when moved).
func (svc *DeployService) Update(ctx context.Context, userID, id string, params models.UpdateDeploymentReq) (*models.Deployment, error) {
	d, err := svc.owned(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if d.Status == StatusDeploying {
		return nil, ErrBusy
	}

	next := *d
	if params.Name != nil {
		next.Name = strings.TrimSpace(*params.Name)
		if !deployNamePattern.MatchString(next.Name) {
			return nil, &ValidationError{"invalid name"}
		}
	}
	if params.Image != nil {
		next.Image = strings.TrimSpace(*params.Image)
		if next.Image == "" {
			return nil, &ValidationError{"image must not be empty"}
		}
	}
	if params.Ports != nil {
		next.Ports = params.Ports
	}
	if params.Env != nil {
		env, err := envMap(params.Env)
		if err != nil {
			return nil, err
		}
		next.Env = envList(env)
	}
	if params.AgentID != nil && *params.AgentID != d.AgentID {
		// Moving to another agent: it must belong to the same user.
		if err := svc.checkAgent(ctx, userID, *params.AgentID); err != nil {
			return nil, err
		}
		next.AgentID = *params.AgentID
	}

	changed := next.Name != d.Name || next.Image != d.Image || next.AgentID != d.AgentID ||
		!slices.Equal(next.Ports, d.Ports) || !slices.Equal(next.Env, d.Env)
	if !changed {
		return d, nil
	}

	payload, err := payloadFromDeployment(&next)
	if err != nil {
		return nil, err
	}

	normalized := models.UpdateDeploymentReq{
		Name:    &next.Name,
		Image:   &next.Image,
		Ports:   next.Ports,
		Env:     next.Env,
		AgentID: &next.AgentID,
	}
	if err := svc.repo.Update(ctx, id, normalized); err != nil {
		return nil, err
	}
	if err := svc.repo.SetResult(ctx, id, StatusDeploying, ""); err != nil {
		return nil, err
	}

	oldContainer := ""
	if d.ContainerID != nil {
		oldContainer = *d.ContainerID
	}
	svc.launch(id, next.AgentID, payload, d.AgentID, oldContainer)

	return svc.repo.GetByID(ctx, id)
}

// ---------- queries ----------

func (svc *DeployService) progress(ctx context.Context, deployID string) string {
	v, ok := svc.tasks.Load(deployID)
	if !ok {
		return ""
	}
	task := v.(deployTask)

	ctx, cancel := context.WithTimeout(ctx, agentProgressTimeout)
	defer cancel()
	res, err := svc.agentClient.GetProgress(ctx, &agentpb.GetProgressRequest{CmdId: task.cmdID, AgentId: task.agentID})
	if err != nil {
		return ""
	}
	return res.Progress
}

// Get returns a deployment with live progress or container state.
func (svc *DeployService) Get(ctx context.Context, userID, id string) (*models.Deployment, error) {
	d, err := svc.owned(ctx, userID, id)
	if err != nil {
		return nil, err
	}

	if d.Status == StatusDeploying {
		d.Progress = svc.progress(ctx, id)
	} else if d.ContainerID != nil && *d.ContainerID != "" {
		ictx, cancel := context.WithTimeout(ctx, agentCommandTimeout)
		res, err := svc.run(ictx, d.AgentID, "inspect", "", containerPayload(*d.ContainerID))
		cancel()
		if err == nil && res.Status != "" {
			d.Status = res.Status
		}
	}
	return d, nil
}

func (svc *DeployService) ListByAgent(ctx context.Context, userID, agentID string) ([]models.Deployment, error) {
	if err := svc.checkAgent(ctx, userID, agentID); err != nil {
		return nil, err
	}
	return svc.repo.ListByAgent(ctx, agentID)
}

// ---------- container actions ----------

func (svc *DeployService) containerAction(ctx context.Context, userID, id, action, newStatus string) error {
	d, err := svc.owned(ctx, userID, id)
	if err != nil {
		return err
	}
	if d.Status == StatusDeploying {
		return ErrBusy
	}
	if d.ContainerID == nil || *d.ContainerID == "" {
		return ErrNoContainer
	}

	ctx, cancel := context.WithTimeout(ctx, agentCommandTimeout)
	defer cancel()
	if _, err := svc.run(ctx, d.AgentID, action, "", containerPayload(*d.ContainerID)); err != nil {
		return err
	}
	return svc.repo.SetResult(ctx, id, newStatus, "")
}

func (svc *DeployService) Start(ctx context.Context, userID, id string) error {
	return svc.containerAction(ctx, userID, id, "start", StatusRunning)
}

func (svc *DeployService) Stop(ctx context.Context, userID, id string) error {
	return svc.containerAction(ctx, userID, id, "stop", StatusExited)
}

// Delete removes the container and the deployment. With force the record is
// removed even if the container could not be (e.g. the agent is gone).
func (svc *DeployService) Delete(ctx context.Context, userID, id string, force bool) error {
	d, err := svc.owned(ctx, userID, id)
	if err != nil {
		return err
	}
	if d.Status == StatusDeploying && !force {
		return ErrBusy
	}

	if d.ContainerID != nil && *d.ContainerID != "" {
		if err := svc.removeContainer(ctx, d.AgentID, *d.ContainerID); err != nil {
			if !force {
				return err
			}
			log.Printf("[WARN] deployment %s: container not removed (forced delete): %v", id, err)
		}
	}

	return svc.repo.Delete(ctx, id)
}

// ---------- logs ----------

// OpenLogs starts following the container logs. Cancel ctx to stop.
func (svc *DeployService) OpenLogs(ctx context.Context, userID, id string) (agentpb.AgentInternal_StreamLogsClient, error) {
	d, err := svc.owned(ctx, userID, id)
	if err != nil {
		return nil, err
	}
	if d.ContainerID == nil || *d.ContainerID == "" {
		return nil, ErrNoContainer
	}

	stream, err := svc.agentClient.StreamLogs(ctx, &agentpb.StreamLogsRequest{AgentId: d.AgentID, ContainerId: *d.ContainerID})
	if status.Code(err) == codes.Unavailable {
		return nil, ErrAgentOffline
	}
	return stream, err
}
