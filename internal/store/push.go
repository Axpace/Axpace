package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv/push"
)

// PushConfigValidator optionally validates a PushConfig URL before it is saved.
type PushConfigValidator func(cfg *a2a.PushConfig) error

// PushConfigs returns a SQLite-backed push.ConfigStore scoped to one space.
func (d *DB) PushConfigs(agent string, validate PushConfigValidator) push.ConfigStore {
	return &pushStore{d: d, agent: agent, validate: validate}
}

type pushStore struct {
	d        *DB
	agent    string
	validate PushConfigValidator
}

var _ push.ConfigStore = (*pushStore)(nil)

func (p *pushStore) Save(ctx context.Context, taskID a2a.TaskID, cfg *a2a.PushConfig) (*a2a.PushConfig, error) {
	if cfg == nil {
		return nil, fmt.Errorf("push config가 비어 있습니다: %w", a2a.ErrInvalidParams)
	}
	if p.validate != nil {
		if err := p.validate(cfg); err != nil {
			return nil, fmt.Errorf("%v: %w", err, a2a.ErrInvalidParams)
		}
	}
	cp := *cfg
	cp.TaskID = taskID
	if cp.ID == "" {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err != nil {
			return nil, err
		}
		cp.ID = hex.EncodeToString(b)
	}
	data, err := json.Marshal(&cp)
	if err != nil {
		return nil, err
	}
	_, err = p.d.db.ExecContext(ctx, `INSERT INTO push_configs (agent, task_id, config_id, data, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(agent, task_id, config_id) DO UPDATE SET data = excluded.data`,
		p.agent, string(taskID), cp.ID, data, p.d.now().UnixNano())
	if err != nil {
		return nil, err
	}
	return &cp, nil
}

func (p *pushStore) Get(ctx context.Context, taskID a2a.TaskID, configID string) (*a2a.PushConfig, error) {
	var data []byte
	err := p.d.db.QueryRowContext(ctx, `SELECT data FROM push_configs WHERE agent = ? AND task_id = ? AND config_id = ?`,
		p.agent, string(taskID), configID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, push.ErrPushConfigNotFound
	}
	if err != nil {
		return nil, err
	}
	var cfg a2a.PushConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (p *pushStore) List(ctx context.Context, taskID a2a.TaskID) ([]*a2a.PushConfig, error) {
	rows, err := p.d.db.QueryContext(ctx, `SELECT data FROM push_configs WHERE agent = ? AND task_id = ? ORDER BY created_at`,
		p.agent, string(taskID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*a2a.PushConfig{}
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var cfg a2a.PushConfig
		if err := json.Unmarshal(data, &cfg); err != nil {
			return nil, err
		}
		out = append(out, &cfg)
	}
	return out, rows.Err()
}

func (p *pushStore) Delete(ctx context.Context, taskID a2a.TaskID, configID string) error {
	res, err := p.d.db.ExecContext(ctx, `DELETE FROM push_configs WHERE agent = ? AND task_id = ? AND config_id = ?`,
		p.agent, string(taskID), configID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return push.ErrPushConfigNotFound
	}
	return nil
}

func (p *pushStore) DeleteAll(ctx context.Context, taskID a2a.TaskID) error {
	_, err := p.d.db.ExecContext(ctx, `DELETE FROM push_configs WHERE agent = ? AND task_id = ?`,
		p.agent, string(taskID))
	return err
}
