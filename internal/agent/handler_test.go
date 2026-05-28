package agent

import "testing"

func TestValidateCreatePayloadAcceptsTemplateVolume(t *testing.T) {
	err := validateCreatePayload(CreatePayload{
		Name:  "postgres-1",
		Image: "postgres:16",
		Env: map[string]string{
			"POSTGRES_PASSWORD": "secret",
		},
		Ports: []PortBinding{
			{HostPort: 5432, ContainerPort: 5432},
		},
		Volumes: []VolumeBinding{
			{HostPath: "/var/lib/mydeploy/postgres-1/data", ContainerPath: "/var/lib/postgresql/data"},
		},
		Memory: "512M",
		CPU:    1,
	})
	if err != nil {
		t.Fatalf("expected payload to be valid: %v", err)
	}
}

func TestValidateCreatePayloadRejectsUnsafeHostPath(t *testing.T) {
	err := validateCreatePayload(CreatePayload{
		Name:  "postgres-1",
		Image: "postgres:16",
		Volumes: []VolumeBinding{
			{HostPath: "/etc", ContainerPath: "/host-etc"},
		},
	})
	if err == nil {
		t.Fatal("expected unsafe host path to be rejected")
	}
}

func TestValidateCreatePayloadRejectsInvalidHostPort(t *testing.T) {
	err := validateCreatePayload(CreatePayload{
		Name:  "nginx-1",
		Image: "nginx:latest",
		Ports: []PortBinding{
			{HostPort: 70000, ContainerPort: 80},
		},
	})
	if err == nil {
		t.Fatal("expected invalid host port to be rejected")
	}
}
