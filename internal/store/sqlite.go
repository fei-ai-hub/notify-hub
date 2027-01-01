package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"notify-hub/internal/model"
	"notify-hub/internal/secure"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// timestampLayout uses a fixed number of fractional digits so that SQLite
// string ordering matches chronological ordering. parseTimestamp still accepts
// the variable-width RFC 3339 format written by older versions.
const timestampLayout = "2006-01-02T15:04:05.000000000Z07:00"

// SQLiteStore implements Store on top of SQLite.
type SQLiteStore struct {
	db     *sql.DB
	cipher *secure.Cipher
}

// Open opens (and migrates) a SQLite database at path. secretKey is the
// 32-byte key used to encrypt/decrypt persisted channel configuration secrets.
func Open(ctx context.Context, path string, secretKey []byte) (*SQLiteStore, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("database path is required")
	}
	secretCipher, err := secure.NewCipher(secretKey)
	if err != nil {
		return nil, fmt.Errorf("initialize channel config encryption: %w", err)
	}

	absPath, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o750); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	dsn, err := buildDSN(absPath)
	if err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	db.SetMaxOpenConns(8)
	db.SetMaxIdleConns(4)
	db.SetConnMaxLifetime(time.Hour)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}

	s := &SQLiteStore{db: db, cipher: secretCipher}
	if err := s.migrate(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate database: %w", err)
	}
	migratedEmailChannels, err := s.migrateLegacyEmailChannels(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	migratedChannelConfigs, err := s.encryptLegacyChannelConfigs(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	migratedSenderConfigs, err := s.encryptLegacySenderConfigs(ctx)
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := s.validateQQBotAccountSecrets(ctx); err != nil {
		db.Close()
		return nil, err
	}
	if err := s.cleanupChannelConfigRemnants(ctx, migratedEmailChannels || migratedChannelConfigs || migratedSenderConfigs); err != nil {
		db.Close()
		return nil, err
	}
	// SQLite creates the database and WAL/SHM files using the process umask.
	// Tighten them because channel configs can contain SMTP passwords and
	// webhook credentials.
	if err := chmodDatabaseFiles(absPath); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func chmodDatabaseFiles(path string) error {
	for _, suffix := range []string{"", "-wal", "-shm"} {
		err := os.Chmod(path+suffix, 0o600)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("restrict permissions on %s: %w", path+suffix, err)
		}
	}
	return nil
}

func buildDSN(absPath string) (string, error) {
	u := url.URL{Scheme: "file", Path: absPath}
	q := u.Query()
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Add("_pragma", "secure_delete(1)")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS schema_migrations (
			version    TEXT PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`); err != nil {
		return fmt.Errorf("create schema_migrations: %w", err)
	}

	entries, err := fs.ReadDir(migrationFS, "migrations")
	if err != nil {
		return fmt.Errorf("read migrations: %w", err)
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		version := entry.Name()

		var applied int
		if err := s.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`, version).Scan(&applied); err != nil {
			return fmt.Errorf("check migration %s: %w", version, err)
		}
		if applied > 0 {
			continue
		}

		script, err := migrationFS.ReadFile("migrations/" + version)
		if err != nil {
			return fmt.Errorf("read migration %s: %w", version, err)
		}

		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin migration %s: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx, string(script)); err != nil {
			tx.Rollback()
			return fmt.Errorf("apply migration %s: %w", version, err)
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`,
			version, formatTimestamp(time.Now())); err != nil {
			tx.Rollback()
			return fmt.Errorf("record migration %s: %w", version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit migration %s: %w", version, err)
		}
	}
	return nil
}

// Close closes the underlying database.
func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

// Ping verifies that the database can execute a query.
func (s *SQLiteStore) Ping(ctx context.Context) error {
	var one int
	return s.db.QueryRowContext(ctx, `SELECT 1`).Scan(&one)
}

// CreateChannel inserts a channel.
func (s *SQLiteStore) CreateChannel(ctx context.Context, channel *model.Channel) error {
	encryptedConfig, err := s.encryptChannelConfig(channel.Config)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO channels (id, name, type, enabled, config, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		channel.ID,
		channel.Name,
		string(channel.Type),
		boolToInt(channel.Enabled),
		encryptedConfig,
		formatTimestamp(channel.CreatedAt),
		formatTimestamp(channel.UpdatedAt),
	)
	return mapConstraintError(err)
}

// GetChannel fetches a channel by ID.
func (s *SQLiteStore) GetChannel(ctx context.Context, id string) (*model.Channel, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, type, enabled, config, created_at, updated_at
		FROM channels WHERE id = ?`, id)
	channel, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get channel: %w", err)
	}
	if err := s.decryptChannelConfig(channel); err != nil {
		return nil, fmt.Errorf("get channel: %w", err)
	}
	return channel, nil
}

