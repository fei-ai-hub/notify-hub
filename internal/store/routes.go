package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"notify-hub/internal/model"
)

// CreateRoute inserts a task route and its channel bindings atomically.
func (s *SQLiteStore) CreateRoute(ctx context.Context, route *model.SendRoute) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin create route transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO send_routes (id, application_id, name, enabled, delivery_mode, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		route.ID,
		route.ApplicationID,
		route.Name,
		boolToInt(route.Enabled),
		string(route.DeliveryMode.Normalized()),
		formatTimestamp(route.CreatedAt),
		formatTimestamp(route.UpdatedAt),
	); err != nil {
		return mapConstraintError(err)
	}
	for _, binding := range route.Channels {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO send_route_channels (route_id, channel_id, min_severity, position)
			VALUES (?, ?, ?, ?)`,
			route.ID,
			binding.ChannelID,
			string(binding.MinSeverity),
			binding.Position,
		); err != nil {
			return mapConstraintError(err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit create route transaction: %w", err)
	}
	return nil
}

// GetRoute fetches a task route with its current channel bindings.
func (s *SQLiteStore) GetRoute(ctx context.Context, id string) (*model.SendRoute, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT r.id, r.application_id, COALESCE(a.name, ''), r.name, r.enabled, r.delivery_mode, r.created_at, r.updated_at
		FROM send_routes r
		LEFT JOIN applications a ON a.id = r.application_id
		WHERE r.id = ?`, id)
	route, err := scanRoute(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get route: %w", err)
	}
	routes := []*model.SendRoute{route}
	if err := s.loadRouteChannels(ctx, "rc.route_id = ?", []any{id}, routes); err != nil {
		return nil, err
	}
	return route, nil
}

