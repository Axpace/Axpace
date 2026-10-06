from contextlib import contextmanager
from datetime import datetime, timezone
from uuid import uuid4

from sqlalchemy import (Boolean, Column, Float, ForeignKey, Integer, JSON, MetaData,
                        String, Table, Text, UniqueConstraint, create_engine, select, event)
from . import config

meta = MetaData()
def key(): return Column('id', String(36), primary_key=True)
def owner(): return Column('creator_id', String(36), ForeignKey('profiles.id'), nullable=False, index=True)
def stamp(): return Column('created_at', String(40), nullable=False)
profiles = Table('profiles', meta, key(), Column('email', String(320), unique=True, nullable=False),
                 Column('display_name', String(100), nullable=False), Column('bio', Text, default=''),
                 Column('password_hash', Text), stamp())
sessions = Table('local_sessions', meta, key(), Column('user_id', String(36), ForeignKey('profiles.id')),
                 Column('token_hash', String(64), unique=True), Column('refresh_hash', String(64), unique=True),
                 Column('expires_at', Float), Column('refresh_expires_at', Float))
environments = Table('environments', meta, key(), owner(), Column('title', String(180)), Column('summary', Text),
                     Column('category', String(80)), Column('data', JSON, nullable=False), stamp())
agents = Table('agents', meta, key(), owner(), Column('name', String(120)), Column('config_cipher', Text), stamp())
connections = Table('connections', meta, key(), owner(), Column('name', String(120)),
                    Column('token_hash', String(64), unique=True), Column('revoked', Boolean, default=False),
                    Column('last_seen_at', String(40)), stamp())
credentials = Table('credentials', meta, Column('creator_id', String(36), ForeignKey('profiles.id'), primary_key=True),
                    Column('cipher', Text, nullable=False), Column('updated_at', String(40)))
products = Table('products', meta, key(), owner(), Column('environment_id', String(36), ForeignKey('environments.id')),
                 Column('data', JSON, nullable=False), stamp())
orders = Table('orders', meta, key(), owner(), Column('buyer_id', String(36), ForeignKey('profiles.id'), index=True),
               Column('status', String(30), nullable=False, index=True), Column('brief', Text),
               Column('product_snapshot', JSON), Column('execution_cipher', Text), Column('input_file_ids', JSON),
               Column('revision_count', Integer, default=0), Column('idempotency_key', String(100)),
               Column('updated_at', String(40)), stamp(), UniqueConstraint('buyer_id','idempotency_key'))
runs = Table('runs', meta, key(), owner(), Column('order_id', String(36), ForeignKey('orders.id'), index=True),
             Column('status', String(30), nullable=False, index=True), Column('connection_id', String(36)),
             Column('session_id', String(160)), Column('claim_id', String(100)), Column('lease_hash', String(64)),
             Column('lease_cipher', Text), Column('data', JSON, nullable=False), Column('started_at', String(40)),
             Column('finished_at', String(40)), Column('last_seen_at', String(40)), stamp())
files = Table('files', meta, key(), Column('owner_id', String(36), ForeignKey('profiles.id')),
              Column('order_id', String(36), ForeignKey('orders.id'), index=True), Column('run_id', String(36)),
              Column('name', String(255)), Column('object_key', String(200)), Column('size', Integer), stamp())
deliveries = Table('deliveries', meta, key(), Column('order_id', String(36), ForeignKey('orders.id'), index=True),
                   Column('run_id', String(36)), Column('text', Text), Column('file_ids', JSON),
                   Column('published', Boolean, nullable=False), Column('submission_id', String(100), unique=True), stamp())
events = Table('order_events', meta, key(), Column('order_id', String(36), ForeignKey('orders.id'), index=True),
               Column('actor_id', String(36)), Column('kind', String(50)), Column('text', Text), stamp())

engine = None
if config.DATABASE_URL:
    if config.MODE == 'local': config.DATA.mkdir(mode=0o700, parents=True, exist_ok=True)
    engine = create_engine(config.DATABASE_URL, pool_pre_ping=True, connect_args={'check_same_thread':False} if config.DATABASE_URL.startswith('sqlite') else {})
    if engine.dialect.name == 'sqlite':
        @event.listens_for(engine, 'connect')
        def sqlite_settings(conn, _):
            conn.execute('PRAGMA foreign_keys=ON')
            conn.execute('PRAGMA busy_timeout=10000')
            conn.execute('PRAGMA journal_mode=WAL')

def now(): return datetime.now(timezone.utc).isoformat()
def uid(): return str(uuid4())

@contextmanager
def tx():
    if engine is None: raise RuntimeError('Database is not configured')
    with engine.connect() as conn:
        # ponytail: serialize SQLite writes for local tests; Postgres row locks handle cloud concurrency.
        if engine.dialect.name == 'sqlite': conn.exec_driver_sql('BEGIN IMMEDIATE')
        else: conn.begin()
        try:
            yield conn
            conn.commit()
        except BaseException:
            conn.rollback()
            raise

def one(conn, table, ident):
    row = conn.execute(select(table).where(table.c.id == ident)).mappings().first()
    return dict(row) if row else None

def rows(conn, table, *where):
    return [dict(r) for r in conn.execute(select(table).where(*where)).mappings()]

def add(conn, table, **values):
    values = {'id':uid(), 'created_at':now(), **values}
    conn.execute(table.insert().values(**values))
    return values

def change(conn, table, ident, **values):
    conn.execute(table.update().where(table.c.id == ident).values(**values))

def flatten(row):
    return {k:v for k,v in row.items() if k != 'data'} | row.get('data', {})

def lock_creator(conn, creator_id):
    conn.execute(select(profiles.c.id).where(profiles.c.id==creator_id).with_for_update()).first()
