import asyncio
import os
from zoneinfo import ZoneInfo

# Ensure the Seoul execution quota can be evaluated without a host timezone database.
ZoneInfo('Asia/Seoul')

# Configure public settings before FastAPI constructs its middleware.
os.environ['AXPACE_MODE'] = 'supabase'
os.environ['AXPACE_ORIGINS'] = 'https://axpace.app'
os.environ['DATABASE_URL'] = ''
os.environ['AXPACE_MANAGED_EXECUTION'] = 'false'
from workers import WorkerEntrypoint, asgi
from sqlalchemy import create_engine
from sqlalchemy.pool import NullPool
import pg8000
from axpace import config, db, service
from axpace.main import app
from fastapi import HTTPException
from connect_archive import ARCHIVE
from httpx._transports import jsfetch
from httpx_compat import fix_empty_responses

fix_empty_responses(jsfetch)

lock = asyncio.Lock()

def connect():
    from workers import env
    hd = env.HYPERDRIVE
    return pg8000.connect(host=hd.host, port=int(hd.port), user=hd.user,
                          password=hd.password, database=hd.database, ssl_context=False)

db.engine = create_engine('postgresql+pg8000://', poolclass=NullPool, creator=connect)

async def application(scope, receive, send):
    async with lock:
        env = scope['env']
        config.SUPABASE_URL = env.SUPABASE_URL
        config.SUPABASE_KEY = env.SUPABASE_PUBLISHABLE_KEY
        config.SUPABASE_SECRET = env.SUPABASE_SECRET_KEY
        config.MAX_FILE = 10 * 1024 * 1024
        config.SKILL_ARCHIVE = ARCHIVE
        os.environ['AXPACE_ENCRYPTION_KEY'] = env.AXPACE_ENCRYPTION_KEY
        if scope['type'] == 'http':
            headers = dict(scope['headers'])
            scope['client'] = (headers.get(b'cf-connecting-ip', b'unknown').decode(), 0)
        received = 0
        async def bounded_receive():
            nonlocal received
            message = await receive()
            received += len(message.get('body', b''))
            if received > config.MAX_FILE + 1024 * 1024:
                raise HTTPException(413, 'Request exceeds upload limit')
            return message
        await app(scope, bounded_receive, send)

# asgi.entrypoint manages lifespan outside the request scope (which has bindings).
# Our application has no startup work in Supabase mode.
class Default(WorkerEntrypoint):
    async def scheduled(self, controller, env, ctx):
        async with lock:
            service.expire_external_runs()

    async def fetch(self, request):
        async def scoped(scope, receive, send):
            if scope['type'] == 'lifespan':
                return await app(scope, receive, send)
            return await application(scope, receive, send)
        return await asgi.fetch(scoped, request, self.env, self.ctx)
