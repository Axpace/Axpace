import os
from pathlib import Path

from cryptography.fernet import Fernet
from dotenv import load_dotenv

ROOT = Path(__file__).resolve().parents[2]
load_dotenv(ROOT / '.env')
MODE = os.getenv('AXPACE_MODE', 'unconfigured')
DATA = Path(os.getenv('AXPACE_DATA_DIR', str(ROOT / '.local'))).resolve()
DATABASE_URL = os.getenv('DATABASE_URL', f'sqlite:///{DATA}/axpace.db' if MODE == 'local' else '')
SUPABASE_URL = os.getenv('SUPABASE_URL', '').rstrip('/')
SUPABASE_KEY = os.getenv('SUPABASE_PUBLISHABLE_KEY', '')
SUPABASE_SECRET = os.getenv('SUPABASE_SECRET_KEY', '')
BUCKET = 'axpace-private'
ORIGINS = os.getenv('AXPACE_ORIGINS', 'http://localhost:5173,http://127.0.0.1:5173').split(',')
MAX_FILE = int(os.getenv('AXPACE_MAX_FILE_BYTES', '209715200'))
SKILLS = ('axpace-harness',)
SKILL_ARCHIVES = None  # name -> zip bytes, injected by the Workers build


def cipher():
    key = os.getenv('AXPACE_ENCRYPTION_KEY')
    if not key and MODE == 'local':
        DATA.mkdir(mode=0o700, parents=True, exist_ok=True)
        path = DATA / 'encryption.key'
        if not path.exists():
            with path.open('xb') as f:
                os.chmod(path, 0o600)
                f.write(Fernet.generate_key())
        key = path.read_bytes()
    if not key:
        raise RuntimeError('AXPACE_ENCRYPTION_KEY is required')
    return Fernet(key)
