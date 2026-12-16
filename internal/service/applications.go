package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"notify-hub/internal/model"
	"notify-hub/internal/store"
)

const maxApplicationNameRunes = 100

// ApplicationInput describes an application create or rename request.
type ApplicationInput struct {
	Name string
}

// ListApplications returns all applications ordered by name.
func (s *Service) ListApplications(ctx context.Context) ([]model.Application, error) {
	return s.store.ListApplications(ctx)
}

// GetApplication fetches a single application by ID.
func (s *Service) GetApplication(ctx context.Context, id string) (*model.Application, error) {
	app, err := s.store.GetApplication(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrApplicationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find application: %w", err)
	}
	return app, nil
}

// CreateApplication creates a stable caller application.
func (s *Service) CreateApplication(ctx context.Context, in ApplicationInput) (*model.Application, error) {
	name, err := normalizeApplicationName(in.Name)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()
	app := &model.Application{
		ID:        newID(),
		Name:      name,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.CreateApplication(ctx, app); err != nil {
		return nil, err
	}
	return app, nil
}

// RenameApplication updates an application's display name.
func (s *Service) RenameApplication(ctx context.Context, id string, in ApplicationInput) (*model.Application, error) {
	name, err := normalizeApplicationName(in.Name)
	if err != nil {
		return nil, err
	}
	app, err := s.store.GetApplication(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrApplicationNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("find application: %w", err)
	}
	app.Name = name
	app.UpdatedAt = s.now().UTC()
	if err := s.store.UpdateApplication(ctx, app); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrApplicationNotFound
		}
		return nil, err
	}
	return app, nil
}

func normalizeApplicationName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", fmt.Errorf("%w: application name is required", ErrInvalidInput)
	}
	if utf8.RuneCountInString(name) > maxApplicationNameRunes {
		return "", fmt.Errorf("%w: application name must be at most %d characters", ErrInvalidInput, maxApplicationNameRunes)
	}
	return name, nil
}
