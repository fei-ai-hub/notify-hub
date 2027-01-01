ALTER TABLE send_routes ADD COLUMN delivery_mode TEXT NOT NULL DEFAULT 'broadcast';
ALTER TABLE send_route_channels ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
ALTER TABLE notifications ADD COLUMN delivery_mode TEXT NOT NULL DEFAULT 'broadcast';
ALTER TABLE deliveries ADD COLUMN position INTEGER NOT NULL DEFAULT 0;
