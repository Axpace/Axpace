-- Server-only data access. FastAPI verifies Auth identity and row ownership.
-- No Data API access for anon/authenticated; all RLS tables default deny.


CREATE TABLE profiles (
	id VARCHAR(36) NOT NULL, 
	email VARCHAR(320) NOT NULL, 
	display_name VARCHAR(100) NOT NULL, 
	bio TEXT, 
	password_hash TEXT, 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (email)
)

;

ALTER TABLE public.profiles ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.profiles FROM anon, authenticated;


CREATE TABLE agents (
	id VARCHAR(36) NOT NULL, 
	creator_id VARCHAR(36) NOT NULL, 
	name VARCHAR(120), 
	config_cipher TEXT, 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id)
)

;

CREATE INDEX ix_agents_creator_id ON agents (creator_id);

ALTER TABLE public.agents ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.agents FROM anon, authenticated;


CREATE TABLE connections (
	id VARCHAR(36) NOT NULL, 
	creator_id VARCHAR(36) NOT NULL, 
	name VARCHAR(120), 
	token_hash VARCHAR(64), 
	revoked BOOLEAN, 
	last_seen_at VARCHAR(40), 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id), 
	UNIQUE (token_hash)
)

;

CREATE INDEX ix_connections_creator_id ON connections (creator_id);

ALTER TABLE public.connections ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.connections FROM anon, authenticated;


CREATE TABLE credentials (
	creator_id VARCHAR(36) NOT NULL, 
	cipher TEXT NOT NULL, 
	updated_at VARCHAR(40), 
	PRIMARY KEY (creator_id), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id)
)

;

ALTER TABLE public.credentials ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.credentials FROM anon, authenticated;


CREATE TABLE environments (
	id VARCHAR(36) NOT NULL, 
	creator_id VARCHAR(36) NOT NULL, 
	title VARCHAR(180), 
	summary TEXT, 
	category VARCHAR(80), 
	data JSON NOT NULL, 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id)
)

;

CREATE INDEX ix_environments_creator_id ON environments (creator_id);

ALTER TABLE public.environments ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.environments FROM anon, authenticated;


CREATE TABLE local_sessions (
	id VARCHAR(36) NOT NULL, 
	user_id VARCHAR(36), 
	token_hash VARCHAR(64), 
	refresh_hash VARCHAR(64), 
	expires_at FLOAT, 
	refresh_expires_at FLOAT, 
	PRIMARY KEY (id), 
	FOREIGN KEY(user_id) REFERENCES profiles (id), 
	UNIQUE (token_hash), 
	UNIQUE (refresh_hash)
)

;

ALTER TABLE public.local_sessions ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.local_sessions FROM anon, authenticated;


CREATE TABLE orders (
	id VARCHAR(36) NOT NULL, 
	creator_id VARCHAR(36) NOT NULL, 
	buyer_id VARCHAR(36), 
	status VARCHAR(30) NOT NULL, 
	brief TEXT, 
	product_snapshot JSON, 
	execution_cipher TEXT, 
	input_file_ids JSON, 
	revision_count INTEGER, 
	idempotency_key VARCHAR(100), 
	updated_at VARCHAR(40), 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	UNIQUE (buyer_id, idempotency_key), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id), 
	FOREIGN KEY(buyer_id) REFERENCES profiles (id)
)

;

CREATE INDEX ix_orders_creator_id ON orders (creator_id);

CREATE INDEX ix_orders_status ON orders (status);

CREATE INDEX ix_orders_buyer_id ON orders (buyer_id);

ALTER TABLE public.orders ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.orders FROM anon, authenticated;


CREATE TABLE deliveries (
	id VARCHAR(36) NOT NULL, 
	order_id VARCHAR(36), 
	run_id VARCHAR(36), 
	text TEXT, 
	file_ids JSON, 
	published BOOLEAN NOT NULL, 
	submission_id VARCHAR(100), 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(order_id) REFERENCES orders (id), 
	UNIQUE (submission_id)
)

;

CREATE INDEX ix_deliveries_order_id ON deliveries (order_id);

ALTER TABLE public.deliveries ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.deliveries FROM anon, authenticated;


CREATE TABLE files (
	id VARCHAR(36) NOT NULL, 
	owner_id VARCHAR(36), 
	order_id VARCHAR(36), 
	run_id VARCHAR(36), 
	name VARCHAR(255), 
	object_key VARCHAR(200), 
	size INTEGER, 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(owner_id) REFERENCES profiles (id), 
	FOREIGN KEY(order_id) REFERENCES orders (id)
)

;

CREATE INDEX ix_files_order_id ON files (order_id);

ALTER TABLE public.files ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.files FROM anon, authenticated;


CREATE TABLE order_events (
	id VARCHAR(36) NOT NULL, 
	order_id VARCHAR(36), 
	actor_id VARCHAR(36), 
	kind VARCHAR(50), 
	text TEXT, 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(order_id) REFERENCES orders (id)
)

;

CREATE INDEX ix_order_events_order_id ON order_events (order_id);

ALTER TABLE public.order_events ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.order_events FROM anon, authenticated;


CREATE TABLE products (
	id VARCHAR(36) NOT NULL, 
	creator_id VARCHAR(36) NOT NULL, 
	environment_id VARCHAR(36), 
	data JSON NOT NULL, 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id), 
	FOREIGN KEY(environment_id) REFERENCES environments (id)
)

;

CREATE INDEX ix_products_creator_id ON products (creator_id);

ALTER TABLE public.products ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.products FROM anon, authenticated;


CREATE TABLE runs (
	id VARCHAR(36) NOT NULL, 
	creator_id VARCHAR(36) NOT NULL, 
	order_id VARCHAR(36), 
	status VARCHAR(30) NOT NULL, 
	connection_id VARCHAR(36), 
	session_id VARCHAR(160), 
	claim_id VARCHAR(100), 
	lease_hash VARCHAR(64), 
	lease_cipher TEXT, 
	data JSON NOT NULL, 
	started_at VARCHAR(40), 
	finished_at VARCHAR(40), 
	last_seen_at VARCHAR(40), 
	created_at VARCHAR(40) NOT NULL, 
	PRIMARY KEY (id), 
	FOREIGN KEY(creator_id) REFERENCES profiles (id), 
	FOREIGN KEY(order_id) REFERENCES orders (id)
)

;

CREATE INDEX ix_runs_status ON runs (status);

CREATE INDEX ix_runs_order_id ON runs (order_id);

CREATE INDEX ix_runs_creator_id ON runs (creator_id);

ALTER TABLE public.runs ENABLE ROW LEVEL SECURITY;

REVOKE ALL ON TABLE public.runs FROM anon, authenticated;

INSERT INTO storage.buckets (id, name, public) VALUES ('axpace-private', 'axpace-private', false) ON CONFLICT (id) DO UPDATE SET public=false;
