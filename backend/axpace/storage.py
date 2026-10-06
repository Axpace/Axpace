from pathlib import Path
from urllib.parse import quote

import httpx
from fastapi import HTTPException

from . import config

def put(object_key, data):
    if config.MODE=='local':
        path=config.DATA/'files'/object_key
        path.parent.mkdir(mode=0o700,parents=True,exist_ok=True)
        with path.open('xb') as f:
            import os
            os.chmod(path,0o600)
            f.write(data)
    else:
        response=httpx.post(f'{config.SUPABASE_URL}/storage/v1/object/{config.BUCKET}/{quote(object_key)}',
            headers={'apikey':config.SUPABASE_SECRET,'Authorization':f'Bearer {config.SUPABASE_SECRET}',
                     'Content-Type':'application/octet-stream'},content=data,timeout=120)
        if response.status_code>=400: raise HTTPException(502,'File storage failed')

def get(object_key):
    if config.MODE=='local': return (config.DATA/'files'/object_key).read_bytes()
    response=httpx.get(f'{config.SUPABASE_URL}/storage/v1/object/authenticated/{config.BUCKET}/{quote(object_key)}',
        headers={'apikey':config.SUPABASE_SECRET,'Authorization':f'Bearer {config.SUPABASE_SECRET}'},timeout=120)
    if response.status_code>=400: raise HTTPException(502,'File storage unavailable')
    return response.content

def remove(object_key):
    if config.MODE=='local': (config.DATA/'files'/object_key).unlink(missing_ok=True)
    else:
        httpx.request('DELETE',f'{config.SUPABASE_URL}/storage/v1/object/{config.BUCKET}',
            headers={'apikey':config.SUPABASE_SECRET,'Authorization':f'Bearer {config.SUPABASE_SECRET}'},
            json={'prefixes':[object_key]},timeout=20).raise_for_status()
