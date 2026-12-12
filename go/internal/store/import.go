package store

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type snapshot struct {
	Version int `json:"version"`
	Users   []struct {
		ID           string `json:"id"`
		Username     string `json:"username"`
		PasswordHash string `json:"password_hash"`
		Role         string `json:"role"`
		Enabled      bool   `json:"enabled"`
	} `json:"users"`
	Hosts []struct {
		ID        string  `json:"id"`
		Name      string  `json:"name"`
		TokenHash *string `json:"token_hash"`
	} `json:"hosts"`
	Instances []struct {
		ID       string   `json:"id"`
		HostID   string   `json:"host_id"`
		LocalID  string   `json:"local_id"`
		Name     string   `json:"name"`
		Index    string   `json:"vm_index"`
		LastSeen *float64 `json:"last_seen"`
	} `json:"instances"`
	Grants []struct {
		UserID     string `json:"user_id"`
		InstanceID string `json:"instance_id"`
	} `json:"grants"`
	Audit []struct {
		ID       int64   `json:"id"`
		Occurred float64 `json:"occurred"`
		Actor    string  `json:"actor"`
		Action   string  `json:"action"`
		Target   string  `json:"target"`
	} `json:"audit"`
}

func epoch(value float64) time.Time {
	seconds := int64(value)
	return time.Unix(seconds, int64((value-float64(seconds))*1e9)).UTC()
}

func Import(ctx context.Context, db *pgxpool.Pool, source io.Reader) (map[string]int, error) {
	var data snapshot
	decoder := json.NewDecoder(source)
	if err := decoder.Decode(&data); err != nil {
		return nil, fmt.Errorf("读取迁移文件: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF || data.Version != 1 {
		return nil, fmt.Errorf("迁移文件格式或版本无效")
	}
	counts := map[string]int{
		"users": len(data.Users), "hosts": len(data.Hosts), "instances": len(data.Instances),
		"grants": len(data.Grants), "audit": len(data.Audit), "sessions": 0,
	}
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `LOCK TABLE users, hosts, instances, grants, sessions, audit IN ACCESS EXCLUSIVE MODE`); err != nil {
			return err
		}
		for _, table := range []string{"users", "hosts", "instances", "grants", "sessions", "audit"} {
			var existing int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&existing); err != nil {
				return err
			}
			if existing != 0 {
				return fmt.Errorf("目标表 %s 已有数据，请使用单独的空库", table)
			}
		}
		for _, row := range data.Users {
			if _, err := tx.Exec(ctx, `INSERT INTO users (id,username,password_hash,role,enabled) VALUES($1,$2,$3,$4,$5)`,
				row.ID, row.Username, row.PasswordHash, row.Role, row.Enabled); err != nil {
				return fmt.Errorf("导入用户: %w", err)
			}
		}
		for _, row := range data.Hosts {
			if _, err := tx.Exec(ctx, `INSERT INTO hosts (id,name,token_hash) VALUES($1,$2,$3)`, row.ID, row.Name, row.TokenHash); err != nil {
				return fmt.Errorf("导入主机: %w", err)
			}
		}
		for _, row := range data.Instances {
			var seen *time.Time
			if row.LastSeen != nil {
				value := epoch(*row.LastSeen)
				seen = &value
			}
			if _, err := tx.Exec(ctx, `INSERT INTO instances (id,host_id,local_id,name,vm_index,state,last_seen) VALUES($1,$2,$3,$4,$5,'unknown',$6)`,
				row.ID, row.HostID, row.LocalID, row.Name, row.Index, seen); err != nil {
				return fmt.Errorf("导入实例: %w", err)
			}
		}
		for _, row := range data.Grants {
			if _, err := tx.Exec(ctx, `INSERT INTO grants(user_id,instance_id) VALUES($1,$2)`, row.UserID, row.InstanceID); err != nil {
				return fmt.Errorf("导入授权: %w", err)
			}
		}
		for _, row := range data.Audit {
			if _, err := tx.Exec(ctx, `INSERT INTO audit(id,occurred,actor,action,target) VALUES($1,$2,$3,$4,$5)`,
				row.ID, epoch(row.Occurred), row.Actor, row.Action, row.Target); err != nil {
				return fmt.Errorf("导入审计: %w", err)
			}
		}
		if len(data.Audit) > 0 {
			if _, err := tx.Exec(ctx, `SELECT setval(pg_get_serial_sequence('audit','id'), (SELECT max(id) FROM audit))`); err != nil {
				return err
			}
		}
		for table, expected := range counts {
			var actual int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&actual); err != nil {
				return err
			}
			if actual != expected {
				return fmt.Errorf("目标表 %s 行数不一致", table)
			}
		}
		return nil
	})
	return counts, err
}
