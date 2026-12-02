# MyDeploy

```
       .
      ":"                 __  ___     ___           __
    ___:____     |"\/"|  /  |/  /_ __/ _ \___ ___  / /__  __ __
  ,'        `.    \  /  / /|_/ / // / // / -_) _ \/ / _ \/ // /
  |  O        \___/  | /_/  /_/\_, /____/\__/ .__/_/\___/\_, /
~^~^~^~^~^~^~^~^~^~^~^~       /___/        /_/          /___/
```

Self-hosted deployment platform. Deploy Docker containers to remote machines through a microservice backend and interactive TUI client.

## Architecture

The system consists of several microservices, each responsible for a specific domain. Communication is handled via HTTP (public API) and gRPC (internal service-to-service).

- **Gateway**: Single entry point, JWT validation, and request routing.
- **Auth Service**: User management, registration, and authentication.
- **Agent Service**: Manages connected agents via WebSockets.
- **Deploy Service**: Handles deployment logic and communicates with agents.
- **Template Service**: Provides application templates (Postgres, Redis, etc.).

## Development & Deployment

### Prerequisites

- **Go** 1.24+
- **Docker** & **Docker Compose**
- **Kubernetes** (Minikube recommended for local testing)
- **Helm** (for K8s deployment)

### Local Development (Docker Compose)

The easiest way to start all services and databases:

```bash
docker compose up --build
```

The Gateway will be available at `http://localhost:8080`. Optional variables:
`JWT_SECRET`, `PUBLIC_URL`, `AGENT_BINARY_URL` (needed only for the remote
installer) and `GATEWAY_PORT`.

### Deployments API notes

- `PATCH /api/deployments/{id}` updates name, image, ports, env or `agent_id`
  (moving to another of your agents) and recreates the container when anything
  changed. Volumes keep their host paths.
- `DELETE /api/deployments/{id}` removes the container first. If the agent is
  offline the call fails with `503`; add `?force=true` to delete the record
  anyway (the container stays on the server).
- Logs stream over `GET /ws/logs/{id}` (JWT in the `Authorization` header).
- Failures are stored in the deployment's `error` field.

### Remote Agent Install

Remote agent install currently supports Linux servers only and uses a short-lived bootstrap token.

1. Log in locally with `mydeploy`.
2. Generate a one-line installer command:

```bash
mydeploy agent-install-command \
  --name srv-01
```

3. Run the printed `curl -fsSL ... | sh` command on the remote Linux server as `root`.

The installer will:

- download `mydeploy-agent`
- exchange the bootstrap token for a permanent agent token
- write `/root/.mydeploy/config.json`
- install and start a `systemd` service named `mydeploy-agent`

Current constraints:

- Remote install is supported only for Linux servers.
- The remote installer currently targets Linux `x86_64`/`amd64`.
- The remote host must expose `systemd`, `curl`, `install`, and Docker access for the agent process.
- The gateway must be configured with `PUBLIC_URL` and `AGENT_BINARY_URL`.

Optional overrides:

```bash
mydeploy agent-install-command \
  --name srv-01 \
  --public-url https://api.example.com \
  --binary-url https://downloads.example.com/mydeploy-agent-linux-amd64
```

Use them only if you intentionally want to override the server defaults.

Recommended next step for production convenience:

- Publish versioned agent binaries for `linux/amd64` and `linux/arm64`.
- Add package-based install paths (`.deb`/`.rpm`) or a dedicated download endpoint.
- Add bootstrap token cleanup / revocation policies in the agent service.

### Desktop app

A graphical client (Fyne) with the same features as the TUI: sign in or
register, choose or add an agent (this computer or a remote Linux server),
list deployments with live status, deploy from a template or a custom image,
start/stop/edit/delete, and follow logs.

```bash
make run-desktop          # builds mydeploy-agent and mydeploy-desktop into bin/
```

It shares `~/.mydeploy/config.json` with the CLI. Building needs cgo and the
OpenGL/X11 development headers (Debian/Ubuntu: `sudo apt install gcc libgl1-mesa-dev xorg-dev libwayland-dev libxkbcommon-dev`;
Arch: `mesa libxcursor libxrandr libxinerama libxi wayland libxkbcommon`). The first build takes a few minutes.

### Kubernetes Deployment (Minikube)

To deploy the full stack into a local Kubernetes cluster:

1. **Start Minikube & Enable Ingress:**
   ```bash
   minikube start
   minikube addons enable ingress
   ```

2. **Build and Load Images:**
   ```bash
   make docker-build-all
   minikube image load my-registry/auth-service:v1.0.2
   minikube image load my-registry/agent-service:v1.0.2
   minikube image load my-registry/deploy-service:v1.0.2
   minikube image load my-registry/template-service:v1.0.2
   minikube image load my-registry/gateway-service:v1.0.2
   ```

3. **Install via Helm:**
   ```bash
   make k8s-install
   ```

4. **Access the API:**
   Run `minikube tunnel` in a separate terminal and add the following to your `hosts` file:
   ```text
   127.0.0.1 api.my-deploy.local
   ```

## Makefile Commands

| Command | Description |
|---------|-------------|
| `make build` | Build the CLI, agent and desktop app to `bin/` |
| `make run-desktop` | Build and start the desktop app |
| `make docker-build-all` | Build all Docker images (v1.0.2) |
| `make k8s-install` | Install/Setup everything in Kubernetes |
| `make k8s-status` | Check status of Pods, Services, and Ingress |
| `make k8s-restart` | Restart all deployments to apply changes |
| `make k8s-uninstall` | Remove all resources from the cluster |

## Database Migrations

Upon startup, each service applies the `.sql` files from its migration directory that are not yet recorded in its `schema_migrations` table (each file once, in a transaction):

- **Auth**: `migrations/auth/` -> `auth_db`
- **Agent**: `migrations/agent/` -> `agent_db`
- **Deploy**: `migrations/deploy/` -> `deploy_db`

## API Testing

You can test the API using `curl` or Postman. 

**Health Check:**
```bash
curl -i http://api.my-deploy.local/health
```

**Registration (Sign-Up):**
```bash
curl -X POST http://api.my-deploy.local/api/auth/sign-up \
     -H "Content-Type: application/json" \
     -d '{"email":"user@example.com", "password":"securepassword"}'
```

## Tech Stack

- **Backend**: Go (stdlib `net/http`, `gRPC`, `WebSockets`)
- **Database**: PostgreSQL 16
- **Orchestration**: Kubernetes (Helm) / Docker Compose
- **CLI**: Bubble Tea (TUI)
- **Security**: JWT Authentication