// GetChannelByName fetches a channel by its unique name.
func (s *SQLiteStore) GetChannelByName(ctx context.Context, name string) (*model.Channel, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, name, type, enabled, config, created_at, updated_at
		FROM channels WHERE name = ?`, name)
	channel, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get channel by name: %w", err)
	}
	if err := s.decryptChannelConfig(channel); err != nil {
		return nil, fmt.Errorf("get channel by name: %w", err)
	}
	return channel, nil
}

// ListChannels returns all channels ordered by name.
func (s *SQLiteStore) ListChannels(ctx context.Context) ([]model.Channel, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, type, enabled, config, created_at, updated_at
		FROM channels ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	defer rows.Close()

	channels := make([]model.Channel, 0)
	for rows.Next() {
		channel, err := scanChannel(rows)
		if err != nil {
			return nil, fmt.Errorf("scan channel: %w", err)
		}
		if err := s.decryptChannelConfig(channel); err != nil {
			return nil, fmt.Errorf("list channels: %w", err)
		}
		channels = append(channels, *channel)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list channels: %w", err)
	}
	return channels, nil
}

// UpdateChannel replaces a channel's mutable fields.
func (s *SQLiteStore) UpdateChannel(ctx context.Context, channel *model.Channel) error {
	encryptedConfig, err := s.encryptChannelConfig(channel.Config)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE channels
		SET name = ?, type = ?, enabled = ?, config = ?, updated_at = ?
		WHERE id = ?`,
		channel.Name,
		string(channel.Type),
		boolToInt(channel.Enabled),
		encryptedConfig,
		formatTimestamp(channel.UpdatedAt),
		channel.ID,
	)
	if err != nil {
		return mapConstraintError(err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update channel: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// ChannelHasActiveNotifications reports whether any notification that would be
// removed by deleting the channel is still processing or has a pending
// delivery (including pending deliveries to other channels of that notification).
func (s *SQLiteStore) ChannelHasActiveNotifications(ctx context.Context, channelID string) (bool, error) {
	var active int
	err := s.db.QueryRowContext(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM notifications n
			WHERE EXISTS (
				SELECT 1 FROM deliveries d
				WHERE d.notification_id = n.id AND d.channel_id = ?
			)
			AND (
				n.status = ?
				OR EXISTS (
					SELECT 1 FROM deliveries p
					WHERE p.notification_id = n.id AND p.status = ?
				)
			)
		)`, channelID, string(model.StatusProcessing), string(model.DeliveryStatusPending)).Scan(&active)
	if err != nil {
		return false, fmt.Errorf("check active notifications for channel %s: %w", channelID, err)
	}
	return active != 0, nil
}

// DeleteChannel removes a channel by ID together with every notification that
// has at least one delivery to that channel. Deleting the notification rows
// cascades to all their deliveries (including deliveries to other channels).
// Unrelated notifications remain intact.
func (s *SQLiteStore) DeleteChannel(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete channel transaction: %w", err)
	}
	defer tx.Rollback()

	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM channels WHERE id = ?`, id).Scan(&exists); err != nil {
		return fmt.Errorf("check channel before delete: %w", err)
	}
	if exists == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM notifications
		WHERE id IN (SELECT DISTINCT notification_id FROM deliveries WHERE channel_id = ?)`, id); err != nil {
		return fmt.Errorf("delete notifications associated with channel: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM channels WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete channel: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete channel transaction: %w", err)
	}
	return nil
}

// CreateNotification inserts a notification and its pending deliveries atomically.
func (s *SQLiteStore) CreateNotification(ctx context.Context, notification *model.Notification, deliveries []model.Delivery) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin notification transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO notifications (id, application_id, route_id, title, content, severity, metadata, status, delivery_mode, idempotency_key, idempotency_fingerprint, created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		notification.ID,
		nullableString(notification.ApplicationID),
		nullableString(notification.RouteID),
		notification.Title,
		notification.Content,
		string(notification.Severity),
		jsonOrEmpty(notification.Metadata),
		string(notification.Status),
		string(notification.DeliveryMode.Normalized()),
		nullableString(notification.IdempotencyKey),
		nullableString(notification.IdempotencyFingerprint),
		formatTimestamp(notification.CreatedAt),
		nullableTimestamp(notification.FinishedAt),
	); err != nil {
		return mapConstraintError(fmt.Errorf("insert notification: %w", err))
	}

	for _, delivery := range deliveries {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO deliveries
				(id, notification_id, channel_id, channel_name, channel_type, channel_config, status, error, skip_reason, position, created_at, finished_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			delivery.ID,
			delivery.NotificationID,
			delivery.ChannelID,
			delivery.ChannelName,
			string(delivery.ChannelType),
			jsonOrEmpty(delivery.ChannelConfig),
			string(delivery.Status),
			delivery.Error,
			delivery.SkipReason,
			delivery.Position,
			formatTimestamp(delivery.CreatedAt),
			nullableTimestamp(delivery.FinishedAt),
		); err != nil {
			return fmt.Errorf("insert delivery: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit notification: %w", err)
	}
	return nil
}

// GetNotification fetches a notification with its deliveries and attempts.
func (s *SQLiteStore) GetNotification(ctx context.Context, id string) (*model.Notification, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT n.id, COALESCE(n.application_id, ''), COALESCE(a.name, ''),
		       COALESCE(n.route_id, ''), COALESCE(r.name, ''),
		       n.title, n.content, n.severity, n.metadata, n.status, n.delivery_mode, n.created_at, n.finished_at
		FROM notifications n
		LEFT JOIN applications a ON a.id = n.application_id
		LEFT JOIN send_routes r ON r.id = n.route_id
		WHERE n.id = ?`, id)

	notification, err := scanNotification(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get notification: %w", err)
	}
	if err := s.loadNotificationDeliveries(ctx, "n.id = ?", []any{id}, []*model.Notification{notification}); err != nil {
		return nil, err
	}
	return notification, nil
}

