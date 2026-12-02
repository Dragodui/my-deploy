package agentsvc

import (
	"context"
	"encoding/json"

	"github.com/dragodui/my-deploy/internal/agent"
	agentpb "github.com/dragodui/my-deploy/internal/shared/proto/agentpb/proto"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type AgentGRPCServer struct {
	agentpb.UnimplementedAgentInternalServer
	Registry *AgentRegistry
	Repo     *AgentRepository
}

func (s *AgentGRPCServer) IsConnected(ctx context.Context, req *agentpb.IsConnectedRequest) (*agentpb.IsConnectedResponse, error) {
	_, ok := s.Registry.Get(req.AgentId)

	return &agentpb.IsConnectedResponse{IsConnected: ok}, nil
}

func (s *AgentGRPCServer) SendCommand(ctx context.Context, req *agentpb.SendCommandRequest) (*agentpb.SendCommandResponse, error) {
	ac, ok := s.Registry.Get(req.AgentId)
	if !ok {
		return nil, status.Error(codes.Unavailable, "agent not connected")
	}
	res, err := ac.SendCommand(ctx, agent.Command{
		Type:    req.Cmd.Type,
		ID:      req.Cmd.Id,
		Payload: req.Cmd.Payload,
	})
	if err != nil {
		return nil, status.Error(codes.DeadlineExceeded, err.Error())
	}
	return &agentpb.SendCommandResponse{
		Id:          res.ID,
		Success:     res.Success,
		ContainerId: res.ContainerID,
		Error:       res.Error,
		Status:      res.Status,
	}, nil
}

func (s *AgentGRPCServer) GetAgent(ctx context.Context, req *agentpb.GetAgentRequest) (*agentpb.GetAgentResponse, error) {
	ag, err := s.Repo.GetByID(ctx, req.Id)
	if err != nil {
		return nil, err
	}
	if ag == nil {
		return nil, status.Error(codes.NotFound, "agent not found")
	}
	return &agentpb.GetAgentResponse{
		Id:        ag.ID,
		UserId:    ag.UserID,
		Token:     ag.Token,
		Name:      ag.Name,
		MachineId: ag.MachineID,
	}, nil
}

// StreamLogs follows container logs on the agent until the caller goes away,
// the container stops logging or the agent disconnects.
func (s *AgentGRPCServer) StreamLogs(req *agentpb.StreamLogsRequest, stream agentpb.AgentInternal_StreamLogsServer) error {
	ac, ok := s.Registry.Get(req.AgentId)
	if !ok {
		return status.Error(codes.Unavailable, "agent not connected")
	}

	cmdID := uuid.New().String()
	payload, _ := json.Marshal(agent.ContainerPayload{ContainerID: req.ContainerId})

	// Subscribe first so the first lines are not lost.
	logsChan := ac.SubscribeLogs(cmdID)
	defer ac.UnsubscribeLogs(cmdID)

	if err := ac.SendNoWait(agent.Command{Type: "logs", ID: cmdID, Payload: payload}); err != nil {
		return status.Error(codes.Unavailable, "failed to reach agent")
	}
	// Tell the agent to stop following when we are done.
	defer func() {
		cancelPayload, _ := json.Marshal(agent.CancelPayload{CommandID: cmdID})
		_ = ac.SendNoWait(agent.Command{Type: "cancel", ID: uuid.New().String(), Payload: cancelPayload})
	}()

	ctx := stream.Context()
	for {
		select {
		case <-ctx.Done():
			return nil
		case chunk, ok := <-logsChan:
			if !ok {
				return nil
			}
			if err := stream.Send(&agentpb.StreamLogsResponse{
				Data:  chunk.Data,
				Done:  chunk.Done,
				Error: chunk.Error,
			}); err != nil {
				return err
			}
			if chunk.Done {
				return nil
			}
		}
	}
}

func (s *AgentGRPCServer) GetProgress(ctx context.Context, req *agentpb.GetProgressRequest) (*agentpb.GetProgressResponse, error) {
	ac, ok := s.Registry.Get(req.AgentId)
	if !ok {
		return nil, status.Error(codes.NotFound, "agent not connected")
	}

	progress := ac.GetProgress(req.CmdId)
	return &agentpb.GetProgressResponse{
		Progress: progress,
	}, nil
}
