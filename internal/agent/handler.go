package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/netip"
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
)

type Handler struct {
	docker *client.Client
}

type ProgressFunc func(Progress)
type LogFunc func(LogChunk)

var (
	containerNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)
	envKeyPattern        = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func NewHandler(docker *client.Client) *Handler {
	return &Handler{docker: docker}
}

func (h *Handler) Handle(ctx context.Context, cmd Command, progressFunc ProgressFunc, logFunc LogFunc) Result {
	switch cmd.Type {
	case "create":
		return h.handleCreate(ctx, cmd, progressFunc)
	case "start":
		return h.handleStart(ctx, cmd)
	case "stop":
		return h.handleStop(ctx, cmd)
	case "inspect":
		return h.handleInspect(ctx, cmd)
	case "logs":
		return h.handleLogs(ctx, cmd, logFunc)
	case "remove":
		return h.handleRemove(ctx, cmd)
	default:
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "unknown command: " + cmd.Type}
	}
}

func (h *Handler) handleInspect(ctx context.Context, cmd Command) Result {
	var p ContainerPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}

	res, err := h.docker.ContainerInspect(ctx, p.ContainerID, client.ContainerInspectOptions{})
	if err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: err.Error()}
	}

	return Result{
		Type:        "result",
		ID:          cmd.ID,
		Success:     true,
		ContainerID: p.ContainerID,
		Status:      string(res.Container.State.Status),
	}
}

func (h *Handler) handleCreate(ctx context.Context, cmd Command, notify ProgressFunc) Result {
	var p CreatePayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}
	if err := validateCreatePayload(p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}

	// build env
	var env []string
	for k, v := range p.Env {
		env = append(env, k+"="+v)
	}

	// build ports
	exposedPorts := network.PortSet{}
	portBindings := network.PortMap{}
	for _, pb := range p.Ports {
		port, err := network.ParsePort(fmt.Sprintf("%d/tcp", pb.ContainerPort))
		if err != nil {
			continue
		}
		exposedPorts[port] = struct{}{}
		portBindings[port] = []network.PortBinding{
			{HostIP: netip.MustParseAddr("0.0.0.0"), HostPort: strconv.Itoa(pb.HostPort)},
		}
	}

	// build volumes
	var binds []string
	for _, vol := range p.Volumes {
		binds = append(binds, vol.HostPath+":"+vol.ContainerPath)
	}

	config := &container.Config{
		Image:        p.Image,
		Env:          env,
		ExposedPorts: exposedPorts,
	}

	hostConfig := &container.HostConfig{
		PortBindings:  portBindings,
		Binds:         binds,
		RestartPolicy: container.RestartPolicy{Name: "always"},
		Resources: container.Resources{
			Memory:   parseMemory(p.Memory),
			NanoCPUs: int64(p.CPU) * 1e9,
		},
	}

	// pull image
	log.Printf("pulling image %s...", p.Image)
	notify(Progress{
		Type:    "progress",
		ID:      cmd.ID,
		Message: fmt.Sprintf("pulling image %s...", p.Image),
	})
	pullReader, err := h.docker.ImagePull(ctx, p.Image, client.ImagePullOptions{})
	if err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "failed to pull image: " + err.Error()}
	}
	io.Copy(io.Discard, pullReader)
	pullReader.Close()
	log.Printf("image %s pulled", p.Image)

	notify(Progress{Type: "progress", ID: cmd.ID, Message: "Creating container..."})
	res, err := h.docker.ContainerCreate(ctx, client.ContainerCreateOptions{
		Name:       p.Name,
		Config:     config,
		HostConfig: hostConfig,
	})
	if err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: err.Error()}
	}

	// auto-start after create
	notify(Progress{Type: "progress", ID: cmd.ID, Message: "Starting container..."})
	if _, err := h.docker.ContainerStart(ctx, res.ID, client.ContainerStartOptions{}); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, ContainerID: res.ID, Error: "created but failed to start: " + err.Error()}
	}

	return Result{Type: "result", ID: cmd.ID, Success: true, ContainerID: res.ID}
}

func (h *Handler) handleStart(ctx context.Context, cmd Command) Result {
	var p ContainerPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}

	if _, err := h.docker.ContainerStart(ctx, p.ContainerID, client.ContainerStartOptions{}); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: err.Error()}
	}

	return Result{Type: "result", ID: cmd.ID, Success: true, ContainerID: p.ContainerID}
}

func (h *Handler) handleStop(ctx context.Context, cmd Command) Result {
	var p ContainerPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}

	if _, err := h.docker.ContainerStop(ctx, p.ContainerID, client.ContainerStopOptions{}); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: err.Error()}
	}

	return Result{Type: "result", ID: cmd.ID, Success: true, ContainerID: p.ContainerID}
}

