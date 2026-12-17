package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"notify-hub/internal/model"
)

// CreateApplication inserts a stable caller application.
func (s *SQLiteStore) CreateApplication(ctx context.Context, app *model.Application) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO applications (id, name, enabled, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)`,
		app.ID,
		app.Name,
		boolToInt(app.Enabled),
		formatTimestamp(app.CreatedAt),
		formatTimestamp(app.UpdatedAt),
	)
	return mapConstraintError(err)
}

// GetApplication fetches an application by ID.
func (s *SQLiteStore) GetApplication(ctx context.Context, id string) (*model.Application, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, enabled, created_at, updated_at
		FROM applications WHERE id = ?`, id)
	app, err := scanApplication(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get application: %w", err)
	}
	return app, nil
}

// ListApplications returns all applications ordered by name.
func (s *SQLiteStore) ListApplications(ctx context.Context) ([]model.Application, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, enabled, created_at, updated_at
		FROM applications ORDER BY name, id`)
	if err != nil {
		return nil, fmt.Errorf("list applications: %w", err)
	}
	defer rows.Close()

	items := make([]model.Application, 0)
	for rows.Next() {
		app, err := scanApplication(rows)
		if err != nil {
			return nil, fmt.Errorf("scan application: %w", err)
		}
		items = append(items, *app)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list applications: %w", err)
	}
	return items, nil
}

// UpdateApplication updates an application's name and enabled state.
func (s *SQLiteStore) UpdateApplication(ctx context.Context, app *model.Application) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE applications SET name = ?, enabled = ?, updated_at = ? WHERE id = ?`,
		app.Name,
		boolToInt(app.Enabled),
		formatTimestamp(app.UpdatedAt),
		app.ID,
	)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update application: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

func scanApplication(scanner interface{ Scan(dest ...any) error }) (*model.Application, error) {
	var (
		app       model.Application
		enabled   int
		createdAt string
		updatedAt string
	)
	if err := scanner.Scan(
		&app.ID,
		&app.Name,
		&enabled,
		&createdAt,
		&updatedAt,
	); err != nil {
		return nil, err
	}
	app.Enabled = enabled != 0
	app.CreatedAt = parseTimestamp(createdAt)
	app.UpdatedAt = parseTimestamp(updatedAt)
	return &app, nil
}
