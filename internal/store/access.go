package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/nulad/taskagent/internal/model"
)

var ErrUserExists = errors.New("user already exists")

type Role string

const (
	Read  Role = "read"
	Write Role = "write"
	Admin Role = "admin"
)

const readableProjects = `(SELECT project_uuid FROM user_project_permissions WHERE user_id = ? AND can_read)`

// Hidden projects look absent. A known project with insufficient rights returns 403.
func (s *Store) RequireProject(ctx context.Context, project string, role Role) error {
	actor, ok := model.ActorFrom(ctx)
	if !ok {
		return ErrPermissionDenied
	}
	if actor.IsAdmin {
		return nil
	}
	var write, admin bool
	err := s.DB.QueryRowContext(ctx, `SELECT can_write, can_admin FROM user_project_permissions
        WHERE project_uuid = ? AND user_id = ? AND can_read`, project, actor.ID).Scan(&write, &admin)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if role == Read || role == Write && write || role == Admin && admin {
		return nil
	}
	return ErrPermissionDenied
}

func (s *Store) SetRole(ctx context.Context, project, name string, role Role) error {
	if err := s.RequireProject(ctx, project, Admin); err != nil {
		return err
	}
	if name == "" || (role != Read && role != Write && role != Admin && role != "none") {
		return ErrInvalidInput
	}
	if _, err := s.GetProject(ctx, project); err != nil {
		return err
	}
	user, err := s.GetUserByName(ctx, name)
	if err != nil {
		return err
	}
	if user.IsAdmin {
		return ErrInvalidInput
	}
	if role == "none" {
		_, err = s.DB.ExecContext(ctx, `DELETE FROM user_project_permissions WHERE project_uuid = ? AND user_id = ?`, project, user.ID)
	} else {
		_, err = s.DB.ExecContext(ctx, `INSERT INTO user_project_permissions (project_uuid,user_id,can_read,can_write,can_admin)
            VALUES (?,?,TRUE,?,?) ON CONFLICT(user_id,project_uuid) DO UPDATE SET
            can_read=TRUE, can_write=excluded.can_write, can_admin=excluded.can_admin`, project, user.ID, role != Read, role == Admin)
	}
	return err
}