func (h *Handler) handleRemove(ctx context.Context, cmd Command) Result {
	var p ContainerPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}

	if _, err := h.docker.ContainerRemove(ctx, p.ContainerID, client.ContainerRemoveOptions{Force: true}); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such container") {
			return Result{Type: "result", ID: cmd.ID, Success: true, ContainerID: p.ContainerID}
		}
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: err.Error()}
	}

	return Result{Type: "result", ID: cmd.ID, Success: true, ContainerID: p.ContainerID}
}

func (h *Handler) handleLogs(ctx context.Context, cmd Command, logFunc LogFunc) Result {
	var p ContainerPayload
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: "invalid payload: " + err.Error()}
	}
	reader, err := h.docker.ContainerLogs(ctx, p.ContainerID, client.ContainerLogsOptions{Follow: true, ShowStdout: true, ShowStderr: true, Tail: "100", Timestamps: true})
	if err != nil {
		logFunc(LogChunk{Type: "logs", ID: cmd.ID, Done: true, Error: err.Error()})
		return Result{Type: "result", ID: cmd.ID, Success: false, Error: err.Error()}
	}
	defer reader.Close()

	// Containers without a TTY multiplex stdout/stderr with 8-byte frame
	// headers; demultiplex them, otherwise pass the stream through.
	pr, pw := io.Pipe()
	go func() {
		var copyErr error
		inspect, inspectErr := h.docker.ContainerInspect(ctx, p.ContainerID, client.ContainerInspectOptions{})
		if inspectErr == nil && inspect.Container.Config != nil && inspect.Container.Config.Tty {
			_, copyErr = io.Copy(pw, reader)
		} else {
			_, copyErr = stdcopy.StdCopy(pw, pw, reader)
		}
		pw.CloseWithError(copyErr)
	}()

	scanner := bufio.NewScanner(pr)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		logFunc(LogChunk{Type: "logs", ID: cmd.ID, Data: scanner.Text()})
	}

	errText := ""
	if err := scanner.Err(); err != nil && ctx.Err() == nil {
		errText = err.Error()
	}
	logFunc(LogChunk{Type: "logs", ID: cmd.ID, Done: true, Error: errText})
	return Result{Type: "result", ID: cmd.ID, Success: true}
}

func parseMemory(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	s = strings.ToUpper(s)
	multiplier := int64(1)
	if strings.HasSuffix(s, "G") {
		multiplier = 1024 * 1024 * 1024
		s = strings.TrimSuffix(s, "G")
	} else if strings.HasSuffix(s, "M") {
		multiplier = 1024 * 1024
		s = strings.TrimSuffix(s, "M")
	}
	val, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return val * multiplier
}

func validateCreatePayload(p CreatePayload) error {
	if !containerNamePattern.MatchString(p.Name) {
		return errors.New("invalid container name")
	}
	if !validImageRef(p.Image) {
		return errors.New("invalid image")
	}
	for k := range p.Env {
		if !envKeyPattern.MatchString(k) {
			return fmt.Errorf("invalid env key: %s", k)
		}
	}
	for _, pb := range p.Ports {
		if pb.ContainerPort < 1 || pb.ContainerPort > 65535 {
			return fmt.Errorf("invalid container port: %d", pb.ContainerPort)
		}
		if pb.HostPort < 1 || pb.HostPort > 65535 {
			return fmt.Errorf("invalid host port: %d", pb.HostPort)
		}
	}
	for _, vol := range p.Volumes {
		if !validContainerPath(vol.ContainerPath) {
			return fmt.Errorf("invalid container path: %s", vol.ContainerPath)
		}
		if !validHostPath(vol.HostPath) {
			return fmt.Errorf("invalid host path: %s", vol.HostPath)
		}
	}
	if p.Memory != "" {
		mem := parseMemory(p.Memory)
		if mem <= 0 || mem > 64*1024*1024*1024 {
			return errors.New("invalid memory limit")
		}
	}
	if p.CPU < 0 || p.CPU > 64 {
		return errors.New("invalid cpu limit")
	}

	return nil
}

func validImageRef(image string) bool {
	image = strings.TrimSpace(image)
	if image == "" || len(image) > 255 {
		return false
	}
	return !strings.ContainsAny(image, " \t\r\n")
}

func validContainerPath(containerPath string) bool {
	containerPath = path.Clean(containerPath)
	return strings.HasPrefix(containerPath, "/") && containerPath != "/" && !strings.Contains(containerPath, "\x00")
}

func validHostPath(hostPath string) bool {
	hostPath = path.Clean(hostPath)
	if strings.Contains(hostPath, "\x00") {
		return false
	}
	return strings.HasPrefix(hostPath, "/var/lib/mydeploy/")
}
