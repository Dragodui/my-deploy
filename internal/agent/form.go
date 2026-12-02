package agent

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/dragodui/my-deploy/internal/shared/models"
)

// ParsePorts parses "host:container, host:container".
func ParsePorts(s string) ([]models.PortBinding, error) {
	var ports []models.PortBinding
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		sides := strings.SplitN(part, ":", 2)
		if len(sides) != 2 {
			return nil, fmt.Errorf("invalid port format: %s (expected host:container)", part)
		}
		host, err := strconv.Atoi(strings.TrimSpace(sides[0]))
		if err != nil || host < 1 || host > 65535 {
			return nil, fmt.Errorf("invalid host port: %s", sides[0])
		}
		container, err := strconv.Atoi(strings.TrimSpace(sides[1]))
		if err != nil || container < 1 || container > 65535 {
			return nil, fmt.Errorf("invalid container port: %s", sides[1])
		}
		ports = append(ports, models.PortBinding{HostPort: host, ContainerPort: container})
	}
	return ports, nil
}

// FormatPorts is the inverse of ParsePorts.
func FormatPorts(ports []models.PortBinding) string {
	parts := make([]string, 0, len(ports))
	for _, p := range ports {
		parts = append(parts, fmt.Sprintf("%d:%d", p.HostPort, p.ContainerPort))
	}
	return strings.Join(parts, ", ")
}

// ParseEnv parses "KEY=VALUE, KEY2=VALUE2"; entries without "=" are ignored.
func ParseEnv(s string) map[string]string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	env := make(map[string]string)
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		kv := strings.SplitN(part, "=", 2)
		if len(kv) == 2 {
			env[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return env
}
