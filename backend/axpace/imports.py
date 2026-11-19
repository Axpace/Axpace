"""Secret redaction for JSON-like configuration values stored with a harness or legacy environment."""
import json
import re
from fastapi import HTTPException

LIMIT = 2 * 1024 * 1024
SECRET = re.compile(r'^(?:.*api[_-]?key|(?:access_|refresh_|auth_|bearer_)?token|.*password|.*secret|authorization|cookie|credentials?)$', re.I)
TOKEN = re.compile(r'(?:sk-[\w-]{16,}|gh[pousr]_[\w]{20,}|Bearer\s+\S+)', re.I)

def clean(value, depth=0):
    if depth > 24: raise HTTPException(422, 'Configuration nesting exceeds 24 levels')
    if isinstance(value, dict):
        return {str(k): ({str(name): '[REDACTED]' for name in v} if isinstance(v,dict) else '[REDACTED]') if str(k).lower() in ('env','headers','environment_variables') else '[REDACTED]' if SECRET.search(str(k)) else clean(v, depth+1) for k,v in value.items()}
    if isinstance(value, list): return [clean(v, depth+1) for v in value]
    if isinstance(value, str): return TOKEN.sub('[REDACTED]', value)
    if value is None or isinstance(value, (bool, int, float)): return value
    raise HTTPException(422, 'Configuration must contain JSON-compatible values')

def validate_config(value):
    try:
        if len(json.dumps(value, allow_nan=False).encode()) > LIMIT: raise HTTPException(413, 'Configuration exceeds 2 MiB')
        return clean(value)
    except (ValueError, RecursionError, TypeError): raise HTTPException(422, 'Invalid configuration')