// ListRoutes returns routes ordered by application and route name. An empty
// applicationID lists all applications.
func (s *SQLiteStore) ListRoutes(ctx context.Context, applicationID string) ([]model.SendRoute, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.application_id, COALESCE(a.name, ''), r.name, r.enabled, r.delivery_mode, r.created_at, r.updated_at
		FROM send_routes r
		LEFT JOIN applications a ON a.id = r.application_id
		WHERE (? = '' OR r.application_id = ?)
		ORDER BY COALESCE(a.name, ''), r.name, r.id`, applicationID, applicationID)
	if err != nil {
		return nil, fmt.Errorf("list routes: %w", err)
	}
	items := make([]model.SendRoute, 0)
	for rows.Next() {
		route, err := scanRoute(rows)
		if err != nil {
			rows.Close()
			return nil, fmt.Errorf("scan route: %w", err)
		}
		items = append(items, *route)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, fmt.Errorf("list routes: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close list routes: %w", err)
	}
	if len(items) == 0 {
		return items, nil
	}

	pointers := make([]*model.SendRoute, len(items))
	placeholders := make([]string, len(items))
	args := make([]any, len(items))
	for i := range items {
		pointers[i] = &items[i]
		placeholders[i] = "?"
		args[i] = items[i].ID
	}
	if err := s.loadRouteChannels(ctx, "rc.route_id IN ("+strings.Join(placeholders, ",")+")", args, pointers); err != nil {
		return nil, err
	}
	return items, nil
}

// UpdateRoute updates a route's mutable fields and optionally replaces all
// channel bindings in one transaction.
func (s *SQLiteStore) UpdateRoute(ctx context.Context, route *model.SendRoute, replaceChannels bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin update route transaction: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE send_routes SET name = ?, enabled = ?, delivery_mode = ?, updated_at = ? WHERE id = ?`,
		route.Name,
		boolToInt(route.Enabled),
		string(route.DeliveryMode.Normalized()),
		formatTimestamp(route.UpdatedAt),
		route.ID,
	)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update route: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	if replaceChannels {
		if _, err := tx.ExecContext(ctx, `DELETE FROM send_route_channels WHERE route_id = ?`, route.ID); err != nil {
			return fmt.Errorf("delete route channels: %w", err)
		}
		for _, binding := range route.Channels {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO send_route_channels (route_id, channel_id, min_severity, position)
				VALUES (?, ?, ?, ?)`,
				route.ID,
				binding.ChannelID,
				string(binding.MinSeverity),
				binding.Position,
			); err != nil {
				return mapConstraintError(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit update route transaction: %w", err)
	}
	return nil
}

// UpdateRoutePartial updates only the supplied route fields and optionally
// replaces channel bindings atomically. It avoids overwriting unrelated fields
// that may have been changed by concurrent requests.
func (s *SQLiteStore) UpdateRoutePartial(ctx context.Context, id string, name *string, enabled *bool, deliveryMode *model.DeliveryMode, channels []model.RouteChannel, replaceChannels bool, updatedAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin partial update route transaction: %w", err)
	}
	defer tx.Rollback()

	sets := []string{"updated_at = ?"}
	args := []any{formatTimestamp(updatedAt)}
	if name != nil {
		sets = append(sets, "name = ?")
		args = append(args, *name)
	}
	if enabled != nil {
		sets = append(sets, "enabled = ?")
		args = append(args, boolToInt(*enabled))
	}
	if deliveryMode != nil {
		sets = append(sets, "delivery_mode = ?")
		args = append(args, string(deliveryMode.Normalized()))
	}
	args = append(args, id)
	res, err := tx.ExecContext(ctx, `UPDATE send_routes SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update route: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	if replaceChannels {
		if _, err := tx.ExecContext(ctx, `DELETE FROM send_route_channels WHERE route_id = ?`, id); err != nil {
			return fmt.Errorf("delete route channels: %w", err)
		}
		for _, binding := range channels {
			if _, err := tx.ExecContext(ctx, `
				INSERT INTO send_route_channels (route_id, channel_id, min_severity, position)
				VALUES (?, ?, ?, ?)`,
				id,
				binding.ChannelID,
				string(binding.MinSeverity),
				binding.Position,
			); err != nil {
				return mapConstraintError(err)
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit partial update route transaction: %w", err)
	}
	return nil
}

// RouteChannelInUse reports whether any route still binds the channel.
func (s *SQLiteStore) RouteChannelInUse(ctx context.Context, channelID string) (bool, error) {
	var inUse int
	if err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (SELECT 1 FROM send_route_channels WHERE channel_id = ?)`, channelID).Scan(&inUse); err != nil {
		return false, fmt.Errorf("check route bindings for channel %s: %w", channelID, err)
	}
	return inUse != 0, nil
}

func (s *SQLiteStore) loadRouteChannels(ctx context.Context, clause string, args []any, routes []*model.SendRoute) error {
	if len(routes) == 0 {
		return nil
	}
	byID := make(map[string]*model.SendRoute, len(routes))
	for _, route := range routes {
		route.Channels = make([]model.RouteChannel, 0)
		byID[route.ID] = route
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT rc.route_id, rc.channel_id, COALESCE(c.name, ''), COALESCE(c.type, ''),
		       COALESCE(c.enabled, 0), rc.min_severity, rc.position
		FROM send_route_channels rc
		LEFT JOIN channels c ON c.id = rc.channel_id
		WHERE `+clause+`
		ORDER BY rc.route_id, rc.position, COALESCE(c.name, ''), rc.channel_id`, args...)
	if err != nil {
		return fmt.Errorf("list route channels: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var (
			routeID        string
			binding        model.RouteChannel
			channelType    string
			channelEnabled int
			minSeverity    string
		)
		if err := rows.Scan(
			&routeID,
			&binding.ChannelID,
			&binding.ChannelName,
			&channelType,
			&channelEnabled,
			&minSeverity,
			&binding.Position,
		); err != nil {
			return fmt.Errorf("scan route channel: %w", err)
		}
		binding.ChannelType = model.ChannelType(channelType)
		binding.ChannelEnabled = channelEnabled != 0
		binding.MinSeverity = model.Severity(minSeverity)
		if route := byID[routeID]; route != nil {
			route.Channels = append(route.Channels, binding)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("list route channels: %w", err)
	}
	for _, route := range routes {
		if route.DeliveryMode == model.DeliveryModeFailover {
			sort.SliceStable(route.Channels, func(i, j int) bool {
				left, right := route.Channels[i], route.Channels[j]
				if left.Position != right.Position {
					return left.Position < right.Position
				}
				if left.ChannelName != right.ChannelName {
					return left.ChannelName < right.ChannelName
				}
				return left.ChannelID < right.ChannelID
			})
		} else {
			sort.SliceStable(route.Channels, func(i, j int) bool {
				left, right := route.Channels[i], route.Channels[j]
				if left.ChannelName != right.ChannelName {
					return left.ChannelName < right.ChannelName
				}
				return left.ChannelID < right.ChannelID
			})
		}
	}
	return nil
}

func scanRoute(scanner interface{ Scan(dest ...any) error }) (*model.SendRoute, error) {
	var (
		route        model.SendRoute
		enabled      int
		deliveryMode string
		createdAt    string
		updatedAt    string
	)
	if err := scanner.Scan(
		&route.ID,
		&route.ApplicationID,
		&route.ApplicationName,
		&route.Name,
		&enabled,
		&deliveryMode,
		&createdAt,
		&updatedAt,
	); err != nil {
		return nil, err
	}
	route.Enabled = enabled != 0
	route.DeliveryMode = model.DeliveryMode(deliveryMode).Normalized()
	route.CreatedAt = parseTimestamp(createdAt)
	route.UpdatedAt = parseTimestamp(updatedAt)
	return &route, nil
}