// GetNotificationByIdempotencyKey finds a notification by its normalized
// route/application idempotency scope and key.
func (s *SQLiteStore) GetNotificationByIdempotencyKey(ctx context.Context, scope model.IdempotencyScope, key string) (*model.Notification, error) {
	var (
		id          string
		fingerprint string
	)
	err := s.db.QueryRowContext(ctx,
		`SELECT id, COALESCE(idempotency_fingerprint, '') FROM notifications
		 WHERE idempotency_key = ? AND `+idempotencyScopeExpression+` = ?`,
		key, scope.Value()).Scan(&id, &fingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get notification by idempotency key: %w", err)
	}
	notification, err := s.GetNotification(ctx, id)
	if err != nil {
		return nil, err
	}
	notification.IdempotencyFingerprint = fingerprint
	return notification, nil
}

const idempotencyScopeExpression = `CASE
	WHEN route_id IS NOT NULL AND route_id <> '' THEN 'route:' || route_id
	WHEN application_id IS NOT NULL AND application_id <> '' THEN 'application:' || application_id
	ELSE ''
END`

func notificationFilterWhere(filter model.NotificationFilter) (string, []any) {
	where := []string{"1 = 1"}
	var args []any
	if filter.Status != "" {
		where = append(where, "n.status = ?")
		args = append(args, string(filter.Status))
	}
	if filter.Severity != "" {
		where = append(where, "n.severity = ?")
		args = append(args, string(filter.Severity))
	}
	if filter.ApplicationID != "" {
		where = append(where, "n.application_id = ?")
		args = append(args, filter.ApplicationID)
	}
	if filter.RouteID != "" {
		where = append(where, "n.route_id = ?")
		args = append(args, filter.RouteID)
	}
	if filter.From != nil {
		where = append(where, "n.created_at >= ?")
		args = append(args, formatTimestamp(*filter.From))
	}
	if filter.To != nil {
		where = append(where, "n.created_at <= ?")
		args = append(args, formatTimestamp(*filter.To))
	}
	if filter.Keyword != "" {
		where = append(where, "(instr(lower(n.title), lower(?)) > 0 OR instr(lower(n.content), lower(?)) > 0)")
		args = append(args, filter.Keyword, filter.Keyword)
	}
	if filter.Channel != "" || filter.DeliveryStatus != "" {
		conditions := []string{"d.notification_id = n.id"}
		if filter.Channel != "" {
			conditions = append(conditions, "(d.channel_id = ? OR d.channel_name = ?)")
			args = append(args, filter.Channel, filter.Channel)
		}
		if filter.DeliveryStatus != "" {
			conditions = append(conditions, "d.status = ?")
			args = append(args, string(filter.DeliveryStatus))
		}
		where = append(where, "EXISTS (SELECT 1 FROM deliveries d WHERE "+strings.Join(conditions, " AND ")+")")
	}
	return strings.Join(where, " AND "), args
}

