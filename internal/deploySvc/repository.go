package deploysvc

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/dragodui/my-deploy/internal/shared/models"
)

type DeployRepository struct {
	db *sql.DB
}

func NewDeployRepository(db *sql.DB) *DeployRepository {
	return &DeployRepository{db}
}

const deploymentColumns = `id, agent_id, name, app_id, image, container_id, ports, volumes, env, memory, cpu, status, error, created_at`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanDeployment(row rowScanner) (*models.Deployment, error) {
	var d models.Deployment
	var portsJSON, volumesJSON, envJSON []byte

	if err := row.Scan(&d.ID, &d.AgentID, &d.Name, &d.AppID, &d.Image, &d.ContainerID,
		&portsJSON, &volumesJSON, &envJSON, &d.Memory, &d.CPU, &d.Status, &d.Error, &d.CreatedAt); err != nil {
		return nil, err
	}

	if err := json.Unmarshal(portsJSON, &d.Ports); err != nil {
		return nil, fmt.Errorf("decode ports: %w", err)
	}
	if err := json.Unmarshal(volumesJSON, &d.Volumes); err != nil {
		return nil, fmt.Errorf("decode volumes: %w", err)
	}
	if err := json.Unmarshal(envJSON, &d.Env); err != nil {
		return nil, fmt.Errorf("decode env: %w", err)
	}
	return &d, nil
}

func jsonOrEmpty[T any](v []T) ([]byte, error) {
	if v == nil {
		v = []T{}
	}
	return json.Marshal(v)
}

func (repo *DeployRepository) Create(ctx context.Context, d *models.Deployment) (*models.Deployment, error) {
	ports, err := jsonOrEmpty(d.Ports)
	if err != nil {
		return nil, err
	}
	volumes, err := jsonOrEmpty(d.Volumes)
	if err != nil {
		return nil, err
	}
	env, err := jsonOrEmpty(d.Env)
	if err != nil {
		return nil, err
	}

	status := d.Status
	if status == "" {
		status = "pending"
	}

	return scanDeployment(repo.db.QueryRowContext(ctx,
		`INSERT INTO deployments (agent_id, name, app_id, image, ports, volumes, env, memory, cpu, status)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		 RETURNING `+deploymentColumns,
		d.AgentID, d.Name, d.AppID, d.Image, ports, volumes, env, d.Memory, d.CPU, status,
	))
}

func (repo *DeployRepository) GetByID(ctx context.Context, id string) (*models.Deployment, error) {
	d, err := scanDeployment(repo.db.QueryRowContext(ctx,
		`SELECT `+deploymentColumns+` FROM deployments WHERE id = $1`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return d, err
}

func (repo *DeployRepository) ListByAgent(ctx context.Context, agentID string) ([]models.Deployment, error) {
	rows, err := repo.db.QueryContext(ctx,
		`SELECT `+deploymentColumns+` FROM deployments WHERE agent_id = $1 ORDER BY created_at`, agentID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	deployments := []models.Deployment{}
	for rows.Next() {
		d, err := scanDeployment(rows)
		if err != nil {
			return nil, err
		}
		deployments = append(deployments, *d)
	}

	return deployments, rows.Err()
}

func (repo *DeployRepository) Update(ctx context.Context, id string, params models.UpdateDeploymentReq) error {
	var setClauses []string
	var args []interface{}
	argIdx := 1

	if params.Name != nil {
		setClauses = append(setClauses, fmt.Sprintf("name = $%d", argIdx))
		args = append(args, *params.Name)
		argIdx++
	}
	if params.Image != nil {
		setClauses = append(setClauses, fmt.Sprintf("image = $%d", argIdx))
		args = append(args, *params.Image)
		argIdx++
	}
	if params.Ports != nil {
		portsJSON, err := json.Marshal(params.Ports)
		if err != nil {
			return err
		}
		setClauses = append(setClauses, fmt.Sprintf("ports = $%d", argIdx))
		args = append(args, portsJSON)
		argIdx++
	}
	if params.Env != nil {
		envJSON, err := json.Marshal(params.Env)
		if err != nil {
			return err
		}
		setClauses = append(setClauses, fmt.Sprintf("env = $%d", argIdx))
		args = append(args, envJSON)
		argIdx++
	}
	if params.AgentID != nil {
		setClauses = append(setClauses, fmt.Sprintf("agent_id = $%d", argIdx))
		args = append(args, *params.AgentID)
		argIdx++
	}

	if len(setClauses) == 0 {
		return nil
	}

	query := "UPDATE deployments SET " + strings.Join(setClauses, ", ") + fmt.Sprintf(" WHERE id = $%d", argIdx)
	args = append(args, id)

	_, err := repo.db.ExecContext(ctx, query, args...)
	return err
}

func (repo *DeployRepository) UpdateStatus(ctx context.Context, id, status string) error {
	_, err := repo.db.ExecContext(ctx, `UPDATE deployments SET status = $1 WHERE id = $2`, status, id)
	return err
}

// UpdateContainerID sets the container id; an empty id clears it.
func (repo *DeployRepository) UpdateContainerID(ctx context.Context, id, containerID string) error {
	var value any
	if containerID != "" {
		value = containerID
	}
	_, err := repo.db.ExecContext(ctx, `UPDATE deployments SET container_id = $1 WHERE id = $2`, value, id)
	return err
}

// SetResult records the outcome of an operation: status plus error text ("" on success).
func (repo *DeployRepository) SetResult(ctx context.Context, id, status, errText string) error {
	_, err := repo.db.ExecContext(ctx, `UPDATE deployments SET status = $1, error = $2 WHERE id = $3`, status, errText, id)
	return err
}

// MarkInterrupted fails deployments left in "deploying" by a previous process.
func (repo *DeployRepository) MarkInterrupted(ctx context.Context) (int64, error) {
	res, err := repo.db.ExecContext(ctx,
		`UPDATE deployments SET status = 'error', error = 'interrupted: deploy service restarted during the operation'
		 WHERE status = 'deploying'`)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (repo *DeployRepository) Delete(ctx context.Context, id string) error {
	_, err := repo.db.ExecContext(ctx, `DELETE FROM deployments WHERE id = $1`, id)
	return err
}