// ListNotifications returns notifications matching filter plus the total count.
func (s *SQLiteStore) ListNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, int, error) {
	limit := filter.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := filter.Offset
	if offset < 0 {
		offset = 0
	}
	clause, args := notificationFilterWhere(filter)

	var total int
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM notifications n WHERE `+clause, args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("count notifications: %w", err)
	}

	query := `
		SELECT n.id, COALESCE(n.application_id, ''), COALESCE(a.name, ''),
		       COALESCE(n.route_id, ''), COALESCE(r.name, ''),
		       n.title, n.content, n.severity, n.metadata, n.status, n.delivery_mode, n.created_at, n.finished_at
		FROM notifications n
		LEFT JOIN applications a ON a.id = n.application_id
		LEFT JOIN send_routes r ON r.id = n.route_id
		WHERE ` + clause + `
		ORDER BY n.created_at DESC, n.id DESC LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, args...), limit, offset)

	rows, err := s.db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, 0, fmt.Errorf("list notifications: %w", err)
	}
	defer rows.Close()

	notifications := make([]model.Notification, 0, limit)
	for rows.Next() {
		notification, err := scanNotification(rows)
		if err != nil {
			return nil, 0, fmt.Errorf("scan notification: %w", err)
		}
		notifications = append(notifications, *notification)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("list notifications: %w", err)
	}
	return notifications, total, nil
}

// ExportNotifications returns every notification matching filter with their
// deliveries and attempts, ordered newest first. Pagination is ignored.
func (s *SQLiteStore) ExportNotifications(ctx context.Context, filter model.NotificationFilter) ([]model.Notification, error) {
	items := make([]model.Notification, 0)
	err := s.StreamExportNotifications(ctx, filter, func(notification *model.Notification) error {
		items = append(items, *notification)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

const exportNotificationBatchSize = 50

// StreamExportNotifications yields every notification matching filter with its
// deliveries and attempts, ordered newest first. Notifications are read in
// small keyset batches; all statement row sets are closed before loading the
// next batch's deliveries/attempts, so concurrent exports cannot each hold an
// outer connection while waiting for another connection from the pool. Memory
// is bounded by one batch, and the callback may return an error to stop early.
func (s *SQLiteStore) StreamExportNotifications(ctx context.Context, filter model.NotificationFilter, yield func(*model.Notification) error) error {
	if yield == nil {
		return errors.New("export yield callback is required")
	}
	clause, args := notificationFilterWhere(filter)
	var cursorCreatedAt, cursorID string
	for {
		batchClause := clause
		batchArgs := append([]any(nil), args...)
		if cursorID != "" {
			batchClause += " AND (n.created_at < ? OR (n.created_at = ? AND n.id < ?))"
			batchArgs = append(batchArgs, cursorCreatedAt, cursorCreatedAt, cursorID)
		}

		idRows, err := s.db.QueryContext(ctx, `
			SELECT n.id, n.created_at
			FROM notifications n
			WHERE `+batchClause+`
			ORDER BY n.created_at DESC, n.id DESC
			LIMIT ?`, append(batchArgs, exportNotificationBatchSize)...)
		if err != nil {
			return fmt.Errorf("export notifications: %w", err)
		}
		ids := make([]string, 0, exportNotificationBatchSize)
		lastCreatedAt := ""
		for idRows.Next() {
			var id, createdAt string
			if err := idRows.Scan(&id, &createdAt); err != nil {
				idRows.Close()
				return fmt.Errorf("scan export notification id: %w", err)
			}
			ids = append(ids, id)
			lastCreatedAt = createdAt
		}
		if err := idRows.Err(); err != nil {
			idRows.Close()
			return fmt.Errorf("export notifications: %w", err)
		}
		if err := idRows.Close(); err != nil {
			return fmt.Errorf("close export notification ids: %w", err)
		}
		if len(ids) == 0 {
			return nil
		}

		placeholders := make([]string, len(ids))
		loadArgs := make([]any, len(ids))
		for i, id := range ids {
			placeholders[i] = "?"
			loadArgs[i] = id
		}
		idClause := "n.id IN (" + strings.Join(placeholders, ",") + ")"

		rows, err := s.db.QueryContext(ctx, `
			SELECT n.id, COALESCE(n.application_id, ''), COALESCE(a.name, ''),
			       COALESCE(n.route_id, ''), COALESCE(r.name, ''),
			       n.title, n.content, n.severity, n.metadata, n.status, n.delivery_mode, n.created_at, n.finished_at
			FROM notifications n
			LEFT JOIN applications a ON a.id = n.application_id
			LEFT JOIN send_routes r ON r.id = n.route_id
			WHERE `+idClause+`
			ORDER BY n.created_at DESC, n.id DESC`, loadArgs...)
		if err != nil {
			return fmt.Errorf("export notifications batch: %w", err)
		}
		items := make([]model.Notification, 0, len(ids))
		for rows.Next() {
			notification, err := scanNotification(rows)
			if err != nil {
				rows.Close()
				return fmt.Errorf("scan export notification: %w", err)
			}
			items = append(items, *notification)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("export notifications batch: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close export notifications batch: %w", err)
		}
		pointers := make([]*model.Notification, len(items))
		for i := range items {
			pointers[i] = &items[i]
		}
		if err := s.loadNotificationDeliveries(ctx, idClause, loadArgs, pointers); err != nil {
			return err
		}
		for i := range items {
			if err := yield(&items[i]); err != nil {
				return err
			}
		}

		cursorCreatedAt = lastCreatedAt
		cursorID = ids[len(ids)-1]
		if len(ids) < exportNotificationBatchSize {
			return nil
		}
	}
}

func (s *SQLiteStore) loadNotificationDeliveries(ctx context.Context, clause string, args []any, notifications []*model.Notification) error {
	if len(notifications) == 0 {
		return nil
	}
	byID := make(map[string]*model.Notification, len(notifications))
	for _, notification := range notifications {
		notification.Deliveries = nil
		byID[notification.ID] = notification
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT del.id, del.notification_id, del.channel_id, del.channel_name, del.channel_type, del.channel_config, del.status, del.error, del.skip_reason, del.position, del.created_at, del.finished_at
		FROM deliveries del JOIN notifications n ON n.id = del.notification_id
		WHERE `+clause+`
		ORDER BY del.notification_id, CASE WHEN del.position > 0 THEN 0 ELSE 1 END, del.position, del.channel_name, del.channel_id, del.id`, args...)
	if err != nil {
		return fmt.Errorf("list deliveries: %w", err)
	}
	for rows.Next() {
		delivery, err := scanDelivery(rows)
		if err != nil {
			rows.Close()
			return fmt.Errorf("scan delivery: %w", err)
		}
		if notification := byID[delivery.NotificationID]; notification != nil {
			notification.Deliveries = append(notification.Deliveries, *delivery)
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return fmt.Errorf("list deliveries: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close deliveries: %w", err)
	}

	deliveryByID := make(map[string]*model.Delivery)
	for _, notification := range notifications {
		for i := range notification.Deliveries {
			deliveryByID[notification.Deliveries[i].ID] = &notification.Deliveries[i]
		}
	}
	attemptRows, err := s.db.QueryContext(ctx, `
		SELECT da.delivery_id, da.attempt, da.status, da.error, da.started_at, da.finished_at
		FROM delivery_attempts da
		JOIN deliveries del ON del.id = da.delivery_id
		JOIN notifications n ON n.id = del.notification_id
		WHERE `+clause+`
		ORDER BY da.delivery_id, da.attempt`, args...)
	if err != nil {
		return fmt.Errorf("list delivery attempts: %w", err)
	}
	defer attemptRows.Close()
	for attemptRows.Next() {
		var (
			deliveryID string
			attempt    model.DeliveryAttempt
			status     string
			startedAt  string
			finishedAt sql.NullString
		)
		if err := attemptRows.Scan(&deliveryID, &attempt.Attempt, &status, &attempt.Error, &startedAt, &finishedAt); err != nil {
			return fmt.Errorf("scan delivery attempt: %w", err)
		}
		attempt.Status = model.DeliveryStatus(status)
		attempt.StartedAt = parseTimestamp(startedAt)
		attempt.FinishedAt = parseOptionalTimestamp(finishedAt)
		if delivery := deliveryByID[deliveryID]; delivery != nil {
			delivery.Attempts = append(delivery.Attempts, attempt)
		}
	}
	if err := attemptRows.Err(); err != nil {
		return fmt.Errorf("list delivery attempts: %w", err)
	}
	return nil
}

// DeleteNotification removes a notification and its deliveries/attempts.
func (s *SQLiteStore) DeleteNotification(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delete notification transaction: %w", err)
	}
	defer tx.Rollback()

	if _, err := tx.ExecContext(ctx, `DELETE FROM deliveries WHERE notification_id = ?`, id); err != nil {
		return fmt.Errorf("delete notification deliveries: %w", err)
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM notifications WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete notification: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("delete notification: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delete notification: %w", err)
	}
	return nil
}

// RecordDeliveryAttempt updates the delivery's latest result and appends one
// attempt row atomically.
func (s *SQLiteStore) RecordDeliveryAttempt(ctx context.Context, deliveryID string, status model.DeliveryStatus, errMessage string, startedAt, finishedAt time.Time) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin delivery attempt transaction: %w", err)
	}
	defer tx.Rollback()

	res, err := tx.ExecContext(ctx, `
		UPDATE deliveries SET status = ?, error = ?, finished_at = ? WHERE id = ?`,
		string(status), errMessage, formatTimestamp(finishedAt), deliveryID)
	if err != nil {
		return fmt.Errorf("update delivery: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update delivery: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO delivery_attempts (delivery_id, attempt, status, error, started_at, finished_at)
		SELECT ?, COALESCE(MAX(attempt), 0) + 1, ?, ?, ?, ?
		FROM delivery_attempts WHERE delivery_id = ?`,
		deliveryID,
		string(status),
		errMessage,
		formatTimestamp(startedAt),
		formatTimestamp(finishedAt),
		deliveryID,
	); err != nil {
		return fmt.Errorf("insert delivery attempt: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit delivery attempt: %w", err)
	}
	return nil
}

// MarkDeliverySkipped marks a pending delivery as skipped by route orchestration.
func (s *SQLiteStore) MarkDeliverySkipped(ctx context.Context, deliveryID, reason string, finishedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE deliveries
		SET status = ?, skip_reason = ?, finished_at = ?
		WHERE id = ? AND status = ?`,
		string(model.DeliveryStatusSkipped),
		reason,
		formatTimestamp(finishedAt),
		deliveryID,
		string(model.DeliveryStatusPending),
	)
	if err != nil {
		return fmt.Errorf("mark delivery skipped: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("mark delivery skipped: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateNotificationResult records the overall outcome of a notification.
func (s *SQLiteStore) UpdateNotificationResult(ctx context.Context, id string, status model.NotificationStatus, finishedAt time.Time) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE notifications SET status = ?, finished_at = ? WHERE id = ?`,
		string(status), formatTimestamp(finishedAt), id)
	if err != nil {
		return fmt.Errorf("update notification: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("update notification: %w", err)
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// recoverInterruptedError is stored on deliveries that were still pending when
// the previous process exited.
const recoverInterruptedError = "delivery interrupted by process restart"

// RecoverInterrupted finalizes notifications left in processing state by a
// previous process and repairs notifications that still have pending
// deliveries (for example when persisting a delivery result failed). Pending
// deliveries become failed, and the overall notification status is derived from
// the results that were actually persisted. The operation is idempotent.
func (s *SQLiteStore) RecoverInterrupted(ctx context.Context, finishedAt time.Time) (int, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin recovery transaction: %w", err)
	}
	defer tx.Rollback()

	// Collect affected notifications before changing delivery rows: every
	// processing notification plus every notification that still has a pending
	// delivery, even if its overall status was already finalized.
	rows, err := tx.QueryContext(ctx, `
		SELECT DISTINCT notification_id FROM deliveries WHERE status = ?
		UNION
		SELECT id FROM notifications WHERE status = ?`,
		string(model.DeliveryStatusPending), string(model.StatusProcessing))
	if err != nil {
		return 0, fmt.Errorf("find interrupted notifications: %w", err)
	}
	var notificationIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan interrupted notification: %w", err)
		}
		notificationIDs = append(notificationIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, fmt.Errorf("find interrupted notifications: %w", err)
	}
	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("find interrupted notifications: %w", err)
	}

	formattedFinishedAt := formatTimestamp(finishedAt)
	// In failover mode, pending deliveries after an already-successful delivery
	// are leftovers that must not become failures (nor create attempts).
	if _, err := tx.ExecContext(ctx, `
		UPDATE deliveries
		SET status = ?, skip_reason = ?, finished_at = ?
		WHERE status = ?
		  AND EXISTS (
		      SELECT 1
		      FROM notifications n
		      JOIN deliveries prior ON prior.notification_id = n.id
		      WHERE n.id = deliveries.notification_id
		        AND n.delivery_mode = ?
		        AND prior.status = ?
		  )`,
		string(model.DeliveryStatusSkipped),
		model.SkipReasonPreviousChannelSucceeded,
		formattedFinishedAt,
		string(model.DeliveryStatusPending),
		string(model.DeliveryModeFailover),
		string(model.DeliveryStatusSuccess),
	); err != nil {
		return 0, fmt.Errorf("skip failover deliveries after success: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO delivery_attempts (delivery_id, attempt, status, error, started_at, finished_at)
		SELECT d.id,
		       COALESCE((SELECT MAX(da.attempt) FROM delivery_attempts da WHERE da.delivery_id = d.id), 0) + 1,
		       ?, ?, d.created_at, ?
		FROM deliveries d
		WHERE d.status = ?
		  AND NOT EXISTS (
		      SELECT 1 FROM delivery_attempts da
		      WHERE da.delivery_id = d.id AND da.status = ?
		  )`,
		string(model.DeliveryStatusFailed),
		recoverInterruptedError,
		formattedFinishedAt,
		string(model.DeliveryStatusPending),
		string(model.DeliveryStatusPending),
	); err != nil {
		return 0, fmt.Errorf("record interrupted delivery attempts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE delivery_attempts
		SET status = ?, error = CASE WHEN error = '' THEN ? ELSE error END, finished_at = ?
		WHERE status = ? AND delivery_id IN (SELECT id FROM deliveries WHERE status = ?)`,
		string(model.DeliveryStatusFailed),
		recoverInterruptedError,
		formattedFinishedAt,
		string(model.DeliveryStatusPending),
		string(model.DeliveryStatusPending),
	); err != nil {
		return 0, fmt.Errorf("fail interrupted delivery attempts: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE deliveries
		SET status = ?, error = CASE WHEN error = '' THEN ? ELSE error END, finished_at = ?
		WHERE status = ?`,
		string(model.DeliveryStatusFailed),
		recoverInterruptedError,
		formattedFinishedAt,
		string(model.DeliveryStatusPending),
	); err != nil {
		return 0, fmt.Errorf("fail interrupted deliveries: %w", err)
	}

	for _, id := range notificationIDs {
		status, err := deriveInterruptedNotificationStatus(ctx, tx, id)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE notifications SET status = ?, finished_at = COALESCE(finished_at, ?) WHERE id = ?`,
			status, formattedFinishedAt, id); err != nil {
			return 0, fmt.Errorf("finish interrupted notification %s: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit recovery: %w", err)
	}
	return len(notificationIDs), nil
}

func deriveInterruptedNotificationStatus(ctx context.Context, tx *sql.Tx, notificationID string) (model.NotificationStatus, error) {
	var deliveryMode string
	if err := tx.QueryRowContext(ctx, `SELECT delivery_mode FROM notifications WHERE id = ?`, notificationID).Scan(&deliveryMode); err != nil {
		return "", fmt.Errorf("load notification mode for interrupted notification %s: %w", notificationID, err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT status FROM deliveries WHERE notification_id = ?`, notificationID)
	if err != nil {
		return "", fmt.Errorf("load deliveries for interrupted notification %s: %w", notificationID, err)
	}
	defer rows.Close()
	counts := make(map[model.DeliveryStatus]int)
	for rows.Next() {
		var status string
		if err := rows.Scan(&status); err != nil {
			return "", fmt.Errorf("scan delivery for interrupted notification %s: %w", notificationID, err)
		}
		counts[model.DeliveryStatus(status)]++
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("load deliveries for interrupted notification %s: %w", notificationID, err)
	}
	if counts[model.DeliveryStatusPending] > 0 {
		return model.StatusProcessing, nil
	}
	successes := counts[model.DeliveryStatusSuccess]
	failed := counts[model.DeliveryStatusFailed]
	skipped := counts[model.DeliveryStatusSkipped]
	if model.DeliveryMode(deliveryMode).Normalized() == model.DeliveryModeFailover {
		if successes > 0 {
			return model.StatusSuccess, nil
		}
		if failed > 0 {
			return model.StatusFailed, nil
		}
		if skipped > 0 {
			return model.StatusSkipped, nil
		}
		return model.StatusFailed, nil
	}
	real := successes + failed
	if real == 0 {
		if skipped > 0 {
			return model.StatusSkipped, nil
		}
		return model.StatusFailed, nil
	}
	if failed == 0 {
		return model.StatusSuccess, nil
	}
	if successes > 0 {
		return model.StatusPartial, nil
	}
	return model.StatusFailed, nil
}

// PurgeNotificationsBefore deletes notifications created before cutoff and
// their deliveries. It returns the number of notifications removed.
func (s *SQLiteStore) PurgeNotificationsBefore(ctx context.Context, cutoff time.Time) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("begin retention transaction: %w", err)
	}
	defer tx.Rollback()

	formattedCutoff := formatTimestamp(cutoff)
	if _, err := tx.ExecContext(ctx, `
		DELETE FROM deliveries
		WHERE notification_id IN (SELECT id FROM notifications WHERE created_at < ?)`,
		formattedCutoff,
	); err != nil {
		return 0, fmt.Errorf("delete expired deliveries: %w", err)
	}

	res, err := tx.ExecContext(ctx, `DELETE FROM notifications WHERE created_at < ?`, formattedCutoff)
	if err != nil {
		return 0, fmt.Errorf("delete expired notifications: %w", err)
	}
	removed, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("delete expired notifications: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("commit retention: %w", err)
	}
	return removed, nil
}

func scanChannel(scanner interface{ Scan(dest ...any) error }) (*model.Channel, error) {
	var (
		channel   model.Channel
		channelTy string
		enabled   int
		config    string
		createdAt string
		updatedAt string
	)
	if err := scanner.Scan(
		&channel.ID,
		&channel.Name,
		&channelTy,
		&enabled,
		&config,
		&createdAt,
		&updatedAt,
	); err != nil {
		return nil, err
	}
	channel.Type = model.ChannelType(channelTy)
	channel.Enabled = enabled != 0
	channel.Config = json.RawMessage(config)
	channel.CreatedAt = parseTimestamp(createdAt)
	channel.UpdatedAt = parseTimestamp(updatedAt)
	return &channel, nil
}

func scanNotification(scanner interface{ Scan(dest ...any) error }) (*model.Notification, error) {
	var (
		notification model.Notification
		severity     string
		metadata     string
		status       string
		deliveryMode string
		createdAt    string
		finishedAt   sql.NullString
	)
	if err := scanner.Scan(
		&notification.ID,
		&notification.ApplicationID,
		&notification.ApplicationName,
		&notification.RouteID,
		&notification.RouteName,
		&notification.Title,
		&notification.Content,
		&severity,
		&metadata,
		&status,
		&deliveryMode,
		&createdAt,
		&finishedAt,
	); err != nil {
		return nil, err
	}
	notification.Severity = model.Severity(severity)
	notification.Metadata = json.RawMessage(metadata)
	notification.Status = model.NotificationStatus(status)
	notification.DeliveryMode = model.DeliveryMode(deliveryMode).Normalized()
	notification.CreatedAt = parseTimestamp(createdAt)
	notification.FinishedAt = parseOptionalTimestamp(finishedAt)
	return &notification, nil
}

func scanDelivery(scanner interface{ Scan(dest ...any) error }) (*model.Delivery, error) {
	var (
		delivery      model.Delivery
		channelType   string
		channelConfig string
		status        string
		createdAt     string
		finishedAt    sql.NullString
		errorMessage  string
		skipReason    string
	)
	if err := scanner.Scan(
		&delivery.ID,
		&delivery.NotificationID,
		&delivery.ChannelID,
		&delivery.ChannelName,
		&channelType,
		&channelConfig,
		&status,
		&errorMessage,
		&skipReason,
		&delivery.Position,
		&createdAt,
		&finishedAt,
	); err != nil {
		return nil, err
	}
	delivery.ChannelType = model.ChannelType(channelType)
	delivery.ChannelConfig = json.RawMessage(channelConfig)
	delivery.Status = model.DeliveryStatus(status)
	delivery.Error = errorMessage
	delivery.SkipReason = skipReason
	delivery.CreatedAt = parseTimestamp(createdAt)
	delivery.FinishedAt = parseOptionalTimestamp(finishedAt)
	return &delivery, nil
}

func formatTimestamp(t time.Time) string {
	return t.UTC().Format(timestampLayout)
}

func parseTimestamp(value string) time.Time {
	t, err := time.Parse(timestampLayout, value)
	if err != nil {
		t, err = time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return time.Time{}
		}
	}
	return t.UTC()
}

func parseOptionalTimestamp(value sql.NullString) *time.Time {
	if !value.Valid || value.String == "" {
		return nil
	}
	t := parseTimestamp(value.String)
	if t.IsZero() {
		return nil
	}
	return &t
}

func jsonOrEmpty(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "{}"
	}
	return string(raw)
}

func nullableString(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func nullableTimestamp(value *time.Time) any {
	if value == nil {
		return nil
	}
	return formatTimestamp(*value)
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func mapConstraintError(err error) error {
	if err == nil {
		return nil
	}
	if strings.Contains(err.Error(), "UNIQUE constraint failed") {
		return fmt.Errorf("%w: %v", ErrConflict, err)
	}
	return err
}
